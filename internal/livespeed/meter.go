// Package livespeed turns the byte counters of every engine into one kind of speed: the bytes that
// passed, over the time in which they passed. It only reads counters; billing keeps its own.
package livespeed

import (
	"sync"
	"time"
)

// Window is how far back a speed looks: two readings of the usual two seconds, which smooths the
// bursts of a stream and still falls to zero within seconds of a stop.
const Window = 4 * time.Second

// maxReadings bounds one counter's history; a window needs only the readings inside it and one before.
const maxReadings = 6

// keepalive is the speed, in bytes per second, below which a session only holds itself open: a
// WireGuard handshake or an OpenVPN ping, which is no traffic to show.
const keepalive = 200

// Counter is one monotonic byte counter of an engine as it stood at At.
type Counter struct {
	// Key is unique for the life of the counter: a new session is a new key.
	Key string
	// Inbound is the tag it counts for, "" when the engine cannot tell the user's inbound.
	Inbound string
	// Email is the account, "" for an inbound's own total.
	Email string
	// Up and Down are the user's upload and download.
	Up, Down int64
	// At is when the engine read the counter, not when the panel asked for it.
	At time.Time
	// Every is how often the engine reads it; 0 means each time it is asked.
	Every time.Duration
}

// Speed is bytes per second from the user's point of view.
type Speed struct {
	Up   int64 `json:"up" example:"125000"`
	Down int64 `json:"down" example:"1250000"`
}

// Total is what both directions pass together, the number lists are sorted by.
func (s Speed) Total() int64 { return s.Up + s.Down }

// Add sums two speeds.
func (s Speed) Add(o Speed) Speed { return Speed{Up: s.Up + o.Up, Down: s.Down + o.Down} }

type reading struct {
	at       time.Time
	up, down int64
}

type series struct {
	inbound, email string
	every          time.Duration
	readings       []reading
}

// Meter keeps the last readings of one engine's counters.
type Meter struct {
	mu     sync.Mutex
	series map[string]*series
}

// NewMeter returns an empty meter.
func NewMeter() *Meter { return &Meter{series: map[string]*series{}} }

// Observe takes an engine's full set of counters; one that is missing has ended.
func (m *Meter) Observe(counters []Counter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := make(map[string]*series, len(counters))
	for _, c := range counters {
		s := m.series[c.Key]
		if s == nil {
			s = &series{}
		}
		s.inbound, s.email, s.every = c.Inbound, c.Email, c.Every
		s.add(reading{at: c.At, up: c.Up, down: c.Down})
		next[c.Key] = s
	}
	m.series = next
}

// patience is how long a reading stands: engines that report only on traffic say nothing of a user
// who stopped, so two missed readings mean that nothing passes.
func (s *series) patience() time.Duration { return max(Window, 2*s.every) + time.Second }

// Reset forgets every reading, for a meter nobody has looked at for a while.
func (m *Meter) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.series = map[string]*series{}
}

func (s *series) add(r reading) {
	if n := len(s.readings); n > 0 {
		last := s.readings[n-1]
		if !r.at.After(last.at) {
			return
		}
		// A counter that went back was started anew, and bytes heard of after a silence passed at a
		// time nobody knows: neither says anything about now.
		if r.up < last.up || r.down < last.down || r.at.Sub(last.at) > s.patience() {
			s.readings = s.readings[:0]
		}
	}
	s.readings = append(s.readings, r)
	if len(s.readings) > maxReadings {
		s.readings = append(s.readings[:0], s.readings[len(s.readings)-maxReadings:]...)
	}
}

// speed is the average over the window that ends at the newest reading.
func (s *series) speed(now time.Time) Speed {
	n := len(s.readings)
	if n < 2 {
		return Speed{}
	}
	last := s.readings[n-1]
	if now.Sub(last.at) > s.patience() {
		return Speed{}
	}
	first := s.readings[n-2]
	for i := n - 3; i >= 0 && last.at.Sub(s.readings[i].at) <= Window+Window/4; i-- {
		first = s.readings[i]
	}
	seconds := last.at.Sub(first.at).Seconds()
	return Speed{
		Up:   int64(float64(last.up-first.up) / seconds),
		Down: int64(float64(last.down-first.down) / seconds),
	}
}

// Speeds sums the counters by inbound and by account; one that only keeps alive is left out.
func (m *Meter) Speeds(now time.Time) (inbounds, users map[string]Speed) {
	m.mu.Lock()
	defer m.mu.Unlock()
	inbounds, users = map[string]Speed{}, map[string]Speed{}
	for _, s := range m.series {
		speed := s.speed(now)
		if speed.Total() < keepalive {
			continue
		}
		if s.inbound != "" {
			inbounds[s.inbound] = inbounds[s.inbound].Add(speed)
		}
		if s.email != "" {
			users[s.email] = users[s.email].Add(speed)
		}
	}
	return inbounds, users
}
