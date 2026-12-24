package tuic

import "testing"

// Billing empties the counters every ten seconds; read as they are, the speed fell to zero and
// jumped at each collection.
func TestLiveCountersKeepGrowingAcrossACollection(t *testing.T) {
	users := NewUserRegistry()
	users.SetUsers([]TuicClientSettings{{UUID: "a0000000-0000-0000-0000-000000000015", Password: "p", Email: "u"}})
	read := func() (int64, int64) {
		t.Helper()
		got := users.liveCounters(nil, 3, "tuic-in")
		if len(got) != 1 || got[0].Email != "u" || got[0].Inbound != "tuic-in" {
			t.Fatalf("counters = %+v", got)
		}
		return got[0].Up, got[0].Down
	}
	users.AddTestTraffic("u", 100, 9000)
	if up, down := read(); up != 100 || down != 9000 {
		t.Fatalf("before a collection: %d up, %d down", up, down)
	}
	if deltas := users.CollectTrafficDeltas(); len(deltas) != 1 || deltas[0].Up != 100 || deltas[0].Down != 9000 {
		t.Fatalf("billing got %+v after the counters were read", deltas)
	}
	users.AddTestTraffic("u", 1, 2)
	if up, down := read(); up != 101 || down != 9002 {
		t.Fatalf("after a collection: %d up, %d down, want 101 and 9002", up, down)
	}
}
