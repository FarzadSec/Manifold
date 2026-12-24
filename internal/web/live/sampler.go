// Package live samples the speed of every user and inbound while somebody looks at it: each engine
// of this server and each node by the same definition, sent to the open pages and to the API.
package live

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/web/websocket"
)

const (
	sampleEvery = 2 * time.Second
	// firstSamples come faster, so a page shows speeds soon after it opens; OpenVPN and WireGuard
	// are read every two seconds by their engines, which readyAfter allows for.
	firstEvery = time.Second
	readyAfter = 3 * time.Second
	// keepFor is how long sampling goes on after the last question.
	keepFor     = 15 * time.Second
	readTimeout = 4 * time.Second
	// gatherFor bounds how long a tick waits; a slower engine shows in the next one.
	gatherFor = 700 * time.Millisecond
)

// source is one engine of this server.
type source struct {
	engine string
	read   func(ctx context.Context) ([]livespeed.Counter, error)
	meter  *livespeed.Meter
	busy   atomic.Bool
}

// part says which engine on which node carried a user's bytes; node 0 is this server.
type part struct {
	engine string
	node   int
}

type userSpeeds struct {
	total livespeed.Speed
	parts map[part]livespeed.Speed
}

// snapshot is one complete picture; it is never changed after it was published.
type snapshot struct {
	at        time.Time
	total     livespeed.Speed
	inbounds  map[int]livespeed.Speed
	users     map[string]userSpeeds
	directory *directory
}

// Sampler runs only while a page watches or the API was asked lately.
type Sampler struct {
	sources []*source
	nodes   *nodeSpeeds
	load    func() (*directory, error)
	hub     func() *websocket.Hub

	mu      sync.Mutex
	running bool
	until   time.Time
	ready   chan struct{}
	// rest is closed to end the run whoever watches, over once it has ended.
	rest, over chan struct{}

	latest atomic.Pointer[snapshot]
}

var (
	samplerOnce sync.Once
	sampler     *Sampler
)

// Get returns the panel's sampler.
func Get() *Sampler {
	samplerOnce.Do(func() {
		sampler = &Sampler{sources: localSources(), nodes: newNodeSpeeds(), load: loadDirectory, hub: websocket.GetHub}
	})
	return sampler
}

// Want keeps the sampler running for a while longer and starts it when it is not.
func (s *Sampler) Want() { s.want() }

// Watch starts sampling for a page and answers it at once from the newest picture, so a page that
// asks for other users does not show them as idle until the next tick.
func (s *Sampler) Watch(c *websocket.Client) {
	s.Want()
	if snap := s.latest.Load(); snap != nil {
		s.send(snap, c)
	}
}

func (s *Sampler) send(snap *snapshot, c *websocket.Client) {
	if frame := snap.frame(c.Audience(), c.Watch()); frame != nil {
		s.hub().SendTo(c, websocket.MessageTypeLive, frame)
	}
}

func (s *Sampler) want() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.until = time.Now().Add(keepFor)
	if !s.running {
		s.running = true
		s.ready, s.rest, s.over = make(chan struct{}), make(chan struct{}), make(chan struct{})
		ready, rest := s.ready, s.rest
		common.GoRecover("live-speeds", func() { s.run(ready, rest) })
	}
	return s.ready
}

// Rest ends the sampling and waits for it: what it reads, the database above all, is about to go.
// The next question starts it again.
func (s *Sampler) Rest() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	over := s.over
	select {
	case <-s.rest:
	default:
		close(s.rest)
	}
	s.mu.Unlock()
	select {
	case <-over:
	case <-time.After(gatherFor + readTimeout):
	}
}

// wait returns the newest picture, after the first readings when sampling had stopped.
func (s *Sampler) wait(ctx context.Context) *snapshot {
	select {
	case <-s.want():
	case <-ctx.Done():
	case <-time.After(readyAfter + 2*time.Second):
	}
	return s.latest.Load()
}

func (s *Sampler) run(ready, rest chan struct{}) {
	finished := false
	defer func() {
		// Only a panic gets here unfinished; without this the sampler would count as running for good.
		if !finished {
			s.finish(true)
		}
	}()
	for _, src := range s.sources {
		src.meter.Reset()
	}
	s.nodes.reset()
	started := time.Now()
	announced := false
	for {
		begun := time.Now()
		s.tick()
		if !announced && time.Since(started) >= readyAfter {
			announced = true
			close(ready)
		}
		if finished = s.finish(false); finished {
			return
		}
		every := sampleEvery
		if !announced {
			every = firstEvery
		}
		select {
		case <-time.After(max(every-time.Since(begun), every/4)):
		case <-rest:
			finished = s.finish(true)
			return
		}
	}
}

// finish ends the run when nobody looks any more; what was measured goes with it, so no later
// question is answered with a speed of the past.
func (s *Sampler) finish(now bool) bool {
	watched := !now && len(s.hub().LiveWatchers()) > 0
	s.mu.Lock()
	defer s.mu.Unlock()
	if watched {
		s.until = time.Now().Add(keepFor)
	}
	if !now && time.Now().Before(s.until) {
		return false
	}
	s.running = false
	s.latest.Store(nil)
	close(s.over)
	return true
}

func (s *Sampler) tick() {
	dir, err := s.load()
	if err != nil {
		logger.Warning("live speeds: reading inbounds and users failed:", err)
		return
	}
	s.gather(dir)
	snap := s.picture(time.Now(), dir)
	s.latest.Store(snap)
	for _, c := range s.hub().LiveWatchers() {
		s.send(snap, c)
	}
}

// gather asks every engine and node at once; one that is still busy is not asked again.
func (s *Sampler) gather(dir *directory) {
	var pending sync.WaitGroup
	for _, src := range s.sources {
		if !src.busy.CompareAndSwap(false, true) {
			continue
		}
		pending.Add(1)
		common.GoRecover("live-speeds:"+src.engine, func() {
			defer pending.Done()
			defer src.busy.Store(false)
			ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
			defer cancel()
			counters, err := src.read(ctx)
			if err != nil {
				logger.Debugf("live speeds: %s: %v", src.engine, err)
				return
			}
			src.meter.Observe(counters)
		})
	}
	s.nodes.ask(dir, &pending)
	done := make(chan struct{})
	go func() { pending.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(gatherFor):
	}
}

// picture adds up what the engines and nodes last said.
func (s *Sampler) picture(now time.Time, dir *directory) *snapshot {
	snap := &snapshot{at: now, inbounds: map[int]livespeed.Speed{}, users: map[string]userSpeeds{}, directory: dir}
	local := map[string]livespeed.Speed{}
	for _, src := range s.sources {
		inbounds, users := src.meter.Speeds(now)
		for tag, speed := range inbounds {
			// TUIC and routed MTProto pass through Xray, which counts the inbound's total under the
			// same tag; Xray is the first source, so an engine's own sum only fills a gap.
			if _, counted := local[tag]; !counted {
				local[tag] = speed
			}
		}
		for email, speed := range users {
			snap.addUser(email, part{engine: src.engine}, speed)
		}
	}
	for tag, speed := range local {
		snap.addInbound(dir.inboundOn(0, tag), speed)
	}
	s.nodes.addTo(snap, now)
	return snap
}

func (s *snapshot) addInbound(id int, speed livespeed.Speed) {
	if id == 0 {
		return
	}
	s.inbounds[id] = s.inbounds[id].Add(speed)
	s.total = s.total.Add(speed)
}

// addUser books a speed under the account's own spelling; engines and nodes may report accounts
// this panel does not have, which nobody here may see.
func (s *snapshot) addUser(email string, p part, speed livespeed.Speed) {
	account, known := s.directory.account(email)
	if !known {
		return
	}
	u := s.users[account.email]
	if u.parts == nil {
		u.parts = map[part]livespeed.Speed{}
	}
	u.total = u.total.Add(speed)
	u.parts[p] = u.parts[p].Add(speed)
	s.users[account.email] = u
}

// ObserveNodeTotals takes the usage the node sync just stored, by the panel's tag of each node
// inbound: all there is to go by for a node too old to answer with speeds of its own.
func (s *Sampler) ObserveNodeTotals(totals map[string][2]int64, at time.Time) {
	s.nodes.observeTotals(totals, at)
}

// UserTotals is every moving user's speed in both directions together, for sorting a list. It does
// not wait: a list opened after a quiet time is sorted when the page next asks.
func (s *Sampler) UserTotals() map[string]int64 {
	s.Want()
	out := map[string]int64{}
	if snap := s.latest.Load(); snap != nil {
		for email, u := range snap.users {
			if total := u.total.Total(); total > 0 {
				out[email] = total
			}
		}
	}
	return out
}
