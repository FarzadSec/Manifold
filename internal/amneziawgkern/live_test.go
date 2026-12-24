package amneziawgkern

import "testing"

func TestLiveCountersNameTheAccountsOfOneInterface(t *testing.T) {
	c := NewCollector()
	c.Delta("awg1", []PeerStat{{PublicKey: "p", RxBytes: 100, TxBytes: 200}, {PublicKey: "gone", RxBytes: 1}})
	c.Delta("awg10", []PeerStat{{PublicKey: "p", RxBytes: 7, TxBytes: 8}})
	c.SetEmails("awg1", map[string]string{"p": "alice"})
	c.SetEmails("awg10", map[string]string{"p": "bob"})
	got := c.liveCounters(nil, "awg1", "in-1")
	if len(got) != 1 || got[0].Email != "alice" || got[0].Inbound != "in-1" || got[0].Up != 100 || got[0].Down != 200 {
		t.Fatalf("counters = %+v, want alice on awg1 alone with 100 up and 200 down", got)
	}
	if none := c.liveCounters(nil, "awg2", "in-2"); len(none) != 0 {
		t.Fatalf("an interface never read has counters: %+v", none)
	}
}
