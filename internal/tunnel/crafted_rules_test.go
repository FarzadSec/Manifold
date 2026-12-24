package tunnel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// After a panel was killed in the middle of a test, BackPack's rules for its pck transport
// stayed on the host, as iptables lists them here, beside those of another tunnel and of the admin.
func TestLeftoverCleanupTakesAwayTheRulesOfCraftedPackets(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tunnel-test")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mfx4.toml"), []byte("[client]\nremote_addr = \"10.231.0.2:61765\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const (
		reset   = `OUTPUT -s 10.231.0.1/32 -d 10.231.0.2/32 -o wan0 -p tcp -m tcp --sport 55680:55807 --dport 61765 --tcp-flags RST RST -m comment --comment backpack-pck-85954b3b-55680:55807 -j DROP`
		untrack = `PREROUTING -s 10.231.0.2/32 -d 10.231.0.1/32 -i wan0 -p tcp -m tcp --sport 61765 --dport 55680:55807 -m comment --comment backpack-pck-85954b3b-55680:55807 -j NOTRACK`
	)
	quoted := `-A PREROUTING -s 10.231.0.2/32 -d 10.231.0.1/32 -i wan0 -p tcp -m tcp --sport 61765 --dport 55680:55807 -m comment --comment "backpack-pck-85954b3b-55680:55807" -j NOTRACK`
	f := &fakeHost{files: map[string]string{}, outputs: map[string]string{
		"iptables -w 5 -t filter -S": "-P INPUT ACCEPT\n-A INPUT -p tcp -m tcp --dport 61765 -m comment --comment admin -j ACCEPT\n-A " + reset +
			"\n-A OUTPUT -d 10.231.0.9/32 -p tcp -m tcp --sport 40000:40127 --dport 8443 --tcp-flags RST RST -m comment --comment backpack-pck-1f2e3d4c-40000:40127 -j DROP",
		"iptables -w 5 -t raw -S": "-P PREROUTING ACCEPT\n" + quoted,
	}}
	useHost(t, f)
	RemoveBenchLeftovers(dir, "/nonexistent/backpack")
	want := []string{"iptables -w 5 -t filter -D " + reset, "iptables -w 5 -t raw -D " + untrack}
	var got []string
	for _, line := range f.runs {
		if strings.Contains(line, " -D ") {
			got = append(got, line)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("took away\n%q\nwant\n%q", got, want)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Error("the test's folder is still there")
	}
}
