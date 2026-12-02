package service

import (
	"context"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

func up(id int, rx uint64) tunnel.TunnelStatus {
	return tunnel.TunnelStatus{ID: id, State: tunnel.StateUp, RxBytes: rx}
}

func sampleTimes(samples []TunnelHistorySample) []int64 {
	out := make([]int64, len(samples))
	for i, s := range samples {
		out[i] = s.T
	}
	return out
}

func TestTunnelHistoryRecentKeepsTheLastFiveMinutesOldestFirst(t *testing.T) {
	h := newTunnelHistory()
	start := time.UnixMilli(1_000_000)
	total := tunnelHistoryFineSize + 7
	for i := range total {
		h.record(start.Add(time.Duration(i)*tunnelHistoryFineStep), []tunnel.TunnelStatus{up(1, uint64(i))})
	}
	got, err := h.read(TunnelHistorySpanRecent)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Samples) != tunnelHistoryFineSize {
		t.Fatalf("kept %d samples, want %d", len(got.Samples), tunnelHistoryFineSize)
	}
	first, last := got.Samples[0], got.Samples[len(got.Samples)-1]
	if first.Statuses[0].RxBytes != 7 || last.Statuses[0].RxBytes != uint64(total-1) {
		t.Fatalf("window is %d..%d, want 7..%d", first.Statuses[0].RxBytes, last.Statuses[0].RxBytes, total-1)
	}
	if got.Step != int(tunnelHistoryFineStep/time.Second) {
		t.Fatalf("step %d", got.Step)
	}
}

func TestTunnelHistoryHourKeepsOneSamplePerCoarseStepAndEndsAtTheLatest(t *testing.T) {
	h := newTunnelHistory()
	start := time.UnixMilli(10_000_000)
	// 25 fine samples, 3 s apart, span 72 s: coarse samples at 0 s, 30 s and 60 s.
	for i := range 25 {
		h.record(start.Add(time.Duration(i)*tunnelHistoryFineStep), []tunnel.TunnelStatus{up(1, uint64(i))})
	}
	got, err := h.read(TunnelHistorySpanHour)
	if err != nil {
		t.Fatal(err)
	}
	ms := start.UnixMilli()
	want := []int64{ms, ms + 30_000, ms + 60_000, ms + 72_000}
	if gotT := sampleTimes(got.Samples); !equalInt64(gotT, want) {
		t.Fatalf("hour samples at %v, want %v", gotT, want)
	}
	if got.Step != int(tunnelHistoryCoarseStep/time.Second) {
		t.Fatalf("step %d", got.Step)
	}
}

func TestTunnelHistoryHourDropsWhatIsOlderThanAnHour(t *testing.T) {
	h := newTunnelHistory()
	start := time.UnixMilli(0).Add(time.Hour)
	for i := range tunnelHistoryCoarseSize + 3 {
		h.record(start.Add(time.Duration(i)*tunnelHistoryCoarseStep), nil)
	}
	got, _ := h.read(TunnelHistorySpanHour)
	if len(got.Samples) != tunnelHistoryCoarseSize {
		t.Fatalf("kept %d, want %d", len(got.Samples), tunnelHistoryCoarseSize)
	}
	if got.Samples[0].T != start.Add(3*tunnelHistoryCoarseStep).UnixMilli() {
		t.Fatalf("oldest kept at %d", got.Samples[0].T)
	}
}

func TestTunnelHistoryRecordsStateChangesAtTheirSince(t *testing.T) {
	h := newTunnelHistory()
	now := time.UnixMilli(5_000_000)
	h.record(now, []tunnel.TunnelStatus{{ID: 2, State: tunnel.StateConnecting}, {ID: 3, State: tunnel.StateUp}})
	h.record(now.Add(3*time.Second), []tunnel.TunnelStatus{
		{ID: 2, State: tunnel.StateUp, Since: now.Add(2 * time.Second).UnixMilli()},
		{ID: 3, State: tunnel.StateUp},
	})
	// 3 was deleted: no change is made up for it; 2 went down without a Since.
	h.record(now.Add(6*time.Second), []tunnel.TunnelStatus{{ID: 2, State: tunnel.StateDown}})
	got, _ := h.read(TunnelHistorySpanRecent)
	want := []TunnelStateChange{
		{T: now.Add(2 * time.Second).UnixMilli(), ID: 2, From: tunnel.StateConnecting, To: tunnel.StateUp},
		{T: now.Add(6 * time.Second).UnixMilli(), ID: 2, From: tunnel.StateUp, To: tunnel.StateDown},
	}
	if len(got.Changes) != len(want) {
		t.Fatalf("changes %+v, want %+v", got.Changes, want)
	}
	for i := range want {
		if got.Changes[i] != want[i] {
			t.Fatalf("change %d is %+v, want %+v", i, got.Changes[i], want[i])
		}
	}
	// A tunnel that comes back after its deletion starts afresh, with no change from before.
	h.record(now.Add(9*time.Second), []tunnel.TunnelStatus{{ID: 2, State: tunnel.StateDown}, {ID: 3, State: tunnel.StateDown}})
	if got, _ := h.read(TunnelHistorySpanRecent); len(got.Changes) != 2 {
		t.Fatalf("a re-added tunnel made a change: %+v", got.Changes)
	}
}

func TestTunnelHistoryKeepsOnlyTheLatestChanges(t *testing.T) {
	h := newTunnelHistory()
	now := time.UnixMilli(1)
	states := []string{tunnel.StateUp, tunnel.StateDown}
	for i := range tunnelHistoryChangesSize + 5 {
		h.record(now.Add(time.Duration(i)*time.Second), []tunnel.TunnelStatus{{ID: 1, State: states[i%2]}})
	}
	got, _ := h.read(TunnelHistorySpanRecent)
	if len(got.Changes) != tunnelHistoryChangesSize {
		t.Fatalf("kept %d changes", len(got.Changes))
	}
	if last := got.Changes[len(got.Changes)-1]; last.T != now.Add(time.Duration(tunnelHistoryChangesSize+4)*time.Second).UnixMilli() {
		t.Fatalf("newest change at %d", last.T)
	}
}

func TestTunnelHistorySortsEndsByID(t *testing.T) {
	h := newTunnelHistory()
	h.record(time.UnixMilli(1), []tunnel.TunnelStatus{up(9, 0), up(2, 0), up(5, 0)})
	got, _ := h.read(TunnelHistorySpanRecent)
	ids := []int{}
	for _, st := range got.Samples[0].Statuses {
		ids = append(ids, st.ID)
	}
	if len(ids) != 3 || ids[0] != 2 || ids[1] != 5 || ids[2] != 9 {
		t.Fatalf("ids %v", ids)
	}
}

func TestTunnelHistoryRefusesAnUnknownSpan(t *testing.T) {
	if _, err := newTunnelHistory().read("1d"); err == nil || err.Error() != `tunnel history: span "1d" is not 5m or 1h` {
		t.Fatalf("err %v", err)
	}
}

type statusEngine struct {
	quietEngine
	statuses []tunnel.TunnelStatus
}

func (e statusEngine) Statuses() []tunnel.TunnelStatus { return e.statuses }

func TestSampleTunnelHistoryReadsTheManagerUntilStopped(t *testing.T) {
	prevManager, prevHistory := tunnelManager, tunnelStatusHistory
	t.Cleanup(func() { tunnelManager, tunnelStatusHistory = prevManager, prevHistory })
	tunnelManager = func() tunnelEngine { return statusEngine{statuses: []tunnel.TunnelStatus{up(4, 99)}} }
	tunnelStatusHistory = newTunnelHistory()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { SampleTunnelHistory(ctx, 5*time.Millisecond); close(done) }()
	deadline := time.After(2 * time.Second)
	for {
		got, _ := (&TunnelService{}).History(TunnelHistorySpanRecent)
		if len(got.Samples) >= 2 {
			if st := got.Samples[0].Statuses; len(st) != 1 || st[0].ID != 4 || st[0].RxBytes != 99 {
				t.Fatalf("sample %+v", st)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatal("no samples taken")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("sampler did not stop with its context")
	}
}

func equalInt64(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Each status already carries its probe window; a sample keeps the path's reading, not the window,
// or five minutes of history would repeat thirty echoes per protocol a hundred times over.
func TestTunnelHistoryKeepsPathReadingsWithoutTheirEchoWindow(t *testing.T) {
	h := newTunnelHistory()
	live := []tunnel.TunnelStatus{{ID: 1, State: tunnel.StateUp, Paths: []tunnel.PathStatus{
		{Proto: "udp", State: tunnel.StateUp, LatencyMs: 42, Samples: []float64{41, 42, -1}},
		{Proto: "tcp", State: tunnel.StateDown, Loss: 100, Samples: []float64{-1, -1, -1}},
	}}}
	h.record(time.UnixMilli(1), live)
	got, _ := h.read(TunnelHistorySpanRecent)
	paths := got.Samples[0].Statuses[0].Paths
	if len(paths) != 2 || paths[0].Proto != "udp" || paths[0].LatencyMs != 42 || paths[1].State != tunnel.StateDown || paths[1].Loss != 100 {
		t.Fatalf("paths %+v", paths)
	}
	if paths[0].Samples == nil || len(paths[0].Samples) != 0 || len(paths[1].Samples) != 0 {
		t.Fatalf("echo window kept: %+v", paths)
	}
	if len(live[0].Paths[0].Samples) != 3 {
		t.Fatal("the manager's status was changed")
	}
}
