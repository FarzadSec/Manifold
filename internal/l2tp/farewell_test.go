package l2tp

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// withSession starts a server whose one session, alice's, is served by the pppd 77 of a fake
// host: its interface stands at 500 bytes up and 900 down, nothing of it collected so far.
func withSession(t *testing.T) (*Manager, *fakeWorld, *fakeHost, Instance) {
	t.Helper()
	m, w := testManager(t)
	inst := testInstance(User{Name: "alice", Password: "clientPass"})
	if err := m.Ensure(inst); err != nil {
		t.Fatal(err)
	}
	host := &fakeHost{counters: map[string][2]int64{"ppp3": {500, 900}}, dead: map[int]bool{}}
	ctl := m.servers[inst.Id].ctl
	socket := filesIn(m.baseDir, inst.Id).socket
	ctl.mu.Lock()
	ctl.counters = func(ifname string) (int64, int64, bool) {
		host.mu.Lock()
		defer host.mu.Unlock()
		c, ok := host.counters[ifname]
		return c[0], c[1], ok
	}
	ctl.alive = func(pid int) bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return !host.dead[pid]
	}
	// A pppd told to stop closes its link, whose script reports the totals, and is gone.
	ctl.kill = func(pid int) {
		host.mu.Lock()
		host.killed = append(host.killed, pid)
		delete(host.counters, "ppp3")
		host.mu.Unlock()
		go func() {
			time.Sleep(50 * time.Millisecond)
			RunHook("down", socket, []string{"ppp3", "10.9.0.2", "203.0.113.9"}, func(key string) string {
				return map[string]string{"PEERNAME": "alice", "PPPD_PID": "77", "BYTES_RCVD": "650", "BYTES_SENT": "1000"}[key]
			})
			host.mu.Lock()
			host.dead[pid] = true
			host.mu.Unlock()
		}()
	}
	ctl.mu.Unlock()
	hook(t, socket, "up", "alice", 77, "ppp3", nil)
	w.taken()
	return m, w, host, inst
}

func billedOnce(t *testing.T, m *Manager) {
	t.Helper()
	got, _ := m.CollectTraffic()
	want := []Traffic{{Tag: "inbound-1701", Email: "alice", Up: 650, Down: 1000}}
	if !slices.Equal(got, want) {
		t.Fatalf("billed %+v, want %+v", got, want)
	}
	if again, _ := m.CollectTraffic(); len(again) != 0 {
		t.Fatalf("billed %+v a second time", again)
	}
}

// Catches what a session used since the last collection being lost with the server, and a pppd
// that xl2tpd left behind going on without anyone billing it.
func TestStoppedServerBillsAndEndsItsSessions(t *testing.T) {
	stops := map[string]func(m *Manager, inst Instance){
		"the panel shuts down":   func(m *Manager, _ Instance) { m.StopAll() },
		"the inbound is removed": func(m *Manager, inst Instance) { m.Remove(inst.Id) },
		"a setting needs a restart": func(m *Manager, inst Instance) {
			inst.MTU = 1300
			if err := m.Ensure(inst); err != nil {
				t.Errorf("Ensure: %v", err)
			}
		},
	}
	for name, stop := range stops {
		t.Run(name, func(t *testing.T) {
			m, _, host, inst := withSession(t)
			stop(m, inst)
			if got := host.killedPIDs(); !slices.Equal(got, []int{77}) {
				t.Fatalf("pppd processes ended: %v, want 77", got)
			}
			billedOnce(t, m)
		})
	}
}

func TestCrashedServerComesBackAtOnce(t *testing.T) {
	m, w, host, inst := withSession(t)
	w.daemons[0].exit()
	deadline := time.Now().Add(3 * time.Second)
	for !m.HasRunning() || len(w.started()) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("no new xl2tpd three seconds after the first one died")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := host.killedPIDs(); !slices.Equal(got, []int{77}) {
		t.Fatalf("pppd processes ended: %v, want 77", got)
	}
	billedOnce(t, m)
	if f := m.Failures(); len(f) != 1 || f[0].InboundID != inst.Id || !strings.Contains(f[0].Reason, "xl2tpd stopped by itself") {
		t.Fatalf("failures = %+v, want the crash", f)
	}
}

// strongSwan that does not answer costs up to twenty seconds an attempt, with the engine locked.
func TestServerThatCannotStartIsLeftAloneForAWhile(t *testing.T) {
	m, w := testManager(t)
	w.loadErr = errors.New("l2tp: strongSwan did not take the IPsec configuration")
	for range 6 {
		m.Reconcile([]Instance{testInstance()})
	}
	attempts := 0
	for _, e := range w.taken() {
		if strings.HasPrefix(e, "nat ") {
			attempts++
		}
	}
	if attempts != 2 {
		t.Fatalf("%d attempts in six ticks, want one and one retry", attempts)
	}
	if f := m.Failures(); len(f) != 1 || !strings.Contains(f[0].Reason, "strongSwan did not take") {
		t.Fatalf("failures = %+v, want strongSwan's", f)
	}
	w.loadErr = nil
	if err := m.Ensure(testInstance()); err != nil {
		t.Fatalf("Ensure once strongSwan answers: %v", err)
	}
	m.Reconcile(nil)
	if f := m.Failures(); len(f) != 0 {
		t.Fatalf("an inbound nobody wants is still reported: %+v", f)
	}
}
