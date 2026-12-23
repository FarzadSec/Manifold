package tunnel

import (
	"os"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/egress"
)

// Unit tests must not write rules into the firewall of the machine they run on; the end-to-end
// tests ask for the real ones.
func TestMain(m *testing.M) {
	if os.Getenv("XUI_TUNNEL_E2E") == "" {
		applyOnward = func(string, string, []egress.Onward) error { return nil }
		countPorts = func(string, []egress.PortForward) error { return nil }
		lookAtRules = func() (egress.Present, bool) { return egress.Present{}, false }
		readFlows = func(bool) ([]egress.Flow, error) { return nil, nil }
		readUse = func(string, string) (egress.Use, bool) { return egress.Use{}, false }
	}
	os.Exit(m.Run())
}

// presentTables is what a look at the host finds when it holds these tables.
func presentTables(t *testing.T, names ...string) egress.Present {
	t.Helper()
	return egress.PresentOf(names...)
}
