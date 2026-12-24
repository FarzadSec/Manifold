package seats

import (
	"reflect"
	"testing"
	"time"
)

func seatAt(id, account string, limit, second int) Seat {
	return Seat{ID: id, Account: account, Limit: limit, Since: time.Unix(1_800_000_000+int64(second), 0)}
}

func TestCoordinateKeepsTheOldestSeatsAcrossServers(t *testing.T) {
	servers := map[string]Report{
		"":       {Seats: []Seat{seatAt("openvpn/1#1/7", "alice", 1, 0), seatAt("openvpn/1#1/8", "bob", 2, 0), seatAt("x", "carol", 0, 0)}},
		"node:1": {Seats: []Seat{seatAt("l2tp/9#2/s1", "alice", 1, 1), seatAt("y", "carol", 0, 1)}},
		"node:2": {Seats: []Seat{seatAt("wireguard/3#4/k", "bob", 2, 2)}},
	}
	got := Coordinate(servers)
	want := map[string]Plan{
		"":       {Report: true, Elsewhere: map[string]int{"bob": 1}},
		"node:1": {Report: true, Elsewhere: map[string]int{"alice": 1, "bob": 2}, Cut: []string{"l2tp/9#2/s1"}},
		"node:2": {Report: true, Elsewhere: map[string]int{"alice": 1, "bob": 1}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("plans = %+v\nwant    %+v", got, want)
	}
}

func TestCoordinateHoldsAnAccountToItsLowestLimit(t *testing.T) {
	// A server that has not yet applied a lowered limit still reports the old one.
	got := Coordinate(map[string]Report{
		"":       {Seats: []Seat{seatAt("a", "alice", 2, 0)}},
		"node:1": {Seats: []Seat{seatAt("b", "alice", 1, 1)}},
	})
	if cut := got["node:1"].Cut; !reflect.DeepEqual(cut, []string{"b"}) {
		t.Fatalf("cut %v, want the newer seat under the lower limit", cut)
	}
}

func reported(id, account string, limit int, age, silent time.Duration) Seat {
	return Seat{ID: id, Account: account, Limit: limit, AgeMs: age.Milliseconds(), SilentMs: silent.Milliseconds()}
}

func TestReportedAgesDecideWhateverTheServersClocksSay(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	// The node's clock runs ten minutes behind, so its newer login carries the older time.
	node := reported("l2tp/9#2/s1", "alice", 1, 5*time.Second, 0)
	node.Since = now.Add(-10 * time.Minute)
	own := reported("openvpn/1#1/7", "alice", 1, time.Minute, 0)
	own.Since = now.Add(-time.Minute)
	got := Coordinate(map[string]Report{
		"":       {Seats: []Seat{own}},
		"node:1": {Seats: OnClockOf(now, []Seat{node})},
	})
	if cut := got["node:1"].Cut; !reflect.DeepEqual(cut, []string{"l2tp/9#2/s1"}) || len(got[""].Cut) != 0 {
		t.Fatalf("plans = %+v, want the login of five seconds ago cut", got)
	}
	// A node that sends no age keeps the time it named.
	if s := OnClockOf(now, []Seat{{ID: "old", Since: now.Add(-time.Hour)}}); !s[0].Since.Equal(now.Add(-time.Hour)) {
		t.Fatalf("an older node's seat moved to %s", s[0].Since)
	}
}

func TestDeadSeatOnOneServerGivesWayToTheDeviceOnAnother(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	dead := reported("openvpn/1#1/7", "alice", 1, time.Hour, 26*time.Second)
	dead.Dead = true
	// Nothing has the seat there yet: the login waiting on the node must stop counting the dead one.
	got := Coordinate(map[string]Report{
		"":       {Seats: OnClockOf(now, []Seat{dead})},
		"node:1": {Claims: map[string]int64{"alice": 3000}},
	})
	if n := got["node:1"].Elsewhere["alice"]; n != 0 {
		t.Fatalf("the node still counts %d dead seats of alice's elsewhere", n)
	}
	got = Coordinate(map[string]Report{
		"":       {Seats: OnClockOf(now, []Seat{dead})},
		"node:1": {Seats: OnClockOf(now, []Seat{reported("l2tp/9#2/s1", "alice", 1, time.Second, 0)})},
	})
	if !reflect.DeepEqual(got[""].Cut, []string{"openvpn/1#1/7"}) || len(got["node:1"].Cut) != 0 {
		t.Fatalf("plans = %+v, want the dead seat cut and the new one kept", got)
	}
}

func TestDeviceThatMovedToAnotherServerKeepsItsNewSeat(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	older, newer := reported("openvpn/1#1/7", "alice", 1, time.Minute, 0), reported("openvpn/4#1/2", "alice", 1, time.Second, 0)
	older.Device, newer.Device = "phone", "phone"
	got := Coordinate(map[string]Report{
		"node:1": {Seats: OnClockOf(now, []Seat{older})},
		"node:2": {Seats: OnClockOf(now, []Seat{newer})},
	})
	if !reflect.DeepEqual(got["node:1"].Cut, []string{"openvpn/1#1/7"}) || !reflect.DeepEqual(got["node:1"].End, []string{"openvpn/1#1/7"}) || len(got["node:2"].Cut) != 0 {
		t.Fatalf("plans = %+v, want the phone's older connection cut for good", got)
	}
	// Before it has a seat there, the node knows whose seat the other server holds.
	got = Coordinate(map[string]Report{"node:1": {Seats: OnClockOf(now, []Seat{older})}, "node:2": {}})
	l, c := newTestLedger()
	l.SetPlan(got["node:2"], c.now().Add(time.Minute))
	if l.Take(Hold{ID: "a", Account: "alice", Device: "laptop"}, 1, 0) {
		t.Fatal("another device was let in beside the phone on the other server")
	}
	if !l.Take(Hold{ID: "b", Account: "alice", Device: "phone"}, 1, 0) {
		t.Fatal("the phone was refused for its own seat on the other server")
	}
}

func TestClaimOnOneServerQuestionsTheSeatOnAnother(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	seat := reported("wireguard/3#1/k", "alice", 1, time.Hour, 500*time.Millisecond)
	got := Coordinate(map[string]Report{
		"":       {Seats: OnClockOf(now, []Seat{seat})},
		"node:1": {Claims: map[string]int64{"alice": 4000}},
	})
	if !reflect.DeepEqual(got[""].Contested, []string{"alice"}) || len(got["node:1"].Contested) != 0 {
		t.Fatalf("contested: %v and %v, want the holder's server asked, not the claimant's", got[""].Contested, got["node:1"].Contested)
	}
	if got["node:1"].Proven["alice"] != 1 {
		t.Fatalf("plan %+v: the seat was heard after the claim, which settles it", got["node:1"])
	}

	// The holder's server puts the question to the device.
	l, c := newTestLedger()
	var asked []string
	l.ask = func(address string) bool {
		asked = append(asked, address)
		return false
	}
	l.Take(Hold{ID: "wireguard/3#1/k", Account: "alice", Protocol: "wireguard"}, 1, 0)
	l.Confirm("wireguard/3#1/k", "10.0.0.2")
	l.SetPlan(got[""], c.now().Add(time.Minute))
	c.add(askAgain)
	l.Judge()
	if !reflect.DeepEqual(asked, []string{"10.0.0.2"}) {
		t.Fatalf("asked %v", asked)
	}
	if claims := l.Report().Claims; len(claims) != 0 {
		t.Fatalf("the holder's server passed the other's claim on as its own: %v", claims)
	}

	// The login waiting on the other server is settled by the master's word.
	n, nc := newTestLedger()
	n.SetPlan(Plan{Elsewhere: map[string]int{"alice": 1}}, nc.now().Add(time.Minute))
	verdict := login(n, Hold{ID: "openvpn/1#1/1", Account: "alice", Protocol: "openvpn"}, 1, time.Minute)
	nc.add(3 * time.Second)
	n.Judge()
	if ago := n.Report().Claims["alice"]; ago != 3000 || *verdict != "" {
		t.Fatalf("claim %d ms old, verdict %q before the master answered", ago, *verdict)
	}
	n.SetPlan(got["node:1"], nc.now().Add(time.Minute))
	n.Judge()
	if *verdict != "refused" {
		t.Fatalf("verdict %q although the device on the other server is alive", *verdict)
	}
}
