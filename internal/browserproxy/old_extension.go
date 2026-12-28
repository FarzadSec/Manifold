package browserproxy

import (
	"net/netip"
	"sync/atomic"
)

// oldExtensions serves extensions before 2.3 for as long as the panel's setting allows: they pass
// traffic with the device login and never read the secret the seat comes with.
var oldExtensions = func() *atomic.Bool { b := new(atomic.Bool); b.Store(true); return b }()

// AllowOldExtensions says whether extensions before 2.3 are served.
func AllowOldExtensions(allowed bool) { oldExtensions.Store(allowed) }

// oldExtensionLocked reports a device whose browser has never given back a secret it was given.
func (s *server) oldExtensionLocked(key sessionKey) bool {
	d := s.deviceLocked(key)
	return oldExtensions.Load() && (d == nil || !d.usedSecret)
}

// oldExtensionAt reports a connection from where a browser with an old extension holds its seat.
// Such a browser offers its login only when asked for it, and strangers elsewhere are not asked.
func (s *server) oldExtensionAt(conn *rawConn) bool {
	if conn == nil || !oldExtensions.Load() {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, sess := range s.sessions {
		if d := s.deviceLocked(key); d != nil && !d.usedSecret && sess.heldFrom(conn.from) {
			return true
		}
	}
	return false
}

// heldFrom reports whether from is where the session's browser is, settling nothing.
func (sess *session) heldFrom(from netip.Addr) bool {
	if sharedByMany(from) {
		return from == sess.takenFrom
	}
	at := sess.place[family(from)]
	return at.IsValid() && !elsewhere(at, from)
}
