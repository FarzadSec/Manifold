package l2tp

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

const (
	deniedLogin  = "Access denied"
	deniedDevice = "This account is connected on its maximum number of devices"

	// A granted login holds a device seat this long while its session comes up.
	pendingLoginTTL = 30 * time.Second
	// Nothing pppd or its scripts send takes longer than this to read.
	requestTimeout = 5 * time.Second
	// How long a login waits while the devices in its way are asked for a sign of life.
	loginPatience = 20 * time.Second
)

// Unserved looks up an account the server does not hold: its password and why it is not served.
type Unserved func(name string) (password, reason string)

var unserved atomic.Pointer[Unserved]

// SetUnserved lets the refusals an admin reads name the reason; the client's system shows its own text.
func SetUnserved(f Unserved) { unserved.Store(&f) }

// request is what a helper started by pppd asks or tells the panel.
type request struct {
	Op        string `json:"op"`
	User      string `json:"user,omitempty"`
	Challenge string `json:"challenge,omitempty"`
	Response  string `json:"response,omitempty"`
	Interface string `json:"interface,omitempty"`
	PID       int    `json:"pid,omitempty"`
	Address   string `json:"address,omitempty"`
	Peer      string `json:"peer,omitempty"`
	// Sent and Received are pppd's totals for a finished session, from the server's side.
	Sent     int64 `json:"sent,omitempty"`
	Received int64 `json:"received,omitempty"`
}

type reply struct {
	OK    bool   `json:"ok"`
	Key   string `json:"key,omitempty"`
	Error string `json:"error,omitempty"`
	// seat is what a granted login holds until its link is up.
	seat string
}

type usage struct{ up, down int64 }

type pendingLogin struct {
	seat string
	at   time.Time
}

type session struct {
	user   string
	ifname string
	// rx and tx are the interface counters already billed.
	rx, tx int64
	// spoken is what the device had sent by the reading at read, pppd's echo replies included.
	spoken int64
	read   time.Time
}

// control answers pppd's helpers for one inbound: it decides logins against
// the account table and follows every session from link up to link down.
type control struct {
	mu       sync.Mutex
	listener net.Listener
	users    map[string]User
	sessions map[int]*session
	// pending are the seats of granted logins whose links have not come up yet, oldest first.
	pending  map[string][]pendingLogin
	unbilled map[string]usage
	done     chan struct{}
	closed   bool

	seats   *seats.Ledger
	inbound int
	owner   string
	logins  int

	counters func(ifname string) (rx, tx int64, ok bool)
	// control is what pppd itself has read: the link's own packets, which the interface does not count.
	control func(pid int) (int64, bool)
	alive   func(pid int) bool
	kill    func(pid int)
	now     func() time.Time
}

func newControl(socket string, inbound int, users []User) (*control, error) {
	_ = os.Remove(socket)
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	c := &control{
		listener: listener,
		sessions: map[int]*session{},
		pending:  map[string][]pendingLogin{},
		unbilled: map[string]usage{},
		done:     make(chan struct{}),
		counters: interfaceCounters,
		control:  bytesReadBy,
		alive:    isPppd,
		kill:     terminatePppd,
		now:      time.Now,
		seats:    seats.Local(),
		inbound:  inbound,
		owner:    seats.NewOwner("l2tp", inbound),
	}
	c.users = accountTable(users)
	return c, nil
}

// accountTable keys accounts the way people type them: without regard to case.
func accountTable(users []User) map[string]User {
	table := make(map[string]User, len(users))
	for _, u := range users {
		table[strings.ToLower(u.Name)] = u
	}
	return table
}

// accountOf strips the Windows domain pppd may pass along with a name.
func accountOf(name string) string {
	if cut := strings.LastIndexByte(name, '\\'); cut >= 0 {
		name = name[cut+1:]
	}
	return strings.ToLower(strings.TrimSpace(name))
}

func (c *control) serve() {
	defer close(c.done)
	for {
		conn, err := c.listener.Accept()
		if err != nil {
			return
		}
		go c.handle(conn)
	}
}

func (c *control) close() {
	_ = c.listener.Close()
	<-c.done
	// A helper still answering takes the lock first, so whatever it took is released here.
	c.mu.Lock()
	c.closed = true
	c.seats.ReleaseAll(c.owner)
	c.mu.Unlock()
}

func (c *control) sessionSeat(pid int) seats.Hold {
	return seats.Hold{ID: c.owner + "s" + strconv.Itoa(pid), Protocol: "l2tp", Inbound: c.inbound, Speaks: true, Kick: func() { c.kill(pid) }}
}

// watch tells the ledger which sessions' devices were heard since the last look. pppd asks for an
// echo every ten seconds, so a living one always is.
func (c *control) watch() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for pid, s := range c.sessions {
		if !c.alive(pid) {
			c.seats.Release(c.sessionSeat(pid).ID)
			continue
		}
		since := s.read
		s.read = c.now()
		rx, tx, read := c.counters(s.ifname)
		if read {
			c.chargeLocked(s, rx, tx)
		}
		own, known := c.control(pid)
		// Where pppd's reading cannot be seen its own echo test decides alone.
		if spoken := rx + own; spoken > s.spoken || !known {
			s.spoken = spoken
			c.seats.Heard(c.sessionSeat(pid).ID, since)
		}
	}
}

func (c *control) handle(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(requestTimeout))
	reader := bufio.NewReader(conn)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return
	}
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		return
	}
	var out reply
	switch req.Op {
	case "auth":
		// A helper that is gone reads no answer; whoever it asked for waits for nothing any more.
		_ = conn.SetDeadline(time.Time{})
		gone := make(chan struct{})
		go func() {
			defer close(gone)
			_, _ = reader.ReadByte()
		}()
		out = c.authorize(req, gone)
	case "up":
		c.sessionUp(req)
		out.OK = true
	case "down":
		c.sessionDown(req)
		out.OK = true
	default:
		out.Error = "unknown request"
	}
	answer, _ := json.Marshal(out)
	_ = conn.SetDeadline(time.Now().Add(requestTimeout))
	if _, err := conn.Write(append(answer, '\n')); err != nil && out.seat != "" {
		c.forgetLogin(accountOf(req.User), out.seat)
	}
}

// forgetLogin gives a granted login's seat back when its answer reached nobody.
func (c *control) forgetLogin(name, seat string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending[name] = slices.DeleteFunc(c.pending[name], func(p pendingLogin) bool { return p.seat == seat })
	c.seats.Release(seat)
}

// authorize decides a login; gone is closed when its helper ends before that.
func (c *control) authorize(req request, gone <-chan struct{}) reply {
	challenge, errC := hex.DecodeString(req.Challenge)
	response, errR := hex.DecodeString(req.Response)
	name := accountOf(req.User)
	c.mu.Lock()
	user, known := c.users[name]
	closed := c.closed
	c.logins++
	seat := c.owner + "p" + strconv.Itoa(c.logins)
	c.mu.Unlock()
	if errC != nil || errR != nil || closed {
		return reply{Error: deniedLogin}
	}
	key, ok := verifyMSCHAPv2(user.Password, challenge, response)
	if !known || !ok {
		c.refuse(req.Peer, name, known, challenge, response)
		return reply{Error: deniedLogin}
	}

	decided := make(chan bool, 1)
	hold := seats.Hold{ID: seat, Account: user.Name, Protocol: "l2tp", Inbound: c.inbound, Remote: req.Peer}
	c.seats.Request(hold, user.MaxSessions, pendingLoginTTL, loginPatience, func(granted bool) { decided <- granted })
	select {
	case ok = <-decided:
	case <-gone:
		c.seats.Withdraw(seat)
		if <-decided {
			c.seats.Release(seat)
		}
		return reply{Error: deniedLogin}
	}
	if !ok {
		logger.Infof("l2tp: %s was refused another device: its limit is %d", user.Name, user.MaxSessions)
		return reply{Error: deniedDevice}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// The account may have been changed or switched off while the login waited.
	if now, still := c.users[name]; !still || now.Password != user.Password || c.closed {
		c.seats.Release(seat)
		return reply{Error: deniedLogin}
	}
	c.pending[name] = append(c.freshPendingLocked(name), pendingLogin{seat: seat, at: c.now()})
	return reply{OK: true, Key: strings.ToUpper(hex.EncodeToString(key)), seat: seat}
}

// refuse records why a login was turned away, for the admin.
func (c *control) refuse(peer, name string, known bool, challenge, response []byte) {
	r := seats.Refusal{Account: name, Protocol: "l2tp", Inbound: c.inbound, Remote: peer, Reason: seats.ReasonLogin}
	if lookup := unserved.Load(); lookup != nil && !known && name != "" {
		password, reason := (*lookup)(name)
		if _, ok := verifyMSCHAPv2(password, challenge, response); ok && reason != "" {
			r.Reason = reason
		}
	}
	c.seats.Refuse(r)
}

// freshPendingLocked returns the account's logins still waiting for their links; the others have lapsed.
func (c *control) freshPendingLocked(name string) []pendingLogin {
	fresh := c.pending[name][:0]
	for _, p := range c.pending[name] {
		if c.now().Sub(p.at) < pendingLoginTTL {
			fresh = append(fresh, p)
		}
	}
	return fresh
}

func (c *control) sessionUp(req request) {
	name := accountOf(req.User)
	c.mu.Lock()
	defer c.mu.Unlock()
	waiting := c.freshPendingLocked(name)
	c.pending[name] = waiting
	user, known := c.users[name]
	if req.PID <= 1 || !known || c.closed {
		if len(waiting) > 0 {
			c.seats.Release(waiting[0].seat)
			c.pending[name] = waiting[1:]
		}
		if req.PID > 1 {
			// The account was switched off between its login and its link coming up.
			c.kill(req.PID)
		}
		return
	}
	seat := c.sessionSeat(req.PID)
	seat.Account, seat.Remote = user.Name, req.Peer
	moved := false
	// The oldest login's link may never come, and its seat be gone: this link is then a later one's.
	for len(c.pending[name]) > 0 && !moved {
		moved = c.seats.Move(c.pending[name][0].seat, seat, req.Address)
		c.pending[name] = c.pending[name][1:]
	}
	if !moved {
		// The login's seat lapsed or went to another connection; the link needs one of its own.
		if !c.seats.Take(seat, user.MaxSessions, 0) {
			logger.Infof("l2tp: cutting %s on %s: the account's devices are all connected", user.Name, req.Interface)
			c.kill(req.PID)
			return
		}
		c.seats.Confirm(seat.ID, req.Address)
	}
	c.sessions[req.PID] = &session{user: name, ifname: req.Interface, read: c.now()}
	logger.Infof("l2tp: %s connected from %s on %s as %s", user.Name, req.Peer, req.Interface, req.Address)
	notifySessionsChanged()
}

func (c *control) sessionDown(req request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.sessions[req.PID]
	if !ok {
		return
	}
	c.chargeLocked(s, req.Received, req.Sent)
	delete(c.sessions, req.PID)
	c.seats.Release(c.sessionSeat(req.PID).ID)
	notifySessionsChanged()
}

// interfaces returns the ppp interface of each live session, by the account's name.
func (c *control) interfaces() map[string][]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string][]string{}
	for pid, s := range c.sessions {
		if s.ifname != "" && c.alive(pid) {
			name := c.displayNameLocked(s.user)
			out[name] = append(out[name], s.ifname)
		}
	}
	return out
}

// chargeLocked bills what the counters grew by since the session was last read.
func (c *control) chargeLocked(s *session, rx, tx int64) {
	up, down := max(rx-s.rx, 0), max(tx-s.tx, 0)
	s.rx, s.tx = max(rx, s.rx), max(tx, s.tx)
	if up == 0 && down == 0 {
		return
	}
	total := c.unbilled[s.user]
	total.up += up
	total.down += down
	c.unbilled[s.user] = total
}

// setUsers replaces the account table and cuts the sessions of accounts it no longer holds.
func (c *control) setUsers(users []User) {
	c.mu.Lock()
	next := accountTable(users)
	var limited []User
	for key, u := range next {
		if old, had := c.users[key]; !had || u.MaxSessions != old.MaxSessions {
			limited = append(limited, u)
		}
	}
	c.users = next
	for pid, s := range c.sessions {
		if _, served := c.users[s.user]; !served {
			logger.Infof("l2tp: cutting the session of %s on %s", s.user, s.ifname)
			c.kill(pid)
			c.seats.Release(c.sessionSeat(pid).ID)
		}
	}
	c.mu.Unlock()
	// A changed cap is the ledger's to apply: under a lower one the account's newest seats go, on any protocol.
	for _, u := range limited {
		c.seats.Limit(u.Name, u.MaxSessions)
	}
}

// drain returns each account's usage since the previous call, under the name
// the panel knows it by, and the accounts connected right now.
func (c *control) drain() (map[string]usage, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	connected := map[string]bool{}
	for pid, s := range c.sessions {
		// Without this an interface name reused by a later session would be billed to this one.
		if !c.alive(pid) {
			delete(c.sessions, pid)
			c.seats.Release(c.sessionSeat(pid).ID)
			continue
		}
		if rx, tx, ok := c.counters(s.ifname); ok {
			c.chargeLocked(s, rx, tx)
		}
		connected[s.user] = true
	}
	used := make(map[string]usage, len(c.unbilled))
	for name, total := range c.unbilled {
		used[c.displayNameLocked(name)] = total
	}
	c.unbilled = map[string]usage{}
	online := make([]string, 0, len(connected))
	for name := range connected {
		online = append(online, c.displayNameLocked(name))
	}
	return used, online
}

func (c *control) displayNameLocked(name string) string {
	if user, ok := c.users[name]; ok {
		return user.Name
	}
	return name
}

// interfaceCounters reads what the peer sent (rx) and was sent (tx) on a ppp interface.
func interfaceCounters(ifname string) (rx, tx int64, ok bool) {
	read := func(counter string) (int64, bool) {
		raw, err := os.ReadFile("/sys/class/net/" + ifname + "/statistics/" + counter)
		if err != nil {
			return 0, false
		}
		n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		return n, err == nil
	}
	rx, okRx := read("rx_bytes")
	tx, okTx := read("tx_bytes")
	return rx, tx, okRx && okTx
}

// bytesReadBy is how much a process has read in its life.
func bytesReadBy(pid int) (int64, bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/io")
	if err != nil {
		return 0, false
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if value, found := strings.CutPrefix(line, "rchar:"); found {
			n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

func isPppd(pid int) bool {
	comm, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	return err == nil && strings.TrimSpace(string(comm)) == "pppd"
}

// terminatePppd ends a session; a pid that no longer names a pppd is left alone.
func terminatePppd(pid int) {
	if isPppd(pid) {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
}
