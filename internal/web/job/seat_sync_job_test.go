package job

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/browserproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

// fakeSeatNodes stands in for the nodes' /seats/sync: each answers its seats and records the plans it got.
type fakeSeatNodes struct {
	mu   sync.Mutex
	held map[int][]seats.Seat
	// claims are the accounts something on the node waits for a seat of.
	claims map[int]map[string]int64
	down   map[int]bool
	plans  map[int][]seats.Plan
	// browsers are those that used a login on the node lately.
	browsers map[int]map[string][]string
}

func (f *fakeSeatNodes) sync(_ context.Context, n *model.Node, plan seats.Plan) (seats.Report, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down[n.Id] {
		return seats.Report{}, errors.New("unreachable")
	}
	f.plans[n.Id] = append(f.plans[n.Id], plan)
	return seats.Report{Seats: f.held[n.Id], Claims: f.claims[n.Id], Browsers: f.browsers[n.Id]}, nil
}

func (f *fakeSeatNodes) lastPlan(id int) seats.Plan {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.plans[id]
	if len(p) == 0 {
		return seats.Plan{}
	}
	return p[len(p)-1]
}

func TestSeatSyncHoldsAnAccountToItsLimitAcrossServers(t *testing.T) {
	clock := time.Unix(1_800_000_000, 0)
	now := func() time.Time { return clock }
	ledger := seats.New(now)
	ledger.Take(seats.Hold{ID: "openvpn/1#1/7", Account: "alice", Protocol: "openvpn"}, 1, 0)

	nodes := &fakeSeatNodes{held: map[int][]seats.Seat{}, down: map[int]bool{}, plans: map[int][]seats.Plan{}}
	// The same moment on the node: alice got in there too, a second later.
	nodes.held[2] = []seats.Seat{{ID: "l2tp/9#2/s1", Account: "alice", Protocol: "l2tp", Limit: 1, Since: clock.Add(time.Second)}}
	j := &SeatSyncJob{
		ledger: ledger,
		now:    now,
		nodes: func() ([]*model.Node, error) {
			return []*model.Node{{Id: 2, Enable: true}, {Id: 3, Enable: false}}, nil
		},
		sync: nodes.sync,
	}

	j.Run()
	if got := ledger.Others("alice", "openvpn/1#1/7"); got != 0 {
		t.Fatalf("master counts %d of alice's seats elsewhere; the node's is the one to go", got)
	}
	if _, asked := nodes.plans[3]; asked {
		t.Fatal("a disabled node was asked for its seats")
	}

	j.Run()
	if got := nodes.lastPlan(2); !reflect.DeepEqual(got.Cut, []string{"l2tp/9#2/s1"}) || got.Elsewhere["alice"] != 1 {
		t.Fatalf("node's plan = %+v, want its newer seat cut and the master's counted", got)
	}

	// The node's seat went; bob now holds one there.
	nodes.held[2] = []seats.Seat{{ID: "wireguard/3#5/k", Account: "bob", Protocol: "wireguard", Limit: 2, Since: clock}}
	j.Run()
	if got := ledger.Others("bob", ""); got != 1 {
		t.Fatalf("master counts %d of bob's seats, want the node's", got)
	}

	// The node stops answering: past 30 s its last word no longer counts.
	nodes.down[2] = true
	clock = clock.Add(31 * time.Second)
	j.Run()
	if got := ledger.Others("bob", ""); got != 0 {
		t.Fatalf("master still counts %d seats from a node silent for 31 s", got)
	}
}

func TestDepartureReachesTheNodeHoldingTheSeat(t *testing.T) {
	clock := time.Unix(1_800_000_000, 0)
	now := func() time.Time { return clock }
	ledger := seats.New(now)
	nodes := &fakeSeatNodes{held: map[int][]seats.Seat{}, down: map[int]bool{}, plans: map[int][]seats.Plan{}}
	nodes.held[2] = []seats.Seat{{ID: "wireguard/3#5/k", Account: "alice", Protocol: "wireguard", Limit: 1, Since: clock}}
	nodes.held[4] = []seats.Seat{{ID: "wireguard/7#1/k", Account: "dana", Protocol: "wireguard", Limit: 1, Since: clock}}
	j := &SeatSyncJob{
		ledger: ledger,
		now:    now,
		nodes:  func() ([]*model.Node, error) { return []*model.Node{{Id: 2, Enable: true}, {Id: 4, Enable: true}}, nil },
		sync:   nodes.sync,
	}
	j.Run()
	if ledger.Take(seats.Hold{ID: "openvpn/1#1/7", Account: "alice"}, 1, 0) {
		t.Fatal("let in while the account's WireGuard seat on the node counts")
	}

	// DT Connect, signed in on this panel, says it left WireGuard on the node's location.
	ledger.Depart(seats.Departure{Account: "alice", Protocol: "wireguard", Servers: []string{"node:2"}})
	j.Run()
	if !ledger.Take(seats.Hold{ID: "openvpn/1#1/7", Account: "alice"}, 1, 0) {
		t.Fatal("the departed seat still counts here")
	}
	j.Run()
	if got := nodes.lastPlan(2).Cut; !reflect.DeepEqual(got, []string{"wireguard/3#5/k"}) {
		t.Fatalf("node 2 was told to cut %v", got)
	}
	if got := nodes.lastPlan(4).Cut; len(got) != 0 {
		t.Fatalf("node 4 was told to cut %v", got)
	}
}

// A limit raised while the first device stays connected must not cost the second its seat:
// the master took the first seat's old limit for the account's.
func TestRaisedLimitLetsTheSecondServersSeatStay(t *testing.T) {
	clock := time.Unix(1_800_000_000, 0)
	now := func() time.Time { return clock }
	ledger := seats.New(now)
	ledger.Take(seats.Hold{ID: "openvpn/1#1/7", Account: "alice", Protocol: "openvpn"}, 1, 0)
	nodes := &fakeSeatNodes{held: map[int][]seats.Seat{}, down: map[int]bool{}, plans: map[int][]seats.Plan{}}
	j := &SeatSyncJob{
		ledger: ledger, now: now, sync: nodes.sync,
		nodes: func() ([]*model.Node, error) { return []*model.Node{{Id: 2, Enable: true}}, nil },
	}
	ledger.Limit("alice", 2)
	nodes.held[2] = []seats.Seat{{ID: "l2tp/9#2/s1", Account: "alice", Protocol: "l2tp", Limit: 2, AgeMs: 1000}}
	j.Run()
	j.Run()
	if got := nodes.lastPlan(2); len(got.Cut) != 0 || got.Elsewhere["alice"] != 1 {
		t.Fatalf("node's plan = %+v, want its seat kept under the raised limit", got)
	}
}

func TestSeatSyncTellsANodeWhichOfItsBrowsersSignedOut(t *testing.T) {
	nodes := &fakeSeatNodes{plans: map[int][]seats.Plan{}, browsers: map[int]map[string][]string{2: {"alice": {"laptop", "phone"}}}}
	var asked []browserproxy.Browsers
	var broken error
	j := &SeatSyncJob{
		ledger: seats.New(time.Now),
		now:    time.Now,
		nodes: func() ([]*model.Node, error) {
			return []*model.Node{{Id: 2, Enable: true}, {Id: 3, Enable: true}}, nil
		},
		sync: nodes.sync,
		signedOut: func(b browserproxy.Browsers) (browserproxy.Browsers, error) {
			asked = append(asked, b)
			if broken != nil {
				return nil, broken
			}
			return browserproxy.Browsers{"alice": {"phone"}}, nil
		},
	}
	j.Run()
	j.Run()
	want := map[string][]string{"alice": {"phone"}}
	if got := nodes.lastPlan(2).SignedOut; !reflect.DeepEqual(got, want) {
		t.Fatalf("the node was told %v", got)
	}
	if got := nodes.lastPlan(3).SignedOut; got != nil {
		t.Fatalf("a node without browsers was told %v", got)
	}
	if len(asked) != 2 || !reflect.DeepEqual(asked[0], browserproxy.Browsers{"alice": {"laptop", "phone"}}) {
		t.Fatalf("asked for %v", asked)
	}
	// While the database cannot say, a browser shut out must not get back in.
	broken = errors.New("busy")
	j.Run()
	j.Run()
	if got := nodes.lastPlan(2).SignedOut; !reflect.DeepEqual(got, want) {
		t.Fatalf("with a broken lookup the node was told %v", got)
	}
}
