package wgquick

import (
	"fmt"
	"testing"
	"time"
)

// The seat watch reads the interface every two seconds; the counters carry its time, so a sampler
// that falls between two readings does not take the same bytes for a longer time.
func TestLiveCountersCarryTheReadingsOwnTime(t *testing.T) {
	m, sys, _ := testManager()
	clock := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { return clock }
	if err := m.Ensure(testInstance(peer("alice", aliceKey, "10.0.0.2/32"))); err != nil {
		t.Fatal(err)
	}
	dump := func(rx, tx int64) string {
		return fmt.Sprintf("priv\tpub\t51820\toff\n%s\t(none)\t203.0.113.9:4000\t10.0.0.2/32\t%d\t%d\t%d\toff\n", aliceKey, clock.Unix(), rx, tx)
	}
	if got := m.LiveCounters(); len(got) != 0 {
		t.Fatalf("an interface that was never read has counters: %+v", got)
	}
	sys.dumps["mfwg3"] = dump(700, 52_000)
	m.WatchSeats()
	sys.taken()
	readAt := clock
	clock = clock.Add(1500 * time.Millisecond)
	got := m.LiveCounters()
	if len(got) != 1 || got[0].Up != 700 || got[0].Down != 52_000 || got[0].Email != "alice" || got[0].Inbound != "inbound-51820" {
		t.Fatalf("counters = %+v, want alice with 700 up and 52000 down", got)
	}
	if !got[0].At.Equal(readAt) {
		t.Fatalf("counters are dated %v, the interface was read at %v", got[0].At, readAt)
	}
	if ran := sys.taken(); len(ran) != 0 {
		t.Fatalf("reading live counters started %q", ran)
	}
	if billed, _ := m.CollectTraffic(); len(billed) != 1 || billed[0].Up != 700 || billed[0].Down != 52_000 {
		t.Fatalf("billing got %+v", billed)
	}
}
