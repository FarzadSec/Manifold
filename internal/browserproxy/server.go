package browserproxy

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

const copyBuffer = 32 << 10

// SelfPath answers the extension's own questions to the proxy: GET whether the account is served,
// POST the same and take its seat, DELETE that the browser leaves. Anything else there or elsewhere,
// asked without a proxy login, finds an ordinary web server with nothing on it.
const SelfPath = "/.well-known/browser-proxy"

// hideFromStrangers keeps who has no login from learning that this is a proxy. Browsers offer theirs
// after a 407 alone, so they are given an address of their own to be asked at (secret.knock).
var hideFromStrangers = true

type usage struct{ up, down int64 }

// server is the running proxy of one inbound.
type server struct {
	id     int
	tag    string
	domain string
	owner  string
	seats  *seats.Ledger
	speeds *speeds
	http   *http.Server
	plain  *httputil.ReverseProxy
	// socksPort is the core's loopback proxy for this inbound, 0 while no routing rule names it.
	socksPort atomic.Int64
	done      chan struct{}
	failure   error

	door sync.Mutex

	mu       sync.Mutex
	closed   bool
	count    int
	users    map[string]User
	sessions map[sessionKey]*session
	limits   map[string]*limits
	ended    map[sessionKey]time.Time
	left     map[sessionKey]time.Time
	// devices are the browsers known here, by account and device tag; knocks are their secrets' addresses.
	devices map[string]map[string]*device
	knocks  map[string]sessionKey
	// signedOut are the browsers no longer signed in to their account.
	signedOut map[sessionKey]bool
	// departed sessions still owe what they used since the last collection.
	departed []*session

	strangers strangers
}

type connKey struct{}

type sessionInRequest struct{}

func start(inst Instance, ledger *seats.Ledger, budgets *speeds) (*server, error) {
	cert, err := loadCertificate(inst.CertificateFile, inst.KeyFile)
	if err != nil {
		return nil, err
	}
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", net.JoinHostPort(inst.Listen, strconv.Itoa(inst.Port)))
	if err != nil {
		return nil, err
	}
	s := &server{
		id: inst.Id, tag: inst.Tag, domain: inst.Domain, owner: seats.NewOwner(Protocol, inst.Id), seats: ledger, speeds: budgets, done: make(chan struct{}),
		users: map[string]User{}, sessions: map[sessionKey]*session{}, limits: map[string]*limits{}, ended: map[sessionKey]time.Time{}, left: map[sessionKey]time.Time{},
		devices: map[string]map[string]*device{}, knocks: map[string]sessionKey{}, strangers: strangers{from: map[netip.Prefix]int{}},
	}
	s.setUsers(inst.Users)
	s.plain = &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host, r.Out.Host = "http", r.In.Host, r.In.Host
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				return s.open(ctx, ctx.Value(sessionInRequest{}).(*session), address)
			},
			// A connection kept for the next request could be handed to another account's.
			DisableKeepAlives: true, DisableCompression: true,
		},
		FlushInterval: -1,
		ErrorLog:      log.New(io.Discard, "", 0),
		ErrorHandler:  func(w http.ResponseWriter, _ *http.Request, err error) { w.WriteHeader(failureStatus(err)) },
	}
	s.http = &http.Server{
		Handler:           s,
		TLSConfig:         &tls.Config{GetCertificate: cert.get, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}},
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    128 << 10,
		HTTP2: &http.HTTP2Config{
			SendPingTimeout: pingAfter, PingTimeout: pingPatience,
			MaxConcurrentStreams: 1000, MaxReceiveBufferPerConnection: 4 << 20, MaxReceiveBufferPerStream: 1 << 20,
		},
		ErrorLog: log.New(io.Discard, "", 0),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, connKey{}, rawOf(c))
		},
	}
	go func() {
		s.failure = s.http.ServeTLS(listener{ln, s}, "", "")
		close(s.done)
	}()
	go s.watch()
	return s, nil
}

func rawOf(c net.Conn) *rawConn {
	if t, ok := c.(*tls.Conn); ok {
		c = t.NetConn()
	}
	raw, _ := c.(*rawConn)
	return raw
}

func (s *server) watch() {
	tick := time.NewTicker(sweepEvery)
	defer tick.Stop()
	for {
		select {
		case <-s.done:
			return
		case now := <-tick.C:
			s.sweep(now)
		}
	}
}

// stop closes the proxy and everything open on it; what its sessions owe is there for drain.
func (s *server) stop() {
	s.mu.Lock()
	s.closed = true
	open := make([]*session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		open = append(open, sess)
	}
	s.mu.Unlock()
	_ = s.http.Close()
	for _, sess := range open {
		s.cut(sess, false)
	}
	<-s.done
	s.seats.ReleaseAll(s.owner)
}

func (s *server) alive() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	conn, _ := r.Context().Value(connKey{}).(*rawConn)
	if conn != nil && r.ProtoMajor == 2 {
		conn.multiplexed.Store(true)
	}
	plain := r.Method != http.MethodConnect
	if plain && s.forSelf(r) {
		s.answer(w, r, conn)
		return
	}
	name, given, ok := basicAuth(r.Header.Get("Proxy-Authorization"))
	in := refused(seats.ReasonLogin)
	if ok {
		in = s.enter(name, given, remoteOf(r, conn), conn, toPass)
	} else if (!plain || !s.knocked(r, nil)) && (conn == nil || !conn.shown.Load()) && !s.oldExtensionAt(conn) {
		in = refused(reasonStranger)
	}
	// A browser whose login was refused sends what starts meanwhile without one, until it has the next.
	if in.reason != reasonStranger && conn != nil {
		conn.shown.Store(true)
	}
	switch {
	case in.reason == reasonStranger && hideFromStrangers && plain:
		http.NotFound(w, r)
		return
	case in.reason == reasonStranger && hideFromStrangers:
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	case in.reason == seats.ReasonLogin || in.reason == reasonStranger:
		w.Header().Set("Proxy-Authenticate", `Basic realm="proxy", charset="UTF-8"`)
		w.WriteHeader(http.StatusProxyAuthRequired)
		return
	case in.reason == reasonBusy:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	case in.reason != "":
		w.WriteHeader(http.StatusForbidden)
		return
	case plain && s.knocked(r, &in.key):
		w.WriteHeader(http.StatusNoContent)
		return
	case plain && r.URL.Scheme == "https":
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	sess := in.sess
	defer sess.limits.carried.Add(-1)
	if sess.limits.carried.Add(1) > carriedPerAccount {
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if !plain {
		s.tunnel(w, r, sess)
		return
	}
	ctx, cancel := context.WithCancel(context.WithValue(r.Context(), sessionInRequest{}, sess))
	defer cancel()
	defer context.AfterFunc(sess.ctx, cancel)()
	s.plain.ServeHTTP(w, r.WithContext(ctx))
}

// knocked reports a request for the knock address of a secret in force: any browser's, or by's.
func (s *server) knocked(r *http.Request, by *sessionKey) bool {
	if r.ProtoMajor == 1 && r.URL.Scheme != "http" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key, ok := s.knocks[hostOf(r)]
	return ok && (by == nil || key == *by)
}

func hostOf(r *http.Request) string {
	host := strings.ToLower(r.Host)
	if name, _, err := net.SplitHostPort(host); err == nil {
		return name
	}
	return host
}

// forSelf tells a request to this server from one to pass on to an http:// site. Over HTTP/2 the two
// differ in their scheme alone, which the standard library does not show, so the name decides.
func (s *server) forSelf(r *http.Request) bool {
	if r.ProtoMajor == 1 {
		return !r.URL.IsAbs()
	}
	host := hostOf(r)
	if host == "" || host == s.domain || r.TLS != nil && host == strings.ToLower(r.TLS.ServerName) {
		return true
	}
	return net.ParseIP(strings.Trim(host, "[]")) != nil && r.Header.Get("Proxy-Authorization") == ""
}

// answer is what is not for passing on: the extension's questions, and a stranger's.
func (s *server) answer(w http.ResponseWriter, r *http.Request, conn *rawConn) {
	name, given, ok := basicAuth(r.Header.Get("Authorization"))
	if r.URL.Path != SelfPath || !ok || (r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodDelete) {
		http.NotFound(w, r)
		return
	}
	why := toAsk
	if r.Method == http.MethodPost {
		why = toTake
	}
	in := s.enter(name, given, remoteOf(r, conn), conn, why)
	if in.reason == reasonStranger {
		in.reason = seats.ReasonLogin
	}
	out := struct {
		OK      bool   `json:"ok"`
		Error   string `json:"error,omitempty"`
		Secret  string `json:"secret,omitempty"`
		Knock   string `json:"knock,omitempty"`
		RenewIn int    `json:"renewIn,omitempty"`
	}{OK: in.reason == "", Error: in.reason}
	if in.next != nil {
		out.Secret, out.Knock, out.RenewIn = in.next.value, in.next.knock, int(renewAfter.Seconds())
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case in.reason == seats.ReasonLogin || in.reason == reasonReplaced:
		w.WriteHeader(http.StatusUnauthorized)
	case in.reason != "" && r.Method != http.MethodDelete:
		w.WriteHeader(http.StatusForbidden)
	}
	_ = json.NewEncoder(w).Encode(out)
	if r.Method == http.MethodDelete && in.reason == "" {
		s.signOff(in)
	}
}

func basicAuth(header string) (name, secret string, ok bool) {
	scheme, encoded, _ := strings.Cut(header, " ")
	if !strings.EqualFold(scheme, "Basic") {
		return "", "", false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return "", "", false
	}
	return strings.Cut(string(raw), ":")
}

// remoteOf is the address the browser connects from, the same that tells its networks apart.
func remoteOf(r *http.Request, conn *rawConn) string {
	if conn != nil && conn.from.IsValid() {
		return conn.from.String()
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// open dials a target for a session; what passes is billed to it and held to its speed limit.
func (s *server) open(ctx context.Context, sess *session, target string) (net.Conn, error) {
	conn, err := dialTarget(ctx, target, int(s.socksPort.Load()))
	if err != nil {
		return nil, err
	}
	return &metered{Conn: conn, sess: sess}, nil
}

func failureStatus(err error) int {
	var timeout net.Error
	switch {
	case errors.Is(err, errRefusedAddress):
		return http.StatusForbidden
	case errors.As(err, &timeout) && timeout.Timeout():
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}

// metered is a connection to a site: what is read from it is the user's download.
type metered struct {
	net.Conn
	sess *session
}

func (m *metered) Read(p []byte) (int, error) {
	n, err := m.Conn.Read(p[:min(len(p), copyBuffer)])
	if n > 0 {
		m.sess.down.Add(int64(n))
		if limit := m.sess.limits.down.Load(); limit != nil {
			_ = limit.WaitN(m.sess.ctx, n)
		}
	}
	return n, err
}

func (m *metered) Write(p []byte) (int, error) {
	written := 0
	for written < len(p) {
		part := p[written:min(len(p), written+copyBuffer)]
		if limit := m.sess.limits.up.Load(); limit != nil {
			if err := limit.WaitN(m.sess.ctx, len(part)); err != nil {
				return written, err
			}
		}
		n, err := m.Conn.Write(part)
		m.sess.up.Add(int64(n))
		written += n
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

func (m *metered) closeWrite() {
	if half, ok := m.Conn.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
	}
}

var buffers = sync.Pool{New: func() any { b := make([]byte, copyBuffer); return &b }}

func pump(dst io.Writer, src io.Reader, flush func() error) error {
	buf := buffers.Get().(*[]byte)
	defer buffers.Put(buf)
	for {
		n, err := src.Read(*buf)
		if n > 0 {
			if _, werr := dst.Write((*buf)[:n]); werr != nil {
				return werr
			}
			if flush != nil {
				if ferr := flush(); ferr != nil {
					return ferr
				}
			}
		}
		if err != nil {
			return err
		}
	}
}

func (s *server) tunnel(w http.ResponseWriter, r *http.Request, sess *session) {
	conn, err := s.open(r.Context(), sess, r.Host)
	if err != nil {
		w.WriteHeader(failureStatus(err))
		return
	}
	site := conn.(*metered)
	defer site.Close()
	sess.tunnels.Add(1)
	defer sess.tunnels.Add(-1)
	defer context.AfterFunc(sess.ctx, func() { _ = site.Close() })()

	control := http.NewResponseController(w)
	if r.ProtoMajor == 1 {
		browser, buffered, err := control.Hijack()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		s.tunnelRaw(browser, buffered.Reader, site, sess)
		return
	}
	defer context.AfterFunc(r.Context(), func() { _ = site.Close() })()
	w.WriteHeader(http.StatusOK)
	if control.Flush() != nil {
		return
	}
	sess.upload(site, r.Body)
	_ = pump(w, site, control.Flush)
}

// upload carries what a browser sends to a site. The tunnel is open until this ends too: its last
// bytes may be counted after the other way is closed, and were left off the bill.
func (sess *session) upload(site *metered, from io.Reader) {
	sess.tunnels.Add(1)
	go func() {
		defer sess.tunnels.Add(-1)
		if errors.Is(pump(site, from, nil), io.EOF) {
			site.closeWrite()
		} else {
			_ = site.Close()
		}
	}()
}

// tunnelRaw carries a tunnel that has its connection to itself, as every one has over HTTP/1.1.
func (s *server) tunnelRaw(browser net.Conn, first io.Reader, site *metered, sess *session) {
	defer browser.Close()
	defer context.AfterFunc(sess.ctx, func() { _ = browser.Close() })()
	_ = browser.SetDeadline(time.Time{})
	if _, err := io.WriteString(browser, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	sess.upload(site, first)
	_ = pump(browser, site, nil)
}

// drain returns what each account used since the last call, and who is connected.
func (s *server) drain() (map[string]usage, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	used := map[string]usage{}
	bill := func(sess *session) {
		up, down := sess.up.Load(), sess.down.Load()
		if up > sess.billedUp || down > sess.billedDown {
			u := used[sess.user]
			used[sess.user] = usage{u.up + up - sess.billedUp, u.down + down - sess.billedDown}
			sess.billedUp, sess.billedDown = up, down
		}
	}
	owing := s.departed[:0]
	for _, sess := range s.departed {
		bill(sess)
		// A cut tunnel may still count the bytes it had on its way.
		if sess.tunnels.Load() > 0 {
			owing = append(owing, sess)
		}
	}
	s.departed = owing
	seen := map[string]bool{}
	var online []string
	for _, sess := range s.sessions {
		bill(sess)
		if !seen[sess.user] && (len(sess.conns) > 0 || sess.tunnels.Load() > 0) {
			seen[sess.user] = true
			online = append(online, sess.user)
		}
	}
	return used, online
}

// certificate is the inbound's pair, read again when its files change, so a renewal cuts nobody.
type certificate struct {
	certFile, keyFile string

	mu      sync.Mutex
	pair    *tls.Certificate
	stamp   string
	checked time.Time
}

func loadCertificate(certFile, keyFile string) (*certificate, error) {
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	return &certificate{certFile: certFile, keyFile: keyFile, pair: &pair, stamp: stampOf(certFile, keyFile), checked: time.Now()}, nil
}

func (c *certificate) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.checked) >= 30*time.Second {
		c.checked = time.Now()
		if stamp := stampOf(c.certFile, c.keyFile); stamp != c.stamp {
			// A pair caught half written keeps the old one until the next look.
			if pair, err := tls.LoadX509KeyPair(c.certFile, c.keyFile); err == nil {
				c.pair, c.stamp = &pair, stamp
			}
		}
	}
	return c.pair, nil
}

func stampOf(files ...string) string {
	out := ""
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			out += st.ModTime().String() + "/" + strconv.FormatInt(st.Size(), 10) + ";"
		}
	}
	return out
}
