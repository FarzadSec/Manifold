package mtproto

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"testing"
)

// statsEndpoint stands in for the /stats API of a running mtg.
type statsEndpoint struct {
	mu    sync.Mutex
	users map[string]statsUser
}

func (s *statsEndpoint) set(users map[string]statsUser) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users = users
}

func (s *statsEndpoint) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"users": s.users})
}

// startBilled runs a stand-in mtg for one inbound and points its counters at an endpoint.
func startBilled(t *testing.T) (*Manager, *statsEndpoint, Instance) {
	t.Helper()
	installFakeMtg(t)
	m := &Manager{procs: map[int]*managed{}, swept: true}
	t.Cleanup(m.StopAll)
	inst := Instance{Id: 6, Tag: "in-mt", Port: 24443, Secrets: []SecretEntry{{Name: "alice", Secret: "ee00"}}}
	if err := m.Ensure(inst); err != nil {
		t.Fatal(err)
	}
	stats := &statsEndpoint{}
	server := httptest.NewServer(stats)
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	m.procs[inst.Id].apiPort, _ = strconv.Atoi(u.Port())
	return m, stats, inst
}

func alice(up, down int64) []Traffic {
	return []Traffic{{Tag: "in-mt", Email: "alice", Up: up, Down: down}}
}

// Catches the first interval of every process being taken for a baseline, and a client who was
// taken out and put back being billed nothing until the new counter passed the old one.
func TestEveryByteOfAProcessIsBilledOnce(t *testing.T) {
	m, stats, _ := startBilled(t)
	for _, step := range []struct {
		name     string
		in, out  int64
		up, down int64
	}{
		{"the first reading", 100, 900, 100, 900},
		{"a later one", 150, 1000, 50, 100},
		{"a counter that began again", 30, 40, 30, 40},
	} {
		stats.set(map[string]statsUser{"alice": {Connections: 1, BytesIn: step.in, BytesOut: step.out}})
		got, online := m.CollectTraffic()
		if !slices.Equal(got, alice(step.up, step.down)) || !slices.Equal(online, []string{"alice"}) {
			t.Fatalf("%s: billed %+v, online %v, want %+v", step.name, got, online, alice(step.up, step.down))
		}
	}
	if got, _ := m.CollectTraffic(); len(got) != 0 {
		t.Fatalf("billed %+v for nothing", got)
	}
}

// Catches what was used since the last collection being lost with the process.
func TestAStoppedProcessStillBillsWhatItCounted(t *testing.T) {
	for name, stop := range map[string]func(m *Manager, inst Instance){
		"the panel shuts down":   func(m *Manager, _ Instance) { m.StopAll() },
		"the inbound is removed": func(m *Manager, inst Instance) { m.Remove(inst.Id) },
		"nobody wants it":        func(m *Manager, _ Instance) { m.Reconcile(nil) },
		"a setting restarts it": func(m *Manager, inst Instance) {
			inst.PreferIP = "only-ipv4"
			if err := m.Ensure(inst); err != nil {
				t.Errorf("Ensure: %v", err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, stats, inst := startBilled(t)
			stats.set(map[string]statsUser{"alice": {BytesIn: 100, BytesOut: 900}})
			m.CollectTraffic()
			stats.set(map[string]statsUser{"alice": {BytesIn: 170, BytesOut: 990}})
			stop(m, inst)
			if got, _ := m.CollectTraffic(); !slices.Equal(got, alice(70, 90)) {
				t.Fatalf("billed %+v, want %+v", got, alice(70, 90))
			}
		})
	}
}
