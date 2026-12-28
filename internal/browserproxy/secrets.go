package browserproxy

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"net/netip"
	"slices"
	"strings"
	"time"
)

const (
	// renewAfter is the age at which a browser is given its next secret; the old one passes for
	// lingerFor more, for the requests on their way with it.
	renewAfter, lingerFor = 10 * time.Minute, time.Minute
	// What is known of a browser unheard for this long is forgotten: it takes its seat anew.
	browserKept = 24 * time.Hour
	// browsersPerAccount and spentKept bound that memory; the least lately used goes first.
	browsersPerAccount, spentKept = 200, 16
)

// secret passes traffic for one browser. Asked for its knock address without a login the proxy
// admits to being one, which a browser needs once before it offers the login by itself.
type secret struct {
	value, knock string
	issued       time.Time
}

func newSecret(now time.Time) secret {
	value, knock := make([]byte, 32), make([]byte, 15)
	_, _ = rand.Read(value)
	_, _ = rand.Read(knock)
	label := strings.ToLower(base32.StdEncoding.EncodeToString(knock))
	return secret{value: base64.RawURLEncoding.EncodeToString(value), knock: label + ".invalid", issued: now}
}

func (s secret) is(value string) bool {
	return s.value != "" && subtle.ConstantTimeCompare([]byte(s.value), []byte(value)) == 1
}

// spentSecret was good once; replaced tells that another browser took the seat since.
type spentSecret struct {
	hash     [sha256.Size]byte
	replaced bool
}

// device is what the proxy knows of one signed-in browser between its connections.
type device struct {
	user string
	// password is the account's when the secrets were given out: they end with it.
	password    string
	current     secret
	former      secret
	formerUntil time.Time
	// formerAt is the network the former secret is still good from; moved says the seat left another for it.
	formerAt    netip.Addr
	formerMoved bool
	spent       []spentSecret
	usedAt      time.Time
	// usedSecret tells extension 2.3 and later from an older one, which passes with the device login.
	usedSecret bool
}

// standing is what a login is worth.
type standing int

const (
	noLogin      standing = iota
	accountLogin          // the account's own name and password, as other proxy programs give them
	deviceLogin           // the profile's: it takes a seat and passes no traffic
	seatSecret            // given out with the seat, and in force
	spentLogin            // a secret that was in force
	replacedLogin
)

func (s *server) deviceLocked(key sessionKey) *device { return s.devices[key.account][key.device] }

// standingLocked judges a login of an account that has this password, given from a browser at from.
func (s *server) standingLocked(key sessionKey, l login, password string, from netip.Addr) standing {
	d := s.deviceLocked(key)
	switch {
	case password == "":
		return noLogin
	case l.device == "":
		if l.opens(password) {
			return accountLogin
		}
		return noLogin
	case d != nil && d.password == password:
		if d.current.is(l.secret) {
			return seatSecret
		}
		hash := sha256.Sum256([]byte(l.secret))
		if d.former.is(l.secret) {
			switch {
			case d.formerAt.IsValid() && !near(d.formerAt, from):
				return replacedLogin
			case time.Now().Before(d.formerUntil):
				return seatSecret
			case d.formerMoved:
				return replacedLogin
			}
			return spentLogin
		}
		if at := slices.IndexFunc(d.spent, func(old spentSecret) bool { return old.hash == hash }); at >= 0 {
			if d.spent[at].replaced {
				return replacedLogin
			}
			return spentLogin
		}
	}
	if l.opens(password) {
		return deviceLogin
	}
	return noLogin
}

// touchLocked notes that a browser was here, and makes room for a new one.
func (s *server) touchLocked(key sessionKey, user User) *device {
	d := s.deviceLocked(key)
	if d == nil {
		of := s.devices[key.account]
		if of == nil {
			of = map[string]*device{}
			s.devices[key.account] = of
		}
		if len(of) >= browsersPerAccount {
			oldest := ""
			for tag, other := range of {
				if oldest == "" || other.usedAt.Before(of[oldest].usedAt) {
					oldest = tag
				}
			}
			s.forgetDeviceLocked(sessionKey{key.account, oldest})
		}
		d = &device{user: user.Name}
		of[key.device] = d
	}
	d.usedAt = time.Now()
	return d
}

func (s *server) forgetDeviceLocked(key sessionKey) {
	if d := s.deviceLocked(key); d != nil {
		s.voidLocked(d, false)
		delete(s.devices[key.account], key.device)
		if len(s.devices[key.account]) == 0 {
			delete(s.devices, key.account)
		}
	}
}

// issueLocked gives a browser that took its seat a secret; those before it are another browser's.
func (s *server) issueLocked(key sessionKey, user User) secret {
	d := s.touchLocked(key, user)
	s.voidLocked(d, true)
	d.password = user.Password
	d.current = newSecret(time.Now())
	s.knocks[d.current.knock] = key
	return d.current
}

// renewLocked returns the secret a browser at from goes on with when the one it gave is old, or none.
// One whose last answer was lost comes with its former secret and is told the current one again.
func (s *server) renewLocked(key sessionKey, given string, from netip.Addr) (next secret, due bool) {
	d, now := s.deviceLocked(key), time.Now()
	if d == nil {
		return secret{}, false
	}
	if d.current.is(given) {
		if now.Sub(d.current.issued) < renewAfter {
			return secret{}, false
		}
		s.replaceCurrentLocked(key, d, from, false)
	}
	return d.current, true
}

// replaceCurrentLocked gives the browser a new secret; the one it had passes for lingerFor more, only
// from where it is now. Where it moved from, the old one reads as another browser's.
func (s *server) replaceCurrentLocked(key sessionKey, d *device, from netip.Addr, moved bool) {
	now := time.Now()
	s.spendLocked(d, d.former, d.formerMoved)
	d.former, d.formerUntil, d.formerMoved = d.current, now.Add(lingerFor), moved
	d.formerAt = netip.Addr{}
	if !sharedByMany(from) {
		d.formerAt = from
	}
	d.current = newSecret(now)
	s.knocks[d.current.knock] = key
}

// voidLocked ends a browser's secrets at once, those of the past for the same reason.
func (s *server) voidLocked(d *device, replaced bool) {
	s.spendLocked(d, d.former, replaced || d.formerMoved)
	s.spendLocked(d, d.current, replaced)
	d.former, d.current, d.formerMoved = secret{}, secret{}, false
	for i := range d.spent {
		d.spent[i].replaced = d.spent[i].replaced || replaced
	}
}

func (s *server) spendLocked(d *device, old secret, replaced bool) {
	if old.value == "" {
		return
	}
	delete(s.knocks, old.knock)
	d.spent = append(d.spent, spentSecret{sha256.Sum256([]byte(old.value)), replaced})
	if extra := len(d.spent) - spentKept; extra > 0 {
		d.spent = slices.Delete(d.spent, 0, extra)
	}
}

// ageDevicesLocked ends the secrets that lingered long enough and forgets the browsers long gone.
func (s *server) ageDevicesLocked(now time.Time) {
	for account, of := range s.devices {
		for tag, d := range of {
			if d.former.value != "" && !now.Before(d.formerUntil) {
				s.spendLocked(d, d.former, d.formerMoved)
				d.former, d.formerMoved = secret{}, false
			}
			if key := (sessionKey{account, tag}); s.sessions[key] == nil && now.Sub(d.usedAt) >= browserKept {
				s.forgetDeviceLocked(key)
			}
		}
	}
}
