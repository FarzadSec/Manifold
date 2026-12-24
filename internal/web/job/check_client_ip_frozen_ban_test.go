package job

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

func banLineCount(t *testing.T, email string) int {
	t.Helper()
	body, err := os.ReadFile(readIpLimitLogPath())
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatalf("read ip-limit.log: %v", err)
	}
	return strings.Count(string(body), "[LIMIT_IP] Email = "+email)
}

// A phone that changes networks leaves connections behind that the core counts for minutes. The
// address they came from used to be banned for half an hour, and with it the phone's way back.
func TestAddressADeviceLeftIsNotBannedAndOneInUseIsBannedOnce(t *testing.T) {
	setupIntegrationDB(t)

	const email = "frozen-ban"
	seedInboundWithClient(t, "inbound-frozen-ban", email, 1)
	now := time.Now().Unix()
	at := func(old, newer int64) []model.ClientIpEntry {
		return []model.ClientIpEntry{{IP: "10.2.0.1", Timestamp: old}, {IP: "192.0.2.7", Timestamp: newer}}
	}
	j := NewCheckClientIpJob()
	var blocked []string
	j.Block = func(_ string, ips []string) error {
		blocked = append(blocked, ips...)
		return nil
	}
	inbound, err := j.getInboundByEmail(email)
	if err != nil {
		t.Fatalf("getInboundByEmail: %v", err)
	}
	row := seedClientIps(t, email, nil)
	for _, scan := range []struct {
		name  string
		live  []model.ClientIpEntry
		lines int
	}{
		{"moved to a new network", at(now-300, now), 0},
		{"the old connections still time out", at(now-300, now+10), 0},
		{"both addresses are in use", at(now+15, now+20), 1},
		{"the banned one's connections time out", at(now+15, now+30), 1},
		{"it is back", at(now+40, now+50), 2},
	} {
		j.enforceIpLimitForTest(t, row, inbound, email, 1, scan.live, true)
		if got := banLineCount(t, email); got != scan.lines || len(blocked) != scan.lines {
			t.Fatalf("%s: %d ban lines, blocked %v, want %d", scan.name, got, blocked, scan.lines)
		}
	}
}

func TestAddressesOfOneDeviceOrOfManyClients(t *testing.T) {
	setupIntegrationDB(t)
	const email = "alice"
	inbound := seedInboundOnlyWithClient(t, "inbound-shared", email, 1)
	now := time.Now().Unix()
	scan := func(t *testing.T, others int, first, second string) (lines int) {
		t.Helper()
		if err := database.GetDB().Where("1 = 1").Delete(&model.InboundClientIps{}).Error; err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(readIpLimitLogPath())
		j := NewCheckClientIpJob()
		turnedUp(j, email, second, now-60)
		observed := map[string]map[string]int64{email: {first: now - 5, second: now}}
		for i := range others {
			observed[fmt.Sprint("other", i)] = map[string]int64{first: now}
		}
		j.sharedIPs = sharedAddresses(observed)
		row := seedClientIps(t, email, nil)
		j.enforceIpLimitForTest(t, row, inbound, email, 1, []model.ClientIpEntry{{IP: first, Timestamp: now - 5}, {IP: second, Timestamp: now}}, true)
		return banLineCount(t, email)
	}
	if got := scan(t, 0, "2001:db8:1:2::5", "2001:db8:1:2:aaaa::9"); got != 0 {
		t.Errorf("%d bans for two addresses of one IPv6 network", got)
	}
	if got := scan(t, 0, "2001:db8:1:2::5", "2001:db8:1:3::5"); got != 1 {
		t.Errorf("%d bans for two IPv6 networks, want 1", got)
	}
	if got := scan(t, 1, "203.0.113.7", "203.0.113.8"); got != 1 {
		t.Errorf("%d bans for an address another client shares, want 1", got)
	}
	if got := scan(t, 2, "203.0.113.7", "203.0.113.8"); got != 0 {
		t.Errorf("%d bans of an address three clients come from: all would be cut off", got)
	}
}

func TestRelaysAndNodesAreNeitherCountedNorBanned(t *testing.T) {
	setupIntegrationDB(t)
	db := database.GetDB()
	for _, row := range []any{
		&model.TunnelEnd{PairId: "p", Name: "relay", Kind: "gre", Role: "client", Settings: `{"remoteAddr":"198.51.100.7","localIp":"10.80.0.2/30","peerIp":"10.80.0.1"}`},
		&model.TunnelRelay{Name: "relay", Url: "https://198.51.100.9:2053/secret/"},
		&model.Node{Name: "node", Address: "198.51.100.11", Port: 2053},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	list := NewCheckClientIpJob().loadAllowlist()
	for ip, want := range map[string]bool{
		"198.51.100.7": true, "198.51.100.9": true, "198.51.100.11": true, "10.80.0.1": true,
		"198.51.100.8": false, "10.80.0.9": false,
	} {
		if got := list.contains(ip); got != want {
			t.Errorf("%s exempt = %v, want %v", ip, got, want)
		}
	}
}
