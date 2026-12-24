package openvpn

import (
	"bufio"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

const (
	byteCountInterval = 2

	// A login that never completes its handshake sends no disconnect, so its
	// slot is given back after OpenVPN's own handshake window has passed.
	pendingSessionTTL = 90 * time.Second

	killRestart = "RESTART"
	killHalt    = "HALT"
	// The server serves a killed client five seconds longer; it is dropped once it has had the message.
	killDelivered = time.Second

	// How long a login waits while the devices in its way are asked for a sign of life; clients wait 60 s.
	loginPatience = 30 * time.Second

	// The texts an app shows its user. A wrong password reads the same for every account there is or is not.
	deniedLogin  = "Access denied. Check the account and its password."
	deniedDevice = "Access denied. This account is connected on its maximum number of devices. Disconnect another one, then try again."
)

// deniedText is what a user whose password was right is told about an account that is not served.
var deniedText = map[string]string{
	seats.ReasonExpired:  "Access denied. This account has expired.",
	seats.ReasonQuota:    "Access denied. This account has used up its traffic.",
	seats.ReasonDisabled: "Access denied. This account is switched off.",
}

// Unserved looks up an account the servers do not hold: its password and why it is not served.
type Unserved func(name string) (password, reason string)

var unserved atomic.Pointer[Unserved]

// SetUnserved lets a refused user be told why; f runs on the failed login's own goroutine.
func SetUnserved(f Unserved) { unserved.Store(&f) }

type session struct {
	user        string
	established bool
	closing     bool
	authorized  time.Time
	in, out     int64
	// readAt is when OpenVPN last reported in and out, zero until it has.
	readAt time.Time
	// read is when in and out were last known: at the login, nothing.
	read time.Time
	// remote is the client's address and port, which the server drops it by.
	remote string
	// addrs are the tunnel addresses OpenVPN gave the session.
	addrs []netip.Prefix
}

type usage struct{ up, down int64 }

// control is the panel's side of one openvpn management connection: it answers
// every login, tracks the live sessions and gathers their traffic.
type control struct {
	conn io.ReadWriteCloser
	now  func() time.Time

	// seats holds the user limit across this panel's engines; owner prefixes this server's seats.
	seats   *seats.Ledger
	inbound int
	owner   string
	proto   string

	writeMu sync.Mutex

	mu       sync.Mutex
	users    map[string]User
	sessions map[uint64]*session
	unbilled map[string]usage
	looked   time.Time

	ready     chan struct{}
	readyOnce sync.Once
	done      chan struct{}
}

func newControl(conn io.ReadWriteCloser, inbound int, users []User) *control {
	c := &control{
		conn:     conn,
		now:      time.Now,
		seats:    seats.Local(),
		inbound:  inbound,
		proto:    ProtoUDP,
		owner:    seats.NewOwner("openvpn", inbound),
		users:    map[string]User{},
		sessions: map[uint64]*session{},
		unbilled: map[string]usage{},
		ready:    make(chan struct{}),
		done:     make(chan struct{}),
	}
	for _, u := range users {
		c.users[u.Name] = u
	}
	return c
}

func (c *control) send(command string) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, _ = io.WriteString(c.conn, command+"\n")
}

func (c *control) close() { _ = c.conn.Close() }

func (c *control) seatID(cid uint64) string { return c.owner + strconv.FormatUint(cid, 10) }

// cut disconnects a session that lost its seat: with RESTART the client dials again and is
// told why it may not, with HALT it stays away.
func (c *control) cut(cid uint64, message string) {
	c.mu.Lock()
	s := c.sessions[cid]
	if s != nil {
		s.closing = true
	}
	c.mu.Unlock()
	if s != nil {
		c.kill(cid, s.remote, message)
	}
}

// kill tells a client to leave and drops it a moment later: up to five seconds more of a
// session cut for its quota or its seat went on at full speed.
func (c *control) kill(cid uint64, remote, message string) {
	c.send(fmt.Sprintf("client-kill %d %s", cid, message))
	if remote == "" {
		return
	}
	time.AfterFunc(killDelivered, func() {
		c.mu.Lock()
		_, still := c.sessions[cid]
		c.mu.Unlock()
		if still {
			// OpenVPN 2.7 wants the transport named as well and does not know the older form.
			c.send("kill " + remote)
			c.send("kill " + c.proto + ":" + remote)
		}
	})
}

func (c *control) grant(cid, kid uint64) { c.send(fmt.Sprintf("client-auth-nt %d %d", cid, kid)) }

func (c *control) deny(cid, kid uint64, text string) {
	c.send(fmt.Sprintf("client-deny %d %d %q %q", cid, kid, "refused by the panel", text))
}

type clientEvent struct {
	kind     string
	cid, kid uint64
	env      map[string]string
}

// The only values the panel acts on; the rest of a client's environment is dropped.
var keptEnv = map[string]bool{
	"username": true, "password": true, "bytes_received": true, "bytes_sent": true,
	"ifconfig_pool_remote_ip": true, "ifconfig_pool_remote_ip6": true,
	"untrusted_ip": true, "untrusted_ip6": true, "untrusted_port": true, envDevice: true, envHardware: true,
}

// What a client with push-peer-info says of itself: the panel's own name for the device, and
// the address of its network card.
const (
	envDevice   = "UV_DEVICE"
	envHardware = "IV_HWADDR"
)

// deviceOf tells one device of an account from another, "" when the client does not say. The
// value never leaves the server as it came: a network card's address follows its owner.
func deviceOf(env map[string]string) string {
	id := env[envDevice]
	if id == "" {
		// What Android and iOS answer every app instead of the real one.
		if id = strings.ToLower(env[envHardware]); id == "02:00:00:00:00:00" || id == "00:00:00:00:00:00" {
			return ""
		}
	}
	if id == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("openvpn device\x00" + id))
	return hex.EncodeToString(sum[:8])
}

// remoteEndpoint names a client the way the management command "kill" takes it; the server
// tells IPv6 clients apart by cid alone.
func remoteEndpoint(env map[string]string) string {
	if env["untrusted_ip"] == "" || env["untrusted_port"] == "" {
		return ""
	}
	return env["untrusted_ip"] + ":" + env["untrusted_port"]
}

func remoteOf(env map[string]string) string {
	if ip := env["untrusted_ip"]; ip != "" {
		return ip
	}
	return env["untrusted_ip6"]
}

// parseClientEvent reads the first line of a multi-line client notification.
func parseClientEvent(line string) *clientEvent {
	kind, rest, _ := strings.Cut(strings.TrimPrefix(line, ">CLIENT:"), ",")
	ids := strings.Split(rest, ",")
	ev := &clientEvent{kind: kind, env: map[string]string{}}
	var err error
	switch kind {
	case "CONNECT", "REAUTH":
		if len(ids) != 2 {
			return nil
		}
		if ev.kid, err = strconv.ParseUint(ids[1], 10, 64); err != nil {
			return nil
		}
	case "ESTABLISHED", "DISCONNECT":
		if len(ids) != 1 {
			return nil
		}
	default:
		return nil
	}
	if ev.cid, err = strconv.ParseUint(ids[0], 10, 64); err != nil {
		return nil
	}
	return ev
}

// serve reads the management connection until it closes.
func (c *control) serve() {
	defer close(c.done)
	// The server's sessions end with its management connection.
	defer c.seats.ReleaseAll(c.owner)
	c.send("state on")
	c.send(fmt.Sprintf("bytecount %d", byteCountInterval))

	reader := bufio.NewReaderSize(c.conn, 64*1024)
	var ev *clientEvent
	for {
		raw, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line := strings.TrimRight(raw, "\r\n")
		switch {
		case strings.HasPrefix(line, ">CLIENT:ENV,"):
			if ev == nil {
				continue
			}
			pair := strings.TrimPrefix(line, ">CLIENT:ENV,")
			if pair == "END" {
				c.handle(ev)
				ev = nil
				continue
			}
			if key, value, _ := strings.Cut(pair, "="); keptEnv[key] {
				ev.env[key] = value
			}
		case strings.HasPrefix(line, ">CLIENT:"):
			ev = parseClientEvent(line)
		case strings.HasPrefix(line, ">BYTECOUNT_CLI:"):
			c.recordByteCount(strings.TrimPrefix(line, ">BYTECOUNT_CLI:"))
		case strings.HasPrefix(line, statusRow):
			c.recordStatus(line)
		case strings.HasPrefix(line, ">HOLD:"):
			c.send("hold release")
		case strings.HasPrefix(line, ">STATE:"):
			if strings.Contains(line, ",CONNECTED,") {
				c.readyOnce.Do(func() { close(c.ready) })
			}
		case strings.HasPrefix(line, ">FATAL:"):
			logger.Warning("openvpn: ", strings.TrimPrefix(line, ">FATAL:"))
		}
	}
}

func (c *control) handle(ev *clientEvent) {
	switch ev.kind {
	case "CONNECT", "REAUTH":
		c.authorize(ev)
	case "ESTABLISHED":
		c.mu.Lock()
		if s := c.sessions[ev.cid]; s != nil {
			s.established = true
			s.addrs = poolAddresses(ev.env)
			c.seats.Confirm(c.seatID(ev.cid), ev.env["ifconfig_pool_remote_ip"])
		}
		c.mu.Unlock()
		notifySessionsChanged()
	case "DISCONNECT":
		in, errIn := strconv.ParseInt(ev.env["bytes_received"], 10, 64)
		out, errOut := strconv.ParseInt(ev.env["bytes_sent"], 10, 64)
		c.mu.Lock()
		if errIn == nil && errOut == nil {
			c.billLocked(ev.cid, in, out)
		}
		delete(c.sessions, ev.cid)
		c.seats.Release(c.seatID(ev.cid))
		c.mu.Unlock()
		c.seats.Withdraw(c.seatID(ev.cid))
		notifySessionsChanged()
	}
}

func poolAddresses(env map[string]string) []netip.Prefix {
	var out []netip.Prefix
	for _, key := range []string{"ifconfig_pool_remote_ip", "ifconfig_pool_remote_ip6"} {
		if addr, err := netip.ParseAddr(env[key]); err == nil {
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return out
}

// addresses returns the tunnel addresses of each account's live sessions.
func (c *control) addresses() map[string][]netip.Prefix {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string][]netip.Prefix{}
	for _, s := range c.sessions {
		if s.established && !s.closing && len(s.addrs) > 0 {
			out[s.user] = append(out[s.user], s.addrs...)
		}
	}
	return out
}

// authorize answers a login or a renegotiation, at once or, when the account's seats are
// taken, after the ledger has found out whether the devices in them are still there.
func (c *control) authorize(ev *clientEvent) {
	cid, kid, username := ev.cid, ev.kid, ev.env["username"]
	c.mu.Lock()
	user, known := c.users[username]
	if !known || subtle.ConstantTimeCompare([]byte(user.Password), []byte(ev.env["password"])) != 1 {
		delete(c.sessions, cid)
		c.seats.Release(c.seatID(cid))
		c.mu.Unlock()
		go c.refuse(ev, known)
		return
	}
	if existing := c.sessions[cid]; existing != nil && existing.user == username {
		c.mu.Unlock()
		c.grant(cid, kid)
		return
	}
	c.forgetUnfinishedLocked()
	c.mu.Unlock()

	hold := seats.Hold{
		ID: c.seatID(cid), Account: username, Protocol: "openvpn", Inbound: c.inbound,
		Device: deviceOf(ev.env), Remote: remoteOf(ev.env), Speaks: true, Look: c.look,
		Kick: func() { c.cut(cid, killRestart) }, End: func() { c.cut(cid, killHalt) },
	}
	c.seats.Request(hold, user.MaxSessions, pendingSessionTTL, loginPatience, func(granted bool) {
		if !granted {
			c.deny(cid, kid, deniedDevice)
			return
		}
		c.mu.Lock()
		// The account may have been changed or switched off while the login waited.
		now, still := c.users[username]
		if still = still && now.Password == user.Password; still {
			c.sessions[cid] = &session{user: username, authorized: c.now(), read: c.now(), remote: remoteEndpoint(ev.env)}
		} else {
			c.seats.Release(c.seatID(cid))
		}
		c.mu.Unlock()
		if !still {
			c.deny(cid, kid, deniedLogin)
			return
		}
		c.grant(cid, kid)
	})
}

// refuse turns away a login this server cannot match, telling a user who knows the password
// of an account that is not served what became of it.
func (c *control) refuse(ev *clientEvent, known bool) {
	name, text := ev.env["username"], deniedLogin
	r := seats.Refusal{Account: name, Protocol: "openvpn", Inbound: c.inbound, Remote: remoteOf(ev.env), Reason: seats.ReasonLogin}
	if lookup := unserved.Load(); lookup != nil && !known && name != "" {
		password, reason := (*lookup)(name)
		if t := deniedText[reason]; t != "" && subtle.ConstantTimeCompare([]byte(password), []byte(ev.env["password"])) == 1 {
			r.Reason, text = reason, t
		}
	}
	c.seats.Refuse(r)
	c.deny(ev.cid, ev.kid, text)
}

// forgetUnfinishedLocked drops logins that never became a session; their seats lapse in the ledger.
func (c *control) forgetUnfinishedLocked() {
	for cid, s := range c.sessions {
		if !s.established && c.now().Sub(s.authorized) > pendingSessionTTL {
			delete(c.sessions, cid)
			c.seats.Release(c.seatID(cid))
		}
	}
}

// Every client's row in the answer to "status 3", tab-separated.
const (
	statusRow      = "CLIENT_LIST\t"
	statusReceived = 5
	statusSent     = 6
	statusClientID = 10
	// One answer holds every client's counters, whichever of them were asked for.
	lookGap = 500 * time.Millisecond
)

// look has the server print every session's counters. It reports them unasked only every five
// seconds, and then with what a session sent before it died.
func (c *control) look() {
	c.mu.Lock()
	recent := c.now().Sub(c.looked) < lookGap
	if !recent {
		c.looked = c.now()
	}
	c.mu.Unlock()
	if !recent {
		c.send("status 3")
	}
}

func (c *control) recordStatus(line string) {
	if f := strings.Split(line, "\t"); len(f) > statusClientID {
		c.recordByteCount(f[statusClientID] + "," + f[statusReceived] + "," + f[statusSent])
	}
}

func (c *control) recordByteCount(fields string) {
	parts := strings.Split(fields, ",")
	if len(parts) != 3 {
		return
	}
	cid, errCid := strconv.ParseUint(parts[0], 10, 64)
	in, errIn := strconv.ParseInt(parts[1], 10, 64)
	out, errOut := strconv.ParseInt(parts[2], 10, 64)
	if errCid != nil || errIn != nil || errOut != nil {
		return
	}
	c.mu.Lock()
	c.billLocked(cid, in, out)
	if s := c.sessions[cid]; s != nil {
		s.readAt = c.now()
	}
	c.mu.Unlock()
}

// billLocked charges a session's owner for what its counters grew by. What the
// server received is the account's upload.
func (c *control) billLocked(cid uint64, in, out int64) {
	s := c.sessions[cid]
	if s == nil {
		return
	}
	up, down := max(in-s.in, 0), max(out-s.out, 0)
	if up > 0 {
		c.seats.Heard(c.seatID(cid), s.read)
	}
	s.in, s.out, s.read = max(in, s.in), max(out, s.out), c.now()
	if up == 0 && down == 0 {
		return
	}
	total := c.unbilled[s.user]
	total.up += up
	total.down += down
	c.unbilled[s.user] = total
}

// setUsers replaces the accounts and disconnects every session the new set no
// longer allows: a removed account, a changed password, a lowered device cap.
func (c *control) setUsers(users []User) {
	next := make(map[string]User, len(users))
	for _, u := range users {
		next[u.Name] = u
	}
	c.mu.Lock()
	kill := map[uint64]string{}
	for cid, s := range c.sessions {
		if s.closing {
			continue
		}
		user, kept := next[s.user]
		if !kept || user.Password != c.users[s.user].Password {
			kill[cid] = s.remote
			s.closing = true
			c.seats.Release(c.seatID(cid))
		}
	}
	var limited []User
	for name, u := range next {
		if old, had := c.users[name]; !had || u.MaxSessions != old.MaxSessions {
			limited = append(limited, u)
		}
	}
	c.users = next
	c.mu.Unlock()

	for _, cid := range slices.Sorted(maps.Keys(kill)) {
		c.kill(cid, kill[cid], killRestart)
	}
	// A changed cap is the ledger's to apply: under a lower one the account's newest seats go, on any protocol.
	for _, u := range limited {
		c.seats.Limit(u.Name, u.MaxSessions)
	}
}

// drain returns the traffic gathered since the last call and the accounts
// that are connected right now.
func (c *control) drain() (map[string]usage, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	traffic := c.unbilled
	c.unbilled = map[string]usage{}
	seen := map[string]bool{}
	var online []string
	for _, s := range c.sessions {
		if s.established && !s.closing && !seen[s.user] {
			seen[s.user] = true
			online = append(online, s.user)
		}
	}
	slices.Sort(online)
	return traffic, online
}
