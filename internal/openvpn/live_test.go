package openvpn

import (
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
)

func liveOf(f *fakeServer) []livespeed.Counter {
	f.settle()
	m := &Manager{servers: map[int]*managed{1: {ctl: f.ctl, tag: "in-1"}}}
	return m.LiveCounters()
}

// OpenVPN's "received" is the user's upload; the two were easy to swap, and the counters of a
// session have to stand while billing drains the same bytes.
func TestLiveCountersFollowOpenVPNWithoutTouchingBilling(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw"})
	f.connect(4, "alice", "pw")
	if got := liveOf(f); len(got) != 0 {
		t.Fatalf("a session OpenVPN has not reported on has counters: %+v", got)
	}
	f.emit(">BYTECOUNT_CLI:4,1000,90000")
	first := liveOf(f)
	if len(first) != 1 || first[0].Up != 1000 || first[0].Down != 90000 || first[0].Email != "alice" || first[0].Inbound != "in-1" {
		t.Fatalf("counters = %+v, want alice with 1000 up and 90000 down", first)
	}
	if billed, _ := f.ctl.drain(); billed["alice"] != (usage{up: 1000, down: 90000}) {
		t.Fatalf("billing got %+v after the counters were read", billed)
	}

	f.clock = f.clock.Add(3 * time.Second)
	if again := liveOf(f); again[0] != first[0] {
		t.Fatalf("without a new report the reading changed: %+v, then %+v", first[0], again[0])
	}
	f.emit(">BYTECOUNT_CLI:4,1500,190000")
	second := liveOf(f)
	if second[0].Key != first[0].Key || second[0].Down != 190000 || second[0].At.Sub(first[0].At) != 3*time.Second {
		t.Fatalf("second reading = %+v after %+v", second[0], first[0])
	}

	f.disconnect(4, 1600, 9_000_000)
	if ended := liveOf(f); len(ended) != 0 {
		t.Fatalf("the total a disconnect reports would show as a spike: %+v", ended)
	}
	if billed, _ := f.ctl.drain(); billed["alice"].down != 9_000_000-90_000 {
		t.Fatalf("billing got %+v at the end", billed)
	}
}
