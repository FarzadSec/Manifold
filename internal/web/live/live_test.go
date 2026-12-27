package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/web/websocket"
)

func node(id int) *int { return &id }

func testDirectory() *directory {
	return newDirectory([]model.Inbound{
		{Id: 1, Tag: "in-443", Protocol: model.VLESS, Remark: "V"},
		{Id: 2, Tag: "in-wg", Protocol: model.WireGuard},
		{Id: 3, Tag: "in-tuic", Protocol: model.TUIC},
		{Id: 4, Tag: "n7-in-443", Protocol: model.VLESS, NodeID: node(7)},
		{Id: 5, Tag: "custom", Protocol: model.OpenVPN, NodeID: node(7)},
		{Id: 6, Tag: "n8-old", Protocol: model.VLESS, NodeID: node(8)},
	}, []model.ClientRecord{{Email: "Alice", OwnerId: 0}, {Email: "bob", OwnerId: 9}, {Email: "carol", OwnerId: 9}})
}

// steady is an engine whose counters grow by so many bytes per second.
func steady(name string, started time.Time, rates map[livespeed.Counter]livespeed.Speed) *source {
	return &source{engine: name, meter: livespeed.NewMeter(), read: func(context.Context) ([]livespeed.Counter, error) {
		now := time.Now()
		var out []livespeed.Counter
		for c, rate := range rates {
			c.Key, c.At = c.Inbound+"/"+c.Email, now
			c.Up = 1_000_000 + int64(float64(rate.Up)*now.Sub(started).Seconds())
			c.Down = 1_000_000 + int64(float64(rate.Down)*now.Sub(started).Seconds())
			out = append(out, c)
		}
		return out, nil
	}}
}

func testSampler(t *testing.T, hub *websocket.Hub, fetchers map[int]fetchReport, sources ...*source) *Sampler {
	t.Helper()
	nodes := newNodeSpeeds()
	nodes.list = func() (map[int]fetchReport, error) { return fetchers, nil }
	dir := testDirectory()
	return &Sampler{
		sources: sources, nodes: nodes, hub: func() *websocket.Hub { return hub },
		load: func() (*directory, error) { return dir, nil },
	}
}

func near(t *testing.T, what string, got, want int64) {
	t.Helper()
	if got < want-want/20 || got > want+want/20 {
		t.Fatalf("%s = %d, want %d within 5 %%", what, got, want)
	}
}

func reportNode(tag string, down int64, users ...livespeed.UserSpeed) fetchReport {
	return func(context.Context) (*livespeed.LiveReport, error) {
		return &livespeed.LiveReport{Inbounds: []livespeed.InboundSpeed{{Tag: tag, Down: down}}, Users: users}, nil
	}
}

var everything = websocket.FullAudience

func TestAReportCoversEveryEngineAndNode(t *testing.T) {
	now := time.Now()
	bobOnNode := livespeed.UserSpeed{Email: "bob", Down: 70_000, Engines: map[string]livespeed.Speed{"openvpn": {Down: 70_000}}}
	stranger := livespeed.UserSpeed{Email: "node-only@x", Down: 1 << 30, Engines: map[string]livespeed.Speed{"xray": {Down: 1 << 30}}}
	s := testSampler(t, websocket.NewHub(), map[int]fetchReport{7: reportNode("custom", 70_000, bobOnNode, stranger)},
		steady("xray", now, map[livespeed.Counter]livespeed.Speed{
			{Inbound: "in-443"}: {Up: 10_000, Down: 100_000}, {Email: "Alice"}: {Up: 10_000, Down: 100_000},
			{Inbound: "in-tuic"}: {Down: 40_000},
		}),
		steady("wireguard", now, map[livespeed.Counter]livespeed.Speed{{Inbound: "in-wg", Email: "bob"}: {Up: 5_000, Down: 20_000}}),
		steady("tuic", now, map[livespeed.Counter]livespeed.Speed{{Inbound: "in-tuic", Email: "alice"}: {Down: 40_000}}),
	)
	r := s.Report(context.Background(), everything)

	speeds := map[int]livespeed.InboundSpeed{}
	for _, in := range r.Inbounds {
		speeds[in.Id] = in
	}
	if len(speeds) != 6 {
		t.Fatalf("report lists %d inbounds, want all 6, the idle ones with zeros", len(speeds))
	}
	near(t, "VLESS down", speeds[1].Down, 100_000)
	near(t, "VLESS up", speeds[1].Up, 10_000)
	near(t, "WireGuard down", speeds[2].Down, 20_000)
	near(t, "TUIC, which Xray and TUIC both count", speeds[3].Down, 40_000)
	near(t, "the node's OpenVPN", speeds[5].Down, 70_000)
	if speeds[4].Down != 0 || speeds[5].NodeId == nil || *speeds[5].NodeId != 7 || speeds[1].Protocol != "vless" {
		t.Fatalf("inbounds = %+v", r.Inbounds)
	}
	near(t, "total down", r.Total.Down, 230_000)

	users := map[string]livespeed.UserSpeed{}
	for _, u := range r.Users {
		users[u.Email] = u
	}
	if len(users) != 2 {
		t.Fatalf("users = %+v, want Alice and bob, not the account only the node has", r.Users)
	}
	near(t, "Alice over Xray and TUIC", users["Alice"].Down, 140_000)
	near(t, "bob here and on the node", users["bob"].Down, 90_000)
	near(t, "bob's OpenVPN part", users["bob"].Engines["openvpn"].Down, 70_000)
	if r.Users[0].Email != "Alice" {
		t.Fatalf("users are not sorted by speed: %+v", r.Users)
	}
}

// The panel stores a node's inbound with the node's prefix, and an adopted one without it.
func TestANodesTagFindsThePanelsInbound(t *testing.T) {
	d := testDirectory()
	for tag, want := range map[string]int{"in-443": 4, "n7-in-443": 4, "custom": 5, "n7-custom": 5, "unknown": 0} {
		if got := d.inboundOn(7, tag); got != want {
			t.Fatalf("node 7 calls %q inbound %d, want %d", tag, got, want)
		}
	}
	if got := d.inboundOn(0, "custom"); got != 0 {
		t.Fatalf("a node's inbound was taken for this server's: %d", got)
	}
}

// A speed shows under the stored name, to its owner only: two names may differ in letter case alone.
func TestASpeedBelongsToTheNameAsItIsStored(t *testing.T) {
	d := newDirectory(nil, []model.ClientRecord{{Email: "ali", OwnerId: 3}, {Email: "Ali", OwnerId: 9}, {Email: "Bob", OwnerId: 9}})
	for email, want := range map[string]account{"ali": {"ali", 3}, "Ali": {"Ali", 9}, "Bob": {"Bob", 9}, "bob": {"Bob", 9}} {
		if got, _ := d.account(email); got != want {
			t.Errorf("%q is taken for %+v, want %+v", email, got, want)
		}
	}
}

type watcher struct {
	client *websocket.Client
	frames chan LiveFrame
}

func watch(t *testing.T, hub *websocket.Hub, audience websocket.Audience, w websocket.LiveWatch) *watcher {
	t.Helper()
	c := websocket.NewClient(fmt.Sprintf("%+v", audience), audience)
	hub.Register(c)
	c.SetWatch(&w)
	out := &watcher{client: c, frames: make(chan LiveFrame, 16)}
	go func() {
		for raw := range c.Send {
			var msg struct {
				Type    string
				Payload LiveFrame
			}
			if json.Unmarshal(raw, &msg) == nil && msg.Type == string(websocket.MessageTypeLive) {
				out.frames <- msg.Payload
			}
		}
		close(out.frames)
	}()
	return out
}

func (w *watcher) settled(t *testing.T) LiveFrame {
	t.Helper()
	deadline := time.After(6 * time.Second)
	var last LiveFrame
	for n := 0; n < 3; n++ {
		select {
		case f, ok := <-w.frames:
			if !ok {
				t.Fatal("the connection was closed")
			}
			last = f
		case <-deadline:
			t.Fatal("no live frame within six seconds")
		}
	}
	return last
}

func emailsOf(users []livespeed.UserSpeed) string {
	var out []string
	for _, u := range users {
		out = append(out, u.Email)
	}
	return strings.Join(out, " ")
}

// A reseller's page asks for whatever it likes; the frame holds its own users and no total.
func TestAFrameHoldsOnlyWhatItsAudienceMaySee(t *testing.T) {
	hub := websocket.NewHub()
	go hub.Run()
	t.Cleanup(hub.Stop)
	now := time.Now()
	s := testSampler(t, hub, nil,
		steady("xray", now, map[livespeed.Counter]livespeed.Speed{{Inbound: "in-443"}: {Down: 90_000}, {Email: "Alice"}: {Down: 60_000}, {Email: "bob"}: {Down: 30_000}}),
		steady("wireguard", now, map[livespeed.Counter]livespeed.Speed{{Inbound: "in-wg", Email: "carol"}: {Down: 20_000}, {Inbound: "in-wg", Email: "bob"}: {Down: 1_000}}),
	)
	ask := websocket.LiveWatch{Inbounds: true, Emails: []string{"alice", "bob", "nobody"}, Top: 10}
	byWireGuard := ask
	byWireGuard.Engine, byWireGuard.Top = "wireguard", 1
	admin := watch(t, hub, everything, ask)
	filtered := watch(t, hub, everything, byWireGuard)
	reseller := watch(t, hub, websocket.Audience{UserID: 9, Users: true, OwnUsers: true}, ask)
	poolOnly := watch(t, hub, websocket.Audience{UserID: 3, Pool: true}, ask)
	s.Want()

	f := admin.settled(t)
	if len(f.Inbounds) != 2 || f.Total == nil || emailsOf(f.Users) != "Alice bob" || emailsOf(f.Top) != "Alice bob carol" {
		t.Fatalf("the admin's frame = %+v", f)
	}
	near(t, "total down", f.Total.Down, 111_000)
	near(t, "bob on both engines", f.Users[1].Down, 31_000)
	if f := filtered.settled(t); emailsOf(f.Top) != "carol" || f.Top[0].Down > 21_000 {
		t.Fatalf("the fastest WireGuard user = %+v, want carol", f.Top)
	}
	if f := reseller.settled(t); f.Total != nil || f.Inbounds != nil || emailsOf(f.Users) != "bob" || emailsOf(f.Top) != "bob carol" {
		t.Fatalf("the reseller's frame = %+v, want its own users and nothing of the server", f)
	}
	if f := poolOnly.settled(t); len(f.Inbounds) != 2 || len(f.Users) != 0 || len(f.Top) != 0 {
		t.Fatalf("the frame of an account that may not read users = %+v", f)
	}
}

// Turning a page showed every user on it as idle until the next sample.
func TestAChangedWatchIsAnsweredAtOnce(t *testing.T) {
	hub := websocket.NewHub()
	go hub.Run()
	t.Cleanup(hub.Stop)
	s := testSampler(t, hub, nil, steady("xray", time.Now(), map[livespeed.Counter]livespeed.Speed{{Email: "Alice"}: {Down: 60_000}, {Email: "bob"}: {Down: 30_000}}))
	page := watch(t, hub, everything, websocket.LiveWatch{Emails: []string{"Alice"}})
	s.Want()
	page.settled(t)
	page.client.SetWatch(&websocket.LiveWatch{Emails: []string{"bob"}})
	s.Watch(page.client)
	select {
	case f := <-page.frames:
		if emailsOf(f.Users) != "bob" {
			t.Fatalf("the answer holds %q, want bob", emailsOf(f.Users))
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("the page waits for the next sample")
	}
}

func TestNothingIsReadWhenNobodyLooks(t *testing.T) {
	var mu sync.Mutex
	reads := 0
	counting := &source{engine: "xray", meter: livespeed.NewMeter(), read: func(context.Context) ([]livespeed.Counter, error) {
		mu.Lock()
		defer mu.Unlock()
		reads++
		return nil, nil
	}}
	s := testSampler(t, websocket.NewHub(), nil, counting)
	time.Sleep(50 * time.Millisecond)
	if reads != 0 {
		t.Fatalf("%d reads before anybody asked", reads)
	}
	s.Report(context.Background(), everything)
	s.mu.Lock()
	s.until = time.Now()
	s.mu.Unlock()
	time.Sleep(sampleEvery + 300*time.Millisecond)
	mu.Lock()
	before := reads
	mu.Unlock()
	time.Sleep(sampleEvery + 300*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if reads != before || reads == 0 {
		t.Fatalf("reads went from %d to %d after the last question", before, reads)
	}
	if s.latest.Load() != nil {
		t.Fatal("the last picture stayed to answer a later question")
	}
}

// One engine that hangs, such as a core that stops answering, held every other speed back.
func TestASlowEngineDoesNotHoldTheOthers(t *testing.T) {
	stuck := &source{engine: "mtproto", meter: livespeed.NewMeter(), read: func(ctx context.Context) ([]livespeed.Counter, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	s := testSampler(t, websocket.NewHub(), nil, stuck,
		steady("wireguard", time.Now(), map[livespeed.Counter]livespeed.Speed{{Inbound: "in-wg", Email: "bob"}: {Down: 20_000}}))
	begun := time.Now()
	r := s.Report(context.Background(), everything)
	if took := time.Since(begun); took > readyAfter+1500*time.Millisecond {
		t.Fatalf("the report took %v", took)
	}
	if len(r.Users) != 1 {
		t.Fatalf("users = %+v", r.Users)
	}
	near(t, "bob", r.Users[0].Down, 20_000)
}

// A node that was not updated yet answers 404. Its inbounds are measured by the usage the node
// sync stores, over the time in which that moved.
func TestAnOldNodeIsMeasuredByItsStoredUsage(t *testing.T) {
	asked := 0
	s := testSampler(t, websocket.NewHub(), map[int]fetchReport{8: func(context.Context) (*livespeed.LiveReport, error) {
		asked++
		return nil, fmt.Errorf("%w: HTTP 404", runtime.ErrNoLiveSpeeds)
	}})
	dir := testDirectory()
	s.gather(dir)
	s.gather(dir)
	if asked != 1 {
		t.Fatalf("the old node was asked %d times", asked)
	}
	start := time.Now().Add(-80 * time.Second)
	sync := func(second int, down int64) {
		s.ObserveNodeTotals(map[string][2]int64{"n8-old": {0, down}}, start.Add(time.Duration(second)*time.Second))
	}
	sync(0, 0)
	sync(5, 500_000)
	at := func(second int) int64 {
		return s.picture(start.Add(time.Duration(second)*time.Second), dir).inbounds[6].Down
	}
	near(t, "steady", at(6), 100_000)
	// Its OpenVPN is booked every ten seconds, which the sync may see 15 s later.
	sync(20, 2_000_000)
	near(t, "booked in lumps", at(34), 100_000)
	// Out of reach for 50 s, in which 600 kB passed.
	for second := 25; second < 70; second += 5 {
		sync(second, 2_000_000)
	}
	if got := at(55); got != 0 {
		t.Fatalf("a node that stopped still shows %d", got)
	}
	sync(70, 2_600_000)
	if got := at(71); got != 0 {
		t.Fatalf("what passed in the gap shows as %d now", got)
	}
	sync(75, 3_100_000)
	near(t, "back in reach", at(76), 100_000)
}

func TestANodeThatStopsAnsweringLosesItsSpeed(t *testing.T) {
	answer := reportNode("custom", 5000)
	s := testSampler(t, websocket.NewHub(), map[int]fetchReport{7: func(ctx context.Context) (*livespeed.LiveReport, error) { return answer(ctx) }})
	dir := testDirectory()
	s.gather(dir)
	now := time.Now()
	if got := s.picture(now, dir).inbounds[5].Down; got != 5000 {
		t.Fatalf("the node's inbound = %d", got)
	}
	answer = func(context.Context) (*livespeed.LiveReport, error) { return nil, errors.New("connection refused") }
	s.gather(dir)
	if got := s.picture(now.Add(nodeAnswerFor+time.Second), dir).inbounds[5].Down; got != 0 {
		t.Fatalf("after the node went away its inbound still shows %d", got)
	}
}

// A frame's size follows what the page shows, not the number of users moving.
func BenchmarkTickWithFiveThousandUsers(b *testing.B) {
	hub := websocket.NewHub()
	inbounds := make([]model.Inbound, 100)
	for i := range inbounds {
		inbounds[i] = model.Inbound{Id: i + 1, Tag: fmt.Sprintf("in-%d", i)}
	}
	clients := make([]model.ClientRecord, 5000)
	counters := make([]livespeed.Counter, 0, 5100)
	for i := range clients {
		clients[i] = model.ClientRecord{Email: fmt.Sprintf("customer-%d", i)}
		counters = append(counters, livespeed.Counter{Key: "u" + clients[i].Email, Email: clients[i].Email})
	}
	for i := range inbounds {
		counters = append(counters, livespeed.Counter{Key: inbounds[i].Tag, Inbound: inbounds[i].Tag})
	}
	dir := newDirectory(inbounds, clients)
	at := time.Now()
	src := &source{engine: "xray", meter: livespeed.NewMeter(), read: func(context.Context) ([]livespeed.Counter, error) {
		at = at.Add(2 * time.Second)
		out := slices.Clone(counters)
		for i := range out {
			out[i].Down += at.Unix() * int64(i)
			out[i].At = at
		}
		return out, nil
	}}
	s := &Sampler{sources: []*source{src}, nodes: newNodeSpeeds(), hub: func() *websocket.Hub { return hub }}
	emails := make([]string, 200)
	for i := range emails {
		emails[i] = clients[i*7].Email
	}
	size := 0
	for b.Loop() {
		s.gather(dir)
		snap := s.picture(at, dir)
		frame := snap.frame(websocket.FullAudience, &websocket.LiveWatch{Inbounds: true, Emails: emails, Top: 10})
		data, err := json.Marshal(frame)
		if err != nil {
			b.Fatal(err)
		}
		size = len(data)
	}
	b.ReportMetric(float64(size), "bytes/frame")
}

// An open page keeps sampling alive; a panel that stops closes its database under it all the same.
func TestRestEndsSamplingUnderAnOpenPage(t *testing.T) {
	hub := websocket.NewHub()
	go hub.Run()
	t.Cleanup(hub.Stop)
	s := testSampler(t, hub, nil, steady("xray", time.Now(), map[livespeed.Counter]livespeed.Speed{{Inbound: "in-443"}: {Down: 100_000}}))
	dir := testDirectory()
	var reads atomic.Int64
	s.load = func() (*directory, error) { reads.Add(1); return dir, nil }
	page := watch(t, hub, everything, websocket.LiveWatch{Inbounds: true})
	s.Watch(page.client)
	page.settled(t)

	began := time.Now()
	s.Rest()
	if took := time.Since(began); took > time.Second {
		t.Fatalf("the end was waited for %s", took)
	}
	seen := reads.Load()
	time.Sleep(sampleEvery + 200*time.Millisecond)
	if got := reads.Load(); got != seen {
		t.Fatalf("the database was read %d times after the rest", got-seen)
	}
	s.Rest()
	s.Watch(page.client)
	page.settled(t)
	if reads.Load() == seen {
		t.Fatal("the next question did not start the sampling again")
	}
	s.Rest()
}
