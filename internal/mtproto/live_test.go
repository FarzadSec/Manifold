package mtproto

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// mtg's bytes_in is what the client sent. The billing baseline must not move with a live reading,
// or the next collection bills the bytes in between to nobody.
func TestLiveCountersLeaveTheBillingBaseline(t *testing.T) {
	pidFile := installFakeMtg(t)
	mgr := &Manager{procs: map[int]*managed{}, swept: true}
	if err := mgr.Ensure(mtgInst(4, SecretEntry{Name: "alice", Secret: "ee01"})); err != nil {
		t.Fatal(err)
	}
	defer mgr.StopAll()
	waitSpawnCount(t, pidFile, 1)
	body := `{"users":{"alice":{"connections":1,"bytes_in":10,"bytes_out":200}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer srv.Close()
	mgr.procs[4].apiPort = serverPort(t, srv)
	mgr.CollectTraffic()

	body = `{"users":{"alice":{"connections":1,"bytes_in":60,"bytes_out":5200}}}`
	got := mgr.LiveCounters()
	if len(got) != 1 || got[0].Up != 60 || got[0].Down != 5200 || got[0].Email != "alice" || got[0].Inbound != mgr.procs[4].tag {
		t.Fatalf("counters = %+v, want alice with 60 up and 5200 down", got)
	}
	if billed, _ := mgr.CollectTraffic(); len(billed) != 1 || billed[0].Up != 50 || billed[0].Down != 5000 {
		t.Fatalf("billing got %+v, want the 50 and 5000 bytes since its last collection", billed)
	}
}
