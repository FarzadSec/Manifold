package browserproxy

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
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
	// leftFor outlasts what a browser remembers of an account's own login by itself: until it is taken
	// up again, one that signed off is asked for.
	leftFor = 24 * time.Hour
	// A connection that has not signed in by then is no browser of ours.
	strangerFor = 30 * time.Second
)

// Why a login is refused, beside the ledger's own reasons. The last two are for this package alone:
// a login of no account here, and an account with too much open.
const (
	reasonEnded    = "ended"
	reasonReplaced = "replaced"
	reasonStranger = "stranger"
	reasonBusy     = "busy"
)

// limits are an account's on this inbound, shared by all its connections.
type limits struct {
	*speed
	// carried are the tunnels and requests open; conns, the connections, are guarded by the server's lock.
	carried atomic.Int64
	conns   int
}

// speed is an account's speed limit on this server: one budget for its browsers on every inbound.
type speed struct {
	up, down atomic.Pointer[rate.Limiter]
}

func (sp *speed) set(mbps int) {
	if mbps <= 0 {
		sp.up.Store(nil)
		sp.down.Store(nil)
		return
	}
	perSecond := rate.Limit(mbps * 125_000)
	// A tenth of a second's worth keeps the flow even, and never less than one read.
	burst := max(mbps*12_500, copyBuffer)
	for _, dir := range []*atomic.Pointer[rate.Limiter]{&sp.up, &sp.down} {
		if cur := dir.Load(); cur == nil || cur.Limit() != perSecond {
			dir.Store(rate.NewLimiter(perSecond, burst))
		}
	}
}

// speeds are the accounts' budgets, by name in lower case.
type speeds struct {
	mu sync.Mutex
	by map[string]*speed
}

func (b *speeds) of(name string) *speed {
	b.mu.Lock()
	defer b.mu.Unlock()
	sp := b.by[name]
	if sp == nil {
		sp = &speed{}
		b.by[name] = sp
	}
	return sp
}

// keep forgets the budgets of the accounts no proxy serves any more.
func (b *speeds) keep(served map[string]bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for name := range b.by {
		if !served[name] {
			delete(b.by, name)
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
	// place is the network the browser passes traffic from, one of each family as a dual-stack one has.
	place [2]netip.Addr
	// takenFrom is where the seat was taken, which is all there is to tell of a relay's or tunnel's address.
	takenFrom netip.Addr
}

func family(addr netip.Addr) int {
	if addr.Is4() {
		return 0
	}
	return 1
}

// isAt reports whether from is where the session's browser is; with nothing known yet of that
// family, settle says to take it as such.
func (sess *session) isAt(from netip.Addr, settle bool) bool {
	if sharedByMany(from) {
		return true
	}
	at := &sess.place[family(from)]
	if !at.IsValid() {
		if settle {
			*at = from
		}
		return settle
	}
	if elsewhere(*at, from) {
		return false
	}
	*at = from
	return true
}

// rawConn is a browser's connection under its encryption; it remembers when something last came.
type rawConn struct {
	net.Conn
	server   *server
	from     netip.Addr
	lastRead atomic.Int64
	// multiplexed connections are pinged, so silence on them means the browser is gone.
	multiplexed atomic.Bool
	// shown: the proxy admitted to being one here, by asking for a login or carrying traffic.
	shown    atomic.Bool
	stranger *time.Timer
	// leave takes it out of the count of strangers, once.
	leave func()
	// Guarded by the server's lock.
	session *session
}

func (c *rawConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.lastRead.Store(time.Now().UnixNano())
	}
	return n, err
}

// Close lets the connection's session go of it, also where the standard library handed it over and
// no longer tells.
func (c *rawConn) Close() error {
	err := c.Conn.Close()
	c.server.gone(c)
	return err
}

type listener struct {
	net.Listener
	server *server
}

// remoteAddress is where a connection comes from; tests have one machine and need several.
var remoteAddress = func(conn net.Conn) netip.Addr {
	at, _ := netip.ParseAddrPort(conn.RemoteAddr().String())
	return at.Addr().Unmap()
}

func (l listener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		from := remoteAddress(conn)
		place, ok := l.server.strangers.admit(from)
		if !ok {
			_ = conn.Close()
			continue
		}
		raw := &rawConn{Conn: conn, server: l.server, from: from, leave: sync.OnceFunc(func() { l.server.strangers.leave(place) })}
		raw.lastRead.Store(time.Now().UnixNano())
		raw.stranger = time.AfterFunc(strangerFor, func() { _ = conn.Close() })
		return raw, nil
	}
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

// entry is how a login fares: the session it has, if any, or why it is refused.
type entry struct {
	key    sessionKey
	sess   *session
	reason string
	// next is the secret to go on with, for a browser that took its seat or whose secret is old.
	next *secret
}

func refused(reason string) entry { return entry{reason: reason} }

// enter lets a login in and returns its session, or why not.
func (s *server) enter(name, given, remote string, conn *rawConn, why purpose) entry {
	l, tagged := parseLogin(name, given)
	s.mu.Lock()
	user, ok := s.userLocked(l.account)
	if !ok && tagged {
		if plain, found := s.userLocked(name); found {
			user, ok, l = plain, true, login{account: name, secret: given}
		}
	}
	if !ok {
		s.mu.Unlock()
		return refused(s.unservedReason(l, remote))
	}
	key := sessionKey{strings.ToLower(user.Name), l.device}
	if l.device == "" {
		key.device = "@" + remote
	}
	from := addressOf(conn, remote)
	worth := s.standingLocked(key, l, user.Password, from)
	if why != toAsk && (worth == deviceLogin || worth == seatSecret) {
		s.touchLocked(key, user)
	}
	if d := s.deviceLocked(key); d != nil && worth == seatSecret {
		d.usedSecret = true
	}
	old := worth == deviceLogin && s.oldExtensionLocked(key)
	switch {
	case worth == replacedLogin && why != toPass:
		s.mu.Unlock()
		return refused(reasonReplaced)
	case worth == spentLogin || worth == replacedLogin || worth == noLogin && l.device != "":
		// A browser gives what it remembers until it is asked for another, also after a restart of
		// the panel, which knows no secret any more: nobody mistyped a password.
		s.mu.Unlock()
		return refused(seats.ReasonLogin)
	case worth == noLogin || worth == deviceLogin && why == toPass && !old || s.signedOut[key]:
		s.mu.Unlock()
		s.refuse(user.Name, remote, seats.ReasonLogin)
		return refused(seats.ReasonLogin)
	}
	anew := worth == deviceLogin && why == toTake
	sess := s.sessions[key]
	var next *secret
	switch {
	case old && why == toPass && sess == nil:
		// Its device login takes no seat: the extension takes it, and asks again twice a minute.
		s.mu.Unlock()
		return refused(seats.ReasonLogin)
	case old && anew && sess != nil && sess.isAt(from, true):
		anew = false
		given := s.issueLocked(key, user)
		next = &given
	}
	if sess != nil && (worth != deviceLogin || old && why != toAsk && !anew) {
		s.attachLocked(conn, sess)
	}
	now := time.Now()
	ended := now.Before(s.ended[key])
	if why == toTake {
		delete(s.left, key)
	}
	hasLeft := now.Before(s.left[key])
	s.mu.Unlock()
	in := entry{key: key, sess: sess, next: next}
	switch {
	case sess != nil && !anew:
	case ended:
		return refused(reasonEnded)
	case why == toAsk:
		return in
	case hasLeft:
		return refused(seats.ReasonLogin)
	case anew && s.isSignedOut(user.Name, l.device):
		s.refuse(user.Name, remote, seats.ReasonLogin)
		return refused(seats.ReasonLogin)
	default:
		if in = s.begin(key, user, l, worth, remote, conn); in.reason != "" {
			return in
		}
	}
	switch {
	case why == toPass:
		if reason := s.pass(in.sess, conn); reason != "" {
			return refused(reason)
		}
	case why == toTake && worth == seatSecret:
		return s.keep(in, l, user, conn, remote)
	}
	return in
}

// keep answers a browser that asks with its secret: from where its seat is, a secret that is old is
// renewed; from another network the seat moves there with a new one, and the browser left is replaced.
func (s *server) keep(in entry, l login, user User, conn *rawConn, remote string) entry {
	from := addressOf(conn, remote)
	crowded := s.crowded(user, in.sess.seat, l.device, remote, false)
	s.mu.Lock()
	if s.standingLocked(in.key, l, user.Password, from) != seatSecret {
		s.mu.Unlock()
		return refused(reasonReplaced)
	}
	d := s.deviceLocked(in.key)
	if in.sess.isAt(from, true) || d == nil || !d.current.is(l.secret) {
		if next, due := s.renewLocked(in.key, l.secret, from); due {
			in.next = &next
		}
		s.mu.Unlock()
		return in
	}
	if crowded {
		s.mu.Unlock()
		return s.refuseAddress(user, remote)
	}
	in.sess.place, in.sess.takenFrom = [2]netip.Addr{}, from
	in.sess.isAt(from, true)
	var left []*rawConn
	for other := range in.sess.conns {
		if other != conn && !in.sess.isAt(other.from, false) {
			s.detachLocked(other)
			left = append(left, other)
		}
	}
	s.replaceCurrentLocked(in.key, d, from, true)
	next := d.current
	in.next = &next
	s.mu.Unlock()
	s.seats.Rehome(in.sess.seat, remote)
	hangUp(left)
	return in
}

// begin takes a seat for a browser that has none, or with a device login the seat of the one that has
// it. One at a time: its first requests come together, and two seats for one device would cut each other.
func (s *server) begin(key sessionKey, user User, l login, worth standing, remote string, conn *rawConn) entry {
	s.door.Lock()
	defer s.door.Unlock()
	anew := worth == deviceLogin
	from := addressOf(conn, remote)
	s.mu.Lock()
	if now := s.standingLocked(key, l, user.Password, from); now != worth {
		s.mu.Unlock()
		if now == replacedLogin {
			return refused(reasonReplaced)
		}
		return refused(seats.ReasonLogin)
	}
	if sess := s.sessions[key]; sess != nil && !anew {
		s.attachLocked(conn, sess)
		s.mu.Unlock()
		return entry{key: key, sess: sess}
	}
	// The connection that asks goes on; the others end with the session they belong to.
	s.detachLocked(conn)
	s.count++
	sess := &session{key: key, user: user.Name, seat: s.owner + strconv.Itoa(s.count), limits: s.limitsLocked(user), conns: map[*rawConn]struct{}{}, takenFrom: from}
	sess.isAt(from, true)
	sess.ctx, sess.end = context.WithCancel(context.Background())
	s.mu.Unlock()

	hold := seats.Hold{
		ID: sess.seat, Account: user.Name, Protocol: Protocol, Inbound: s.id, Device: l.device, Remote: remote, Speaks: true,
		Look:  func() { s.hear(sess) },
		Kick:  func() { s.cut(sess, false) },
		End:   func() { s.cut(sess, true) },
		Moved: func() { s.cut(sess, false) },
	}
	if !s.seats.Take(hold, user.MaxSessions, 0) {
		s.seats.Claim(hold, user.MaxSessions)
		sess.end()
		return refused(seats.ReasonUserLimit)
	}
	if s.crowded(user, sess.seat, l.device, remote, true) {
		sess.end()
		s.seats.Release(sess.seat)
		return s.refuseAddress(user, remote)
	}
	s.mu.Lock()
	if now, ok := s.userLocked(user.Name); s.closed || !ok || now.Password != user.Password {
		s.mu.Unlock()
		sess.end()
		s.seats.Release(sess.seat)
		return refused(seats.ReasonDisabled)
	}
	in := entry{key: key, sess: sess}
	old := s.sessions[key]
	var hers []*rawConn
	if old != nil {
		hers = s.forgetLocked(old)
	}
	if anew {
		next := s.issueLocked(key, user)
		in.next = &next
	}
	s.sessions[key] = sess
	s.attachLocked(conn, sess)
	s.mu.Unlock()
	if old != nil {
		hangUp(hers)
		s.seats.Release(old.seat)
	}
	return in
}

// attachLocked counts a connection to a session, unless the account or the browser has too many: it
// then stays a stranger's, which passes nothing and is closed before long.
func (s *server) attachLocked(conn *rawConn, sess *session) {
	if conn == nil || conn.session == sess {
		return
	}
	multiplexed := 0
	for other := range sess.conns {
		if other.multiplexed.Load() {
			multiplexed++
		}
	}
	if sess.limits.conns >= connsPerAccount || conn.multiplexed.Load() && multiplexed >= multiplexedPerBrowser {
		return
	}
	s.detachLocked(conn)
	conn.stranger.Stop()
	conn.leave()
	conn.session = sess
	sess.conns[conn] = struct{}{}
	sess.limits.conns++
	sess.quietSince = time.Time{}
}

// detachLocked takes a connection from its session. Unless another takes it on, it is a stranger's.
func (s *server) detachLocked(conn *rawConn) {
	if conn == nil || conn.session == nil {
		return
	}
	delete(conn.session.conns, conn)
	conn.session.limits.conns--
	conn.session = nil
	conn.stranger.Reset(strangerFor)
}

// pass lets a connection carry its session's traffic where the browser is. From another network a
// browser takes its seat there first, so its secret, copied, passes nothing: the login is asked for.
func (s *server) pass(sess *session, conn *rawConn) string {
	if conn == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if conn.session != sess {
		return reasonBusy
	}
	if !sess.isAt(conn.from, true) {
		s.detachLocked(conn)
		return seats.ReasonLogin
	}
	return ""
}

// addressOf is where a login comes from: the connection's own address, or the one the request names.
func addressOf(conn *rawConn, remote string) netip.Addr {
	if conn != nil {
		return conn.from
	}
	addr, _ := netip.ParseAddr(remote)
	return addr.Unmap()
}

func (s *server) gone(conn *rawConn) {
	s.mu.Lock()
	s.detachLocked(conn)
	conn.stranger.Stop()
	s.mu.Unlock()
	conn.leave()
}

func hangUp(conns []*rawConn) {
	for _, conn := range conns {
		_ = conn.Close()
	}
}

// cut ends a session and closes what it has open. With for good, as when an admin disconnects it,
// its browser is kept out for a while: it would be back with its next request otherwise.
func (s *server) cut(sess *session, forGood bool) { s.finish(sess, forGood, false) }

// finish is cut, which with leaving is at the browser's own word.
func (s *server) finish(sess *session, forGood, leaving bool) {
	s.mu.Lock()
	conns := s.forgetLocked(sess)
	if forGood {
		s.ended[sess.key] = time.Now().Add(endedFor)
	}
	s.mu.Unlock()
	if leaving {
		// The answer goes out before its connection is closed with the others.
		time.AfterFunc(200*time.Millisecond, func() { hangUp(conns) })
	} else {
		hangUp(conns)
	}
	s.seats.Release(sess.seat)
}

// signOff ends a browser's session at its own word, and the login it went on with.
func (s *server) signOff(in entry) {
	s.mu.Lock()
	if d := s.deviceLocked(in.key); d != nil {
		s.voidLocked(d, false)
	} else {
		s.left[in.key] = time.Now().Add(leftFor)
	}
	s.mu.Unlock()
	if in.sess != nil {
		s.finish(in.sess, false, true)
	}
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
		s.detachLocked(conn)
		conns = append(conns, conn)
	}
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
	s.ageDevicesLocked(now)
	held := map[string]User{}
	for _, sess := range live {
		if user, ok := s.userLocked(sess.user); ok && user.MaxAddresses > 0 {
			held[user.Name] = user
		}
	}
	s.mu.Unlock()
	for _, sess := range live {
		s.hear(sess)
	}
	for _, sess := range left {
		s.seats.Release(sess.seat)
	}
	// A lower IP limit, and two browsers that moved at once to an address each, are held to here.
	for _, user := range held {
		s.holdToAddresses(user)
	}
}

func (s *server) limitsLocked(user User) *limits {
	name := strings.ToLower(user.Name)
	if s.limits[name] == nil {
		s.limits[name] = &limits{speed: s.speeds.of(name)}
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
		return reasonStranger
	}
	password, reason := (*lookup)(l.account)
	if reason == "" {
		return reasonStranger
	}
	s.mu.Lock()
	worth := s.standingLocked(sessionKey{strings.ToLower(l.account), l.device}, l, password, addressOf(nil, remote))
	s.mu.Unlock()
	if worth == noLogin {
		return reasonStranger
	}
	s.refuse(l.account, remote, reason)
	return reason
}

var unserved atomic.Pointer[func(name string) (password, reason string)]

// SetUnserved names the lookup that says why an account is not served, and its password.
func SetUnserved(f func(name string) (password, reason string)) { unserved.Store(&f) }

var signedOutLookup atomic.Pointer[func(Browsers) Browsers]

// SetSignedOutLookup names the lookup that says which of some browsers signed in at this panel no
// longer are, for one that comes to take its seat; Manager.SetSignedOut is for those that have one.
func SetSignedOutLookup(f func(Browsers) Browsers) { signedOutLookup.Store(&f) }

func (s *server) isSignedOut(account, tag string) bool {
	lookup := signedOutLookup.Load()
	return lookup != nil && len((*lookup)(Browsers{account: {tag}})) > 0
}

// setSignedOut ends the logins and sessions of the browsers named, and lets in those no longer named.
func (s *server) setSignedOut(by map[Judge]Browsers) {
	next := map[sessionKey]bool{}
	for _, browsers := range by {
		for account, tags := range browsers {
			for _, tag := range tags {
				next[sessionKey{strings.ToLower(account), tag}] = true
			}
		}
	}
	var cut []*session
	s.mu.Lock()
	s.signedOut = next
	for key := range next {
		if d := s.deviceLocked(key); d != nil {
			s.voidLocked(d, false)
		}
		if sess := s.sessions[key]; sess != nil {
			cut = append(cut, sess)
		}
	}
	s.mu.Unlock()
	for _, sess := range cut {
		s.cut(sess, false)
	}
}
