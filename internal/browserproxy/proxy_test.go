package browserproxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

const domain = "de.example.com"

func writePair(t *testing.T, dir, name string) (certFile, keyFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	for file, block := range map[string]*pem.Block{certFile: {Type: "CERTIFICATE", Bytes: der}, keyFile: {Type: "EC PRIVATE KEY", Bytes: keyDER}} {
		if err := os.WriteFile(file, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return certFile, keyFile
}

type rig struct {
	m    *Manager
	inst Instance
	addr string
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// newRig runs a proxy whose users may reach servers on this machine.
func newRig(t *testing.T, users ...User) *rig {
	t.Helper()
	allowed = func(netip.Addr) bool { return true }
	t.Cleanup(func() { allowed = public })
	cert, key := writePair(t, t.TempDir(), domain)
	inst := Instance{Id: 7, Tag: "in-7", Domain: domain, Listen: "127.0.0.1", Port: freePort(t), CertificateFile: cert, KeyFile: key, Users: users}
	m := newManager(seats.New(time.Now))
	if err := m.Ensure(inst); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.StopAll)
	return &rig{m: m, inst: inst, addr: net.JoinHostPort("127.0.0.1", itoa(inst.Port))}
}

func itoa(n int) string { return big.NewInt(int64(n)).String() }

func basic(name, secret string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(name+":"+secret))
}

// browser is one HTTP/2 connection to the proxy, as Chrome and Firefox keep one. It passes traffic
// with auth and asks the proxy's own questions with login.
type browser struct {
	conn        *http.ClientConn
	close       func()
	name        string
	auth, login string
}

// answer is what the self path says.
type answer struct {
	OK      bool
	Error   string
	Secret  string
	Knock   string
	RenewIn int
}

// signedIn is the browser of a signed-in device, on a connection of its own; it has no seat yet.
func (r *rig) signedIn(t *testing.T, account, password, device string) *browser {
	t.Helper()
	name, secret := DeviceLogin(account, password, device)
	b := r.browser(t, name, secret)
	b.auth = ""
	return b
}

// take asks for the seat with the login the browser has, and goes on with the secret it is given.
func (b *browser) take(t *testing.T) (int, answer) {
	t.Helper()
	status, body := b.ask(t, http.MethodPost, SelfPath)
	var got answer
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("answer %q: %v", body, err)
	}
	if got.Secret != "" {
		b.auth = basic(b.name, got.Secret)
	}
	return status, got
}

// seated is a signed-in browser that took its seat.
func (r *rig) seated(t *testing.T, account, password, device string) *browser {
	t.Helper()
	b := r.signedIn(t, account, password, device)
	if status, got := b.take(t); status != http.StatusOK || got.Secret == "" {
		t.Fatalf("%s's %s got no seat: %d %+v", account, device, status, got)
	}
	return b
}

func (r *rig) browser(t *testing.T, name, secret string) *browser {
	t.Helper()
	only := new(http.Protocols)
	only.SetHTTP2(true)
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, Protocols: only}
	conn, err := transport.NewClientConn(t.Context(), "https", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	b := &browser{conn: conn, close: func() { _ = conn.Close() }, name: name, auth: basic(name, secret), login: basic(name, secret)}
	t.Cleanup(b.close)
	return b
}

type stream struct {
	io.Reader
	io.WriteCloser
	status int
}

func (b *browser) connect(t *testing.T, target string) *stream {
	t.Helper()
	out, in := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	req := (&http.Request{Method: http.MethodConnect, URL: &url.URL{Scheme: "https", Host: target}, Host: target, Header: http.Header{}, Body: out}).WithContext(ctx)
	if b.auth != "" {
		req.Header.Set("Proxy-Authorization", b.auth)
	}
	res, err := b.conn.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return &stream{Reader: res.Body, WriteCloser: in, status: res.StatusCode}
}

func (b *browser) ask(t *testing.T, method, path string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, "https://"+domain+path, nil).WithContext(t.Context())
	req.RequestURI = ""
	if b.login != "" {
		req.Header.Set("Authorization", b.login)
	}
	res, err := b.conn.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, strings.TrimSpace(string(body))
}

// echo is a site that sends back what it gets, and ends when its visitor does.
func echo(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, _ = io.Copy(conn, conn)
				conn.Close()
			}()
		}
	}()
	return ln.Addr().String()
}

// waitClosed waits for a tunnel to end, cleanly or not.
func waitClosed(t *testing.T, s *stream) {
	t.Helper()
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, s)
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the tunnel stayed open")
	}
}

func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if check() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

func TestTunnelCarriesAndBillsBothWays(t *testing.T) {
	r := newRig(t, User{Name: "Dana@x", Password: "secret"})
	site := echo(t)
	s := r.seated(t, "dana@x", "secret", "laptop").connect(t, site)
	if s.status != http.StatusOK {
		t.Fatalf("status %d", s.status)
	}
	sent := bytes.Repeat([]byte("0123456789abcdef"), 20_000)
	go func() {
		_, _ = s.Write(sent)
		_ = s.Close()
	}()
	got, err := io.ReadAll(s)
	if err != nil || !bytes.Equal(got, sent) {
		t.Fatalf("got %d of %d bytes back, %v", len(got), len(sent), err)
	}
	want := Traffic{Tag: "in-7", Email: "Dana@x", Up: int64(len(sent)), Down: int64(len(sent))}
	eventually(t, "all of it is counted", func() bool { return r.m.Unbilled()["Dana@x"] == want.Up+want.Down })
	used, online := r.m.CollectTraffic()
	if len(used) != 1 || used[0] != want {
		t.Fatalf("billed %+v, want %+v", used, want)
	}
	if len(online) != 1 || online[0] != "Dana@x" {
		t.Fatalf("online %v", online)
	}
	if again, _ := r.m.CollectTraffic(); len(again) != 0 {
		t.Fatalf("billed twice: %+v", again)
	}
}

func TestTunnelOverHTTP1(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"})
	site := echo(t)
	conn, err := tls.Dial("tcp", r.addr, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// What a browser sends right behind the request must reach the site too.
	_, _ = io.WriteString(conn, "CONNECT "+site+" HTTP/1.1\r\nHost: "+site+"\r\nProxy-Authorization: "+basic("dana", "secret")+"\r\n\r\nhello")
	in := bufio.NewReader(conn)
	line, _ := in.ReadString('\n')
	if !strings.HasPrefix(line, "HTTP/1.1 200 ") {
		t.Fatalf("answer %q", line)
	}
	_, _ = in.ReadString('\n')
	got := make([]byte, 5)
	if _, err := io.ReadFull(in, got); err != nil || string(got) != "hello" {
		t.Fatalf("got %q, %v", got, err)
	}
	conn.Close()
	eventually(t, "the connection is let go of", func() bool {
		_, online := r.m.CollectTraffic()
		return len(online) == 0
	})
}

func TestPlainSitesPassOn(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"})
	var seen http.Header
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		seen = req.Header.Clone()
		_, _ = io.WriteString(w, req.Method+" "+req.Host+req.URL.String())
	}))
	defer site.Close()
	b := r.browser(t, "dana", "secret")
	req := httptest.NewRequest(http.MethodGet, site.URL+"/a?b=1", nil).WithContext(t.Context())
	req.RequestURI = ""
	req.Header.Set("Proxy-Authorization", b.auth)
	res, err := b.conn.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	if want := "GET " + strings.TrimPrefix(site.URL, "http://") + "/a?b=1"; string(body) != want {
		t.Fatalf("got %d %q, want %q", res.StatusCode, body, want)
	}
	if status, body := b.ask(t, http.MethodGet, SelfPath); status != http.StatusOK || body != `{"ok":true}` {
		t.Fatalf("a question to the proxy itself was passed on: %d %q", status, body)
	}
	if seen.Get("Proxy-Authorization") != "" || seen.Get("X-Forwarded-For") != "" {
		t.Fatalf("the site was told of the proxy's user: %v", seen)
	}
}

func (b *browser) visit(t *testing.T, address, auth string) (int, http.Header) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, address, nil).WithContext(t.Context())
	req.RequestURI = ""
	if auth != "" {
		req.Header.Set("Proxy-Authorization", auth)
	}
	res, err := b.conn.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	return res.StatusCode, res.Header
}

func TestStrangersFindAnOrdinaryServer(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"})
	b := r.browser(t, "", "")
	b.auth, b.login = "", ""
	for _, path := range []string{"/", SelfPath} {
		if status, body := b.ask(t, http.MethodGet, path); status != http.StatusNotFound || body != "404 page not found" {
			t.Errorf("%s: %d %q", path, status, body)
		}
	}
	unknown := basic("nobody", "guess")
	for _, auth := range []string{"", unknown} {
		b.auth = auth
		if s := b.connect(t, "example.com:443"); s.status != http.StatusMethodNotAllowed {
			t.Errorf("a tunnel with login %q: %d", auth, s.status)
		}
		if status, header := b.visit(t, "http://example.com/", auth); status != http.StatusNotFound || header.Get("Proxy-Authenticate") != "" {
			t.Errorf("another site with login %q: %d %v", auth, status, header)
		}
	}

	hideFromStrangers = false
	t.Cleanup(func() { hideFromStrangers = true })
	for _, auth := range []string{"", unknown} {
		b.auth = auth
		if s := b.connect(t, "example.com:443"); s.status != http.StatusProxyAuthRequired {
			t.Errorf("not hidden, a tunnel with login %q: %d", auth, s.status)
		}
		if status, header := b.visit(t, "http://example.com/", auth); status != http.StatusProxyAuthRequired || header.Get("Proxy-Authenticate") == "" {
			t.Errorf("not hidden, another site with login %q: %d %v", auth, status, header)
		}
	}
}

func TestAKnownAccountIsAskedForItsLogin(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"})
	b := r.seated(t, "dana", "secret", "laptop")
	good := b.auth
	if s := b.connect(t, echo(t)); s.status != http.StatusOK {
		t.Fatalf("the seat's secret: %d", s.status)
	}
	_, others := DeviceLogin("dana", "secret", "phone")
	for name, auth := range map[string]string{
		"the device login": b.login, "another device's": basic(b.name, others), "a wrong password": basic("dana", "guess"),
	} {
		b.auth = auth
		if s := b.connect(t, "example.com:443"); s.status != http.StatusProxyAuthRequired {
			t.Errorf("%s: %d", name, s.status)
		}
	}
	b.auth = good
	if s := b.connect(t, echo(t)); s.status != http.StatusOK {
		t.Errorf("the seat's secret: %d", s.status)
	}
}

// A browser whose secret was refused forgets it at once and sends what starts meanwhile without a login
// until its extension gives the next. Turned away as a stranger's, those requests fail for good.
func TestAConnectionTheProxyShowedItselfOnIsAskedForTheLogin(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"})
	site := echo(t)
	b := r.seated(t, "dana", "secret", "laptop")
	seat := b.auth
	r.m.StopAll()
	if err := r.m.Ensure(r.inst); err != nil {
		t.Fatal(err)
	}
	after := r.signedIn(t, "dana", "secret", "laptop")
	after.auth = seat
	if s := after.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("the secret of before the restart: %d", s.status)
	}
	after.auth = ""
	if s := after.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Errorf("a tunnel without a login, on that connection: %d", s.status)
	}
	if status, header := after.visit(t, "http://example.com/", ""); status != http.StatusProxyAuthRequired || header.Get("Proxy-Authenticate") == "" {
		t.Errorf("a plain site without a login, on that connection: %d %v", status, header)
	}
	if _, got := after.take(t); got.Secret == "" {
		t.Fatalf("no seat after the restart: %+v", got)
	}
	if s := after.connect(t, site); s.status != http.StatusOK {
		t.Errorf("the new secret on that connection: %d", s.status)
	}
	after.auth = ""
	if s := after.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Errorf("without a login, on a connection that carried traffic: %d", s.status)
	}
	stranger := r.browser(t, "", "")
	stranger.auth = ""
	if s := stranger.connect(t, site); s.status != http.StatusMethodNotAllowed {
		t.Errorf("a connection of its own without a login: %d", s.status)
	}
}

func TestAKnockAsksForTheLogin(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"}, User{Name: "omid", Password: "other"})
	b := r.signedIn(t, "dana", "secret", "laptop")
	_, got := b.take(t)
	if !strings.HasSuffix(got.Knock, ".invalid") || got.RenewIn != 600 {
		t.Fatalf("given %+v", got)
	}
	knock := "http://" + got.Knock + "/"
	if status, header := b.visit(t, knock, ""); status != http.StatusProxyAuthRequired || header.Get("Proxy-Authenticate") == "" {
		t.Errorf("without a login: %d %v", status, header)
	}
	if status, _ := b.visit(t, knock, b.auth); status != http.StatusNoContent {
		t.Errorf("with it: %d", status)
	}
	if status, _ := r.browser(t, "", "").visit(t, "http://"+strings.Repeat("a", 24)+".invalid/", ""); status != http.StatusNotFound {
		t.Errorf("a knock nobody was given: %d", status)
	}
	if status, _ := b.ask(t, http.MethodDelete, SelfPath); status != http.StatusOK {
		t.Fatal(status)
	}
	if status, _ := r.browser(t, "", "").visit(t, knock, ""); status != http.StatusNotFound {
		t.Errorf("the knock of a browser that left: %d", status)
	}
}

func TestSwitchedOffAccountIsToldWhy(t *testing.T) {
	SetUnserved(func(name string) (string, string) {
		if name == "ended" {
			return "secret", seats.ReasonExpired
		}
		return "", ""
	})
	t.Cleanup(func() { unserved.Store(nil) })
	r := newRig(t)
	name, secret := DeviceLogin("ended", "secret", "laptop")
	b := r.browser(t, name, secret)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if status, body := b.ask(t, method, SelfPath); status != http.StatusForbidden || body != `{"ok":false,"error":"expired"}` {
			t.Errorf("%s: told %d %s", method, status, body)
		}
	}
	if s := b.connect(t, "example.com:443"); s.status != http.StatusForbidden {
		t.Errorf("a tunnel: %d", s.status)
	}
	_, wrong := DeviceLogin("ended", "guess", "laptop")
	if status, body := r.browser(t, name, wrong).ask(t, http.MethodGet, SelfPath); status != http.StatusUnauthorized || body != `{"ok":false,"error":"login"}` {
		t.Errorf("a wrong secret learned of the account: %d %s", status, body)
	}
}

func TestUserLimitCountsBrowsers(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret", MaxSessions: 1})
	site := echo(t)
	laptop, phone := r.seated(t, "dana", "secret", "laptop"), r.signedIn(t, "dana", "secret", "phone")
	// The first requests of a browser come together; they are one device.
	statuses := make(chan int, 8)
	for range cap(statuses) {
		go func() { statuses <- laptop.connect(t, site).status }()
	}
	for range cap(statuses) {
		if status := <-statuses; status != http.StatusOK {
			t.Fatalf("the first device got %d", status)
		}
	}
	second := r.browser(t, laptop.name, "")
	second.auth = laptop.auth
	if s := second.connect(t, site); s.status != http.StatusOK {
		t.Fatalf("its second connection got %d", s.status)
	}
	if status, body := phone.ask(t, http.MethodGet, SelfPath); status != http.StatusOK {
		t.Fatalf("asking takes no seat, got %d %s", status, body)
	}
	if status, body := phone.ask(t, http.MethodPost, SelfPath); status != http.StatusForbidden || body != `{"ok":false,"error":"userLimit"}` {
		t.Fatalf("the second device got %d %s", status, body)
	}
	if status, _ := laptop.ask(t, http.MethodDelete, SelfPath); status != http.StatusOK {
		t.Fatalf("leaving got %d", status)
	}
	third := r.browser(t, laptop.name, "")
	third.auth = laptop.auth
	if s := third.connect(t, site); s.status != http.StatusProxyAuthRequired {
		t.Fatalf("the secret of a browser that left got %d", s.status)
	}
	eventually(t, "the seat is free", func() bool {
		status, _ := phone.ask(t, http.MethodPost, SelfPath)
		return status == http.StatusOK
	})
}

func TestABrowserMovesBetweenPlacesOnItsOneSeat(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret", MaxSessions: 1})
	second := *r
	second.inst.Id, second.inst.Tag, second.inst.Port = 8, "in-8", freePort(t)
	second.addr = net.JoinHostPort("127.0.0.1", itoa(second.inst.Port))
	if err := r.m.Ensure(second.inst); err != nil {
		t.Fatal(err)
	}
	site := echo(t)
	// There, back, and there again: leaving a place must not shut the browser out of it.
	for i, place := range []*rig{r, &second, r, &second} {
		b := place.seated(t, "dana", "secret", "laptop")
		if s := b.connect(t, site); s.status != http.StatusOK {
			t.Fatalf("move %d: a tunnel got %d", i, s.status)
		}
		if held := r.m.seats.Seats("dana"); len(held) != 1 || held[0].Inbound != place.inst.Id {
			t.Fatalf("move %d: seats %+v", i, held)
		}
	}
}

func TestDisconnectedByAdminStaysOut(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"})
	b := r.seated(t, "dana", "secret", "laptop")
	s := b.connect(t, echo(t))
	held := r.m.seats.Seats("dana")
	if len(held) != 1 || held[0].Protocol != "browser" || held[0].Inbound != 7 || held[0].Remote != "127.0.0.1" {
		t.Fatalf("seats %+v", held)
	}
	if !r.m.seats.End(held[0].ID) {
		t.Fatal("the seat could not be ended")
	}
	waitClosed(t, s)
	if status, body := r.signedIn(t, "dana", "secret", "laptop").ask(t, http.MethodPost, SelfPath); status != http.StatusForbidden || body != `{"ok":false,"error":"ended"}` {
		t.Fatalf("back with %d %s", status, body)
	}
}

func TestDroppedUserIsCutAndBilled(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"}, User{Name: "omid", Password: "other"})
	site := echo(t)
	dropped, kept := r.browser(t, "dana", "secret").connect(t, site), r.browser(t, "omid", "other").connect(t, site)
	for _, s := range []*stream{dropped, kept} {
		_, _ = io.WriteString(s, "hi")
		if _, err := io.ReadFull(s, make([]byte, 2)); err != nil {
			t.Fatal(err)
		}
	}
	r.inst.Users = r.inst.Users[1:]
	if err := r.m.Ensure(r.inst); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, dropped)
	_, _ = io.WriteString(kept, "ho")
	if _, err := io.ReadFull(kept, make([]byte, 2)); err != nil {
		t.Fatalf("another user was cut: %v", err)
	}
	// The last bytes may be counted a moment after they arrived, also those of the session cut.
	billed := map[string]int64{}
	eventually(t, "both are billed", func() bool {
		used, _ := r.m.CollectTraffic()
		for _, u := range used {
			billed[u.Email] += u.Up + u.Down
		}
		return billed["dana"] == 4 && billed["omid"] == 8
	})
}

func TestSpeedLimitHoldsBothWays(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret", Mbps: 8})
	s := r.browser(t, "dana", "secret").connect(t, echo(t))
	payload := make([]byte, 1_500_000)
	start := time.Now()
	go func() {
		_, _ = s.Write(payload)
		_ = s.Close()
	}()
	n, err := io.Copy(io.Discard, s)
	took := time.Since(start)
	// A megabyte a second, less the burst of a tenth of one.
	if err != nil || n != int64(len(payload)) || took < 1300*time.Millisecond || took > 4*time.Second {
		t.Fatalf("%d bytes in %v, %v", n, took, err)
	}
}

func TestServerItselfIsOutOfReach(t *testing.T) {
	r := newRig(t, User{Name: "dana", Password: "secret"})
	site := echo(t)
	allowed = public
	b := r.browser(t, "dana", "secret")
	_, port, _ := net.SplitHostPort(site)
	for _, target := range []string{
		site, "localhost:" + port, "[::1]:" + port, "[::ffff:127.0.0.1]:" + port, "0.0.0.0:" + port,
		"169.254.169.254:80", "10.0.0.1:443", "192.168.1.1:443", "100.100.1.1:443", "[fd00::1]:443", "[64:ff9b::a00:1]:443", "192.0.2.1:25",
	} {
		if s := b.connect(t, target); s.status != http.StatusForbidden {
			t.Errorf("%s: %d", target, s.status)
		}
	}
}

func TestRenewedCertificateIsServedWithoutARestart(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := writePair(t, dir, domain)
	cert, err := loadCertificate(certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := cert.get(nil)
	writePair(t, dir, domain)
	_ = os.Chtimes(certFile, time.Now(), time.Now().Add(time.Minute))
	cert.checked = time.Now().Add(-time.Minute)
	if second, _ := cert.get(nil); bytes.Equal(first.Certificate[0], second.Certificate[0]) {
		t.Fatal("the old certificate is still served")
	}
	_ = os.WriteFile(keyFile, []byte("half"), 0o600)
	cert.checked = time.Now().Add(-time.Minute)
	if kept, err := cert.get(nil); err != nil || kept == nil {
		t.Fatalf("a pair caught half written broke it: %v", err)
	}
}

func TestSettings(t *testing.T) {
	certFile, keyFile := writePair(t, t.TempDir(), domain)
	good := `{"server":{"domain":" DE.example.com. ","certificateFile":"` + certFile + `","keyFile":"` + keyFile + `"},"clients":[
		{"email":"dana","password":"secret","enable":true,"userLimit":2,"limitIp":3,"speedLimit":20},{"email":"off","password":"x","enable":false},
		{"email":"omid","password":"other","enable":true,"limitIp":2}]}`
	out, server, err := NormalizeSettings(good)
	if err != nil {
		t.Fatal(err)
	}
	if server.Domain != domain || server.CheckCertificate() != nil {
		t.Fatalf("read %+v, %v", server, server.CheckCertificate())
	}
	inst, ok := InstanceFromInbound(&model.Inbound{Id: 3, Tag: "t", Port: 443, Protocol: model.Browser, Settings: out})
	// Without a user limit, the IP limit is what holds an account's browsers.
	want := []User{{Name: "dana", Password: "secret", MaxSessions: 2, Mbps: 20}, {Name: "omid", Password: "other", MaxAddresses: 2}}
	if !ok || !slices.Equal(inst.Users, want) {
		t.Fatalf("instance %+v", inst)
	}
	server.Domain = "fi.example.com"
	if err := server.CheckCertificate(); err == nil {
		t.Error("a certificate for another name passed")
	}
	for name, settings := range map[string]string{
		"no server":      `{"clients":[]}`,
		"no domain":      `{"server":{"certificateFile":"a","keyFile":"b"}}`,
		"a bare word":    `{"server":{"domain":"localhost","certificateFile":"a","keyFile":"b"}}`,
		"a link":         `{"server":{"domain":"https://de.example.com","certificateFile":"a","keyFile":"b"}}`,
		"no certificate": `{"server":{"domain":"de.example.com"}}`,
	} {
		if _, _, err := NormalizeSettings(settings); err == nil {
			t.Errorf("%s passed", name)
		}
	}
}
