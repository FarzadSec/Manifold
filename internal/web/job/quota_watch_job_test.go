package job

import (
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

func TestQuotaIsWatchedAcrossEnginesBetweenCollections(t *testing.T) {
	setupIntegrationDB(t)
	const mib = int64(1 << 20)
	for _, row := range []xray.ClientTraffic{
		{Email: "alice", Enable: true, Up: 900 * mib, Total: 1000 * mib},
		{Email: "roomy", Enable: true, Total: 100_000 * mib},
		{Email: "unlimited", Enable: true, Up: 900 * mib},
	} {
		if err := database.GetDB().Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name               string
		openvpn, wireguard map[string]int64
		wantStored         bool
		wantLook           bool
	}{
		{name: "spent over two engines, on neither alone", openvpn: map[string]int64{"alice": 60 * mib}, wireguard: map[string]int64{"alice": 40 * mib}, wantStored: true, wantLook: true},
		{name: "close to the end", openvpn: map[string]int64{"alice": 10 * mib}, wantLook: true},
		{name: "far from it, or without a quota", openvpn: map[string]int64{"roomy": 500 * mib, "unlimited": 500 * mib}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stored, looked := false, false
			j := &QuotaWatchJob{
				unbilled: []func() map[string]int64{
					func() map[string]int64 { return tt.openvpn },
					func() map[string]int64 { return tt.wireguard },
				},
				store: []func(){func() { stored = true }},
				look:  func() { looked = true },
				left:  (&service.InboundService{}).QuotaLeft,
			}
			j.Run()
			if stored != tt.wantStored || looked != tt.wantLook {
				t.Fatalf("stored %v, looked %v; want %v, %v", stored, looked, tt.wantStored, tt.wantLook)
			}
		})
	}
}
