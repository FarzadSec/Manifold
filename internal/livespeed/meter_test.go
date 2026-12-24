package livespeed

import (
	"fmt"
	"testing"
	"time"
)

var start = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

func at(seconds float64) time.Time { return start.Add(time.Duration(seconds * float64(time.Second))) }

func near(t *testing.T, what string, got, want int64) {
	t.Helper()
	if got < want-want/50 || got > want+want/50 {
		t.Fatalf("%s = %d, want %d within 2 %%", what, got, want)
	}
}

// The old view divided every delta by five seconds; an engine read after ten showed twice its speed.
func TestSpeedDividesByTheTimeThatPassed(t *testing.T) {
	for _, gap := range []float64{1, 2, 2.7, 5, 10} {
		m := NewMeter()
		for i := range 4 {
			when := float64(i) * gap
			m.Observe([]Counter{{Key: "a", Inbound: "in", Email: "u", Up: int64(1000 * when), Down: int64(50_000 * when), At: at(when), Every: time.Duration(gap * float64(time.Second))}})
		}
		inbounds, users := m.Speeds(at(3 * gap))
		near(t, fmt.Sprintf("down at a gap of %vs", gap), users["u"].Down, 50_000)
		near(t, fmt.Sprintf("up at a gap of %vs", gap), inbounds["in"].Up, 1000)
	}
}

// Asking twice within one reading of the engine saw the same bytes and a longer time.
func TestTheEnginesOwnClockCounts(t *testing.T) {
	m := NewMeter()
	read := func(engine float64) Counter {
		return Counter{Key: "a", Email: "u", Down: int64(80_000 * engine), At: at(engine), Every: 2 * time.Second}
	}
	for _, engine := range []float64{0, 2, 2, 4, 4, 4, 6.4} {
		m.Observe([]Counter{read(engine)})
	}
	_, users := m.Speeds(at(8))
	near(t, "down", users["u"].Down, 80_000)
}

func TestSpeedFallsToZeroWhenTheUserStops(t *testing.T) {
	t.Run("an engine that is asked", func(t *testing.T) {
		m := NewMeter()
		total := int64(0)
		for i := range 12 {
			if i <= 5 {
				total += 200_000
			}
			m.Observe([]Counter{{Key: "a", Email: "u", Down: total, At: at(float64(i) * 2)}})
			_, users := m.Speeds(at(float64(i) * 2))
			if i >= 5+3 && users["u"].Down != 0 {
				t.Fatalf("%d s after the last byte the speed is still %d", (i-5)*2, users["u"].Down)
			}
		}
	})
	t.Run("an engine that reports only on traffic", func(t *testing.T) {
		m := NewMeter()
		for i := range 4 {
			m.Observe([]Counter{{Key: "a", Email: "u", Down: int64(i) * 200_000, At: at(float64(i) * 2), Every: 2 * time.Second}})
		}
		if _, users := m.Speeds(at(8)); users["u"].Down != 100_000 {
			t.Fatalf("between two reports the speed is %d, want 100000", users["u"].Down)
		}
		if _, users := m.Speeds(at(6 + 6.1)); users["u"].Down != 0 {
			t.Fatalf("six silent seconds later the speed is %d", users["u"].Down)
		}
	})
}

// The total a session leaves behind, or a restarted engine's counter, is no speed of anyone.
// OpenVPN speaks only when a packet passes: after a stop the next word is a keepalive ten seconds
// later, and the last bytes spread over that silence showed as a speed nobody had.
func TestNoGhostAfterASilence(t *testing.T) {
	m := NewMeter()
	total := func(second float64) int64 { return int64(1_000_000 * min(second, 11.5)) }
	spoken := []float64{0, 2, 4, 6, 8, 10, 20, 30}
	for now := 0.0; now <= 32; now++ {
		heard := 0.0
		for _, second := range spoken {
			if second <= now {
				heard = second
			}
		}
		m.Observe([]Counter{{Key: "a", Email: "u", Down: total(heard), At: at(heard), Every: 2 * time.Second}})
		_, users := m.Speeds(at(now))
		switch {
		case now >= 4 && now <= 14:
			near(t, fmt.Sprintf("down %v s in", now), users["u"].Down, 1_000_000)
		case now >= 16 && users["u"].Down != 0:
			t.Fatalf("%v s after the last byte the user still shows %d", now-11.5, users["u"].Down)
		}
	}
}

// A connected phone in a pocket sends a few bytes to keep its tunnel; it was listed as moving data.
func TestAKeepaliveIsNotTraffic(t *testing.T) {
	m := NewMeter()
	for i := range 3 {
		when, n := at(float64(i)*2), int64(i)*2
		m.Observe([]Counter{
			{Key: "quiet", Inbound: "in", Email: "quiet", Up: 40 * n, Down: 60 * n, At: when},
			{Key: "slow", Inbound: "in", Email: "slow", Down: 1000 * n, At: when},
		})
	}
	inbounds, users := m.Speeds(at(4))
	if _, moving := users["quiet"]; moving || users["slow"].Down != 1000 || inbounds["in"].Down != 1000 {
		t.Fatalf("users = %v, inbounds = %v", users, inbounds)
	}
}

func TestNoSpikeFromCountersThatStartOrEnd(t *testing.T) {
	m := NewMeter()
	m.Observe([]Counter{{Key: "s1", Email: "u", Down: 9_000_000_000, At: at(0)}})
	if _, users := m.Speeds(at(0)); len(users) != 0 {
		t.Fatalf("the first reading already has a speed: %v", users)
	}
	m.Observe([]Counter{{Key: "s1", Email: "u", Down: 9_000_010_000, At: at(2)}})
	m.Observe([]Counter{{Key: "s1", Email: "u", Down: 500, At: at(4)}})
	if _, users := m.Speeds(at(4)); users["u"].Down != 0 {
		t.Fatalf("a counter that started anew gives %d", users["u"].Down)
	}
	m.Observe([]Counter{{Key: "s1", Email: "u", Down: 20_500, At: at(6)}})
	if _, users := m.Speeds(at(6)); users["u"].Down != 10_000 {
		t.Fatalf("after a restart the speed is %d, want 10000", users["u"].Down)
	}
	m.Observe(nil)
	if _, users := m.Speeds(at(6.1)); len(users) != 0 {
		t.Fatalf("a session that ended still has a speed: %v", users)
	}
	m.Observe([]Counter{{Key: "s1", Email: "u", Down: 9_000_000, At: at(8)}})
	if _, users := m.Speeds(at(8)); len(users) != 0 {
		t.Fatalf("a key that came back is measured against its old life: %v", users)
	}
}

func TestUsersAndInboundsAddUpTheirSessions(t *testing.T) {
	m := NewMeter()
	for i := range 3 {
		n := int64(i)
		m.Observe([]Counter{
			{Key: "1", Inbound: "de", Email: "u", Up: 1000 * n, Down: 20_000 * n, At: at(float64(2 * n))},
			{Key: "2", Inbound: "de", Email: "v", Down: 40_000 * n, At: at(float64(2 * n))},
			{Key: "3", Inbound: "nl", Email: "u", Down: 2_000 * n, At: at(float64(2 * n))},
			{Key: "4", Inbound: "idle", Email: "w", Down: 77, At: at(float64(2 * n))},
		})
	}
	inbounds, users := m.Speeds(at(4))
	if inbounds["de"] != (Speed{Up: 500, Down: 30_000}) || inbounds["nl"] != (Speed{Down: 1000}) {
		t.Fatalf("inbounds = %v", inbounds)
	}
	if users["u"] != (Speed{Up: 500, Down: 11_000}) || users["v"] != (Speed{Down: 20_000}) {
		t.Fatalf("users = %v", users)
	}
	if _, listed := inbounds["idle"]; listed || len(users) != 2 {
		t.Fatalf("idle counters take room in every frame: %v %v", inbounds, users)
	}
}

func BenchmarkFiveThousandUsers(b *testing.B) {
	m := NewMeter()
	counters := make([]Counter, 5000)
	for n := 0; b.Loop(); n++ {
		for i := range counters {
			counters[i] = Counter{Key: fmt.Sprintf("user>>>%d", i), Email: fmt.Sprintf("user-%d", i), Down: int64(n * i), At: at(float64(n * 2))}
		}
		m.Observe(counters)
		m.Speeds(at(float64(n * 2)))
	}
}
