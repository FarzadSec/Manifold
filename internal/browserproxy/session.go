package browserproxy

import (
	"context"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"

	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

const (
	// pingAfter and pingPatience find a browser gone: a living one answers a ping within them, so its
	// seat is heard as often as the ledger expects of a device that speaks unasked.
	pingAfter, pingPatience = 8 * time.Second, 10 * time.Second
	sweepEvery              = 2 * time.Second
	// A living browser keeps a connection open, which the pings hold up. Without one its seat waits this
	// long for the next: through a change of networks, but not for a browser that was closed.
	quietFor = 10 * time.Second
	// endedFor keeps a device an admin disconnected from coming back with its very next request.
	endedFor = time.Minute
	// leftFor outlasts what a browser remembers of a login by itself: until it is taken up again, one
	// that signed off is asked for, so that a browser given another account does not go on with it.
	leftFor = 24 * time.Hour
	// A connection that has not signed in by then is no browser of ours.
	strangerFor = 30 * time.Second
)

// Why a login is refused, beside the ledger's own reasons.
const reasonEnded = "ended"

// limits are an account's speed limits, shared by all its connections on this inbound.
type limits struct {
	up, down atomic.Pointer[rate.Limiter]
}

func (l *limits) set(mbps int) {
	if mbps <= 0 {
		l.up.Store(nil)
		l.down.Store(nil)
		return
	}
	perSecond := rate.Limit(mbps * 125_000)
	// A tenth of a second's worth keeps the flow even, and never less than one read.
	burst := max(mbps*12_500, copyBuffer)
	for _, dir := range []*atomic.Pointer[rate.Limiter]{&l.up, &l.down} {
		if cur := dir.Load(); cur == nil || cur.Limit() != perSecond {
			dir.Store(rate.NewLimiter(perSecond, burst))
		}
	}
}

type sessionKey struct{ account, device string }

// session is one browser of one account: every connection and tunnel it has open, on one seat.
type session struct {
	key    sessionKey
	user   string
	seat   string
	limits *limits
	ctx    context.Context
	end    context.CancelFunc

	up, down atomic.Int64
	tunnels  atomic.Int64
	// Guarded by the server's lock.
	billedUp, billedDown int64
	conns                map[*rawConn]struct{}
	heardAt              int64
	quietSince           time.Time
}

// rawConn is a browser's connection under its encryption; it remembers when something last came.
type rawConn struct {
	net.Conn
	lastRead atomic.Int64
	// multiplexed connections are pinged, so silence on them means the browser is gone.
	multiplexed atomic.Bool
	stranger    *time.Timer
	// session is guarded by the server's lock.
	session *session
}

func (c *rawConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.lastRead.Store(time.Now().UnixNano())
	}
	return n, err
}

type listener struct{ net.Listener }

func (l listener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	raw := &rawConn{Conn: conn}
	raw.lastRead.Store(time.Now().UnixNano())
	raw.stranger = time.AfterFunc(strangerFor, func() { _ = conn.Close() })
	return raw, nil
}

func (s *server) userLocked(account string) (User, bool) {
	user, ok := s.users[strings.ToLower(account)]
	return user, ok
}

// purpose is what a login is given for.
type purpose int

const (
	toAsk  purpose = iota // whether the account is served; a login without a session gets none
	toPass                // a request of the browser's
	toTake                // its extension taking the seat, which also takes a login up again
)

// enter lets a login in and returns its session, or why not.
func (s *server) enter(name, secret, remote string, conn *rawConn, why purpose) (*session, string) {
	l, tagged := parseLogin(name, secret)
	s.mu.Lock()
	user, ok := s.userLocked(l.account)
	if !ok && tagged {
		if plain, found := s.userLocked(name); found {
			user, ok, l = plain, true, login{account: name, secret: secret}
		}
	}
	if !ok {
		s.mu.Unlock()
		return nil, s.unservedReason(l, remote)
	}
	if !l.opens(user.Password) {
		s.mu.Unlock()
		s.refuse(user.Name, remote, seats.ReasonLogin)
		return nil, seats.ReasonLogin
	}
	key := sessionKey{strings.ToLower(user.Name), l.device}
	if l.device == "" {
		key.device = "@" + remote
	}
	sess := s.sessions[key]
	if sess != nil {
		s.attachLocked(conn, sess)
	}
	now := time.Now()
	ended := now.Before(s.ended[key])
	if why == toTake {
		delete(s.left, key)
	}
	left := now.Before(s.left[key])
	s.mu.Unlock()
	switch {
	case sess != nil:
		return sess, ""
	case ended:
		return nil, reasonEnded
	case why == toAsk:
		return nil, ""
	case left:
		return nil, seats.ReasonLogin
	}
	return s.begin(key, user, l.device, remote, conn)
}

// begin takes a seat for a browser that has none. One at a time: its first requests come together,
// and two seats for one device would cut each other.
func (s *server) begin(key sessionKey, user User, device, remote string, conn *rawConn) (*session, string) {
	s.door.Lock()
	defer s.door.Unlock()
	s.mu.Lock()
	if sess := s.sessions[key]; sess != nil {
		s.attachLocked(conn, sess)
		s.mu.Unlock()
		return sess, ""
	}
	s.count++
	sess := &session{key: key, user: user.Name, seat: s.owner + strconv.Itoa(s.count), limits: s.limitsLocked(user), conns: map[*rawConn]struct{}{}}
	sess.ctx, sess.end = context.WithCancel(context.Background())
	s.mu.Unlock()

	hold := seats.Hold{
		ID: sess.seat, Account: user.Name, Protocol: Protocol, Inbound: s.id, Device: device, Remote: remote, Speaks: true,
		Look:  func() { s.hear(sess) },
		Kick:  func() { s.cut(sess, false) },
		End:   func() { s.cut(sess, true) },
		Moved: func() { s.cut(sess, false) },
	}
	if !s.seats.Take(hold, user.MaxSessions, 0) {
		s.seats.Claim(hold, user.MaxSessions)
		sess.end()
		return nil, seats.ReasonUserLimit
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if now, ok := s.userLocked(user.Name); s.closed || !ok || now.Password != user.Password {
		sess.end()
		s.seats.Release(sess.seat)
		return nil, seats.ReasonDisabled
	}
	s.sessions[key] = sess
	s.attachLocked(conn, sess)
	return sess, ""
}

func (s *server) attachLocked(conn *rawConn, sess *session) {
	if conn == nil || conn.session == sess {
		return
	}
	if conn.session != nil {
		delete(conn.session.conns, conn)
	}
	conn.stranger.Stop()
	conn.session = sess
	sess.conns[conn] = struct{}{}
	sess.quietSince = time.Time{}
}

func (s *server) gone(conn *rawConn) {
	conn.stranger.Stop()
	s.mu.Lock()
	defer s.mu.Unlock()
	if conn.session != nil {
		delete(conn.session.conns, conn)
		conn.session = nil
	}
}

// cut ends a session and closes what it has open. With for good, as when an admin disconnects it,
// its browser is kept out for a while: it would be back with its next request otherwise.
func (s *server) cut(sess *session, forGood bool) { s.finish(sess, forGood, false) }

// finish is cut, which with leaving is at the browser's own word.
func (s *server) finish(sess *session, forGood, leaving bool) {
	s.mu.Lock()
	conns := s.forgetLocked(sess)
	if leaving {
		s.left[sess.key] = time.Now().Add(leftFor)
	}
	if forGood {
		s.ended[sess.key] = time.Now().Add(endedFor)
	}
	s.mu.Unlock()
	hangUp := func() {
		for _, conn := range conns {
			_ = conn.Close()
		}
	}
	if leaving {
		// The answer goes out before its connection is closed with the others.
		time.AfterFunc(200*time.Millisecond, hangUp)
	} else {
		hangUp()
	}
	s.seats.Release(sess.seat)
}

// forgetLocked takes a session out, keeping what it still owes, and returns its connections to close.
func (s *server) forgetLocked(sess *session) []*rawConn {
	if s.sessions[sess.key] != sess {
		return nil
	}
	delete(s.sessions, sess.key)
	sess.end()
	s.departed = append(s.departed, sess)
	conns := make([]*rawConn, 0, len(sess.conns))
	for conn := range sess.conns {
		conn.session = nil
		conns = append(conns, conn)
	}
	clear(sess.conns)
	return conns
}

// hear tells the ledger when the session's browser was last heard, if it was since the last time.
func (s *server) hear(sess *session) {
	s.mu.Lock()
	last := int64(0)
	for conn := range sess.conns {
		if conn.multiplexed.Load() {
			last = max(last, conn.lastRead.Load())
		} else {
			last = time.Now().UnixNano()
		}
	}
	news := last > sess.heardAt
	sess.heardAt = max(last, sess.heardAt)
	s.mu.Unlock()
	if news {
		s.seats.Heard(sess.seat, time.Unix(0, last))
	}
}

// sweep reports the browsers heard and lets go of those that have been away for a while.
func (s *server) sweep(now time.Time) {
	s.mu.Lock()
	var live, left []*session
	for _, sess := range s.sessions {
		switch {
		case len(sess.conns) > 0 || sess.tunnels.Load() > 0:
			sess.quietSince = time.Time{}
			live = append(live, sess)
		case sess.quietSince.IsZero():
			sess.quietSince = now
		case now.Sub(sess.quietSince) >= quietFor:
			s.forgetLocked(sess)
			left = append(left, sess)
		}
	}
	for _, marks := range []map[sessionKey]time.Time{s.ended, s.left} {
		for key, until := range marks {
			if now.After(until) {
				delete(marks, key)
			}
		}
	}
	s.mu.Unlock()
	for _, sess := range live {
		s.hear(sess)
	}
	for _, sess := range left {
		s.seats.Release(sess.seat)
	}
}

func (s *server) limitsLocked(user User) *limits {
	name := strings.ToLower(user.Name)
	if s.limits[name] == nil {
		s.limits[name] = &limits{}
	}
	s.limits[name].set(user.Mbps)
	return s.limits[name]
}

// setUsers replaces the accounts the proxy serves; those dropped or given a new password are cut.
func (s *server) setUsers(users []User) {
	next := make(map[string]User, len(users))
	for _, u := range users {
		next[strings.ToLower(u.Name)] = u
	}
	s.mu.Lock()
	var cut []*session
	for key, sess := range s.sessions {
		if u, kept := next[key.account]; !kept || u.Password != s.users[key.account].Password {
			cut = append(cut, sess)
		}
	}
	var limited []User
	for name, u := range next {
		if old, had := s.users[name]; !had || old.MaxSessions != u.MaxSessions {
			limited = append(limited, u)
		}
	}
	for name, l := range s.limits {
		if u, kept := next[name]; kept {
			l.set(u.Mbps)
		} else {
			delete(s.limits, name)
		}
	}
	s.users = next
	s.mu.Unlock()
	for _, sess := range cut {
		s.cut(sess, false)
	}
	// A lower limit is the ledger's to apply: the account's newest seats go, on any protocol.
	for _, u := range limited {
		s.seats.Limit(u.Name, u.MaxSessions)
	}
}

// refuse logs a login turned away under the account it named.
func (s *server) refuse(account, remote, reason string) {
	s.seats.Refuse(seats.Refusal{Account: account, Protocol: Protocol, Inbound: s.id, Remote: remote, Reason: reason})
}

// unservedReason tells the owner of a switched-off account why it is, and a stranger nothing.
func (s *server) unservedReason(l login, remote string) string {
	lookup := unserved.Load()
	if lookup == nil {
		return seats.ReasonLogin
	}
	password, reason := (*lookup)(l.account)
	if reason == "" || !l.opens(password) {
		return seats.ReasonLogin
	}
	s.refuse(l.account, remote, reason)
	return reason
}

var unserved atomic.Pointer[func(name string) (password, reason string)]

// SetUnserved names the lookup that says why an account is not served, and its password.
func SetUnserved(f func(name string) (password, reason string)) { unserved.Store(&f) }
