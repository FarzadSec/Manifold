package service

import (
	"errors"
	"net/netip"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

// Through a test's reverse tunnel the other server decides what this one dials, and through an
// interface it reaches every service: when this server cannot hold it to the test's port, it starts
// no such end (INFRA-04).
func TestATestEndThatOpensThisServerNeedsTheConfinement(t *testing.T) {
	t.Setenv("XUI_BIN_FOLDER", t.TempDir())
	t.Cleanup(func() { benchConfined.Store(false) })
	c, ok := tunnel.BenchCandidateByKey(tunnel.KindReverse + ":tcpmux")
	if !ok {
		t.Fatal("no reverse candidate")
	}
	slot, err := tunnel.BenchSlotAt(0, 41000, netip.MustParsePrefix("10.79.9.0/24"), netip.MustParsePrefix("fd4d:5454:9::/64"))
	if err != nil {
		t.Fatal(err)
	}
	origin := tunnel.BenchSide{Role: tunnel.RoleClient, Addr4: "192.0.2.1"}
	relay := tunnel.BenchSide{Role: tunnel.RoleServer, Addr4: "192.0.2.2"}
	dialsHere, servesThere, err := tunnel.BuildBenchPair(c, slot, origin, relay, tunnel.NewPairID(), tunnel.NewToken())
	if err != nil {
		t.Fatal(err)
	}

	benchConfined.Store(false)
	if _, err := (osBenchEngine{}).startEnd(dialsHere); !errors.Is(err, tunnel.ErrBenchUnconfined) {
		t.Fatalf("unconfined, the end the other server dials through = %v, want it refused", err)
	}
	if _, err := (osBenchEngine{}).startEnd(servesThere); !errors.Is(err, tunnel.ErrNoBackPack) {
		t.Fatalf("unconfined, an end that opens nothing here = %v, want it started (no BackPack here)", err)
	}
	benchConfined.Store(true)
	if _, err := (osBenchEngine{}).startEnd(dialsHere); !errors.Is(err, tunnel.ErrNoBackPack) {
		t.Fatalf("confined, the end the other server dials through = %v, want it started (no BackPack here)", err)
	}
}
