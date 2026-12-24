package l2tp

import "testing"

// What the ppp interface received is the user's upload. The interface keeps its totals, so two
// sessions of one account count side by side and a dead one not at all.
func TestLiveCountersReadThePPPInterfaces(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "Alice", Password: "clientPass"})
	m := &Manager{servers: map[int]*running{9: {ctl: ctl, inst: Instance{Id: 9, Tag: "l2tp-in"}}}}
	for pid, ifname := range map[int]string{100: "ppp0", 101: "ppp1", 102: "ppp2"} {
		answerTo(t, socket, login("alice"))
		hook(t, socket, "up", "alice", pid, ifname, nil)
	}
	host.set("ppp0", 300, 8000)
	host.set("ppp1", 5, 60)
	host.set("ppp2", 1, 1)
	host.mu.Lock()
	host.dead[102] = true
	host.mu.Unlock()

	byKey := map[string][2]int64{}
	for _, c := range m.LiveCounters() {
		if c.Email != "Alice" || c.Inbound != "l2tp-in" || c.At.IsZero() {
			t.Fatalf("counter = %+v, want the account's name as the panel writes it", c)
		}
		byKey[c.Key] = [2]int64{c.Up, c.Down}
	}
	want := map[string][2]int64{ctl.sessionSeat(100).ID: {300, 8000}, ctl.sessionSeat(101).ID: {5, 60}}
	if len(byKey) != 2 || byKey[ctl.sessionSeat(100).ID] != want[ctl.sessionSeat(100).ID] || byKey[ctl.sessionSeat(101).ID] != want[ctl.sessionSeat(101).ID] {
		t.Fatalf("counters = %v, want %v", byKey, want)
	}
	if billed, _ := ctl.drain(); billed["Alice"] != (usage{up: 305, down: 8060}) {
		t.Fatalf("billing got %+v after the counters were read", billed)
	}
}
