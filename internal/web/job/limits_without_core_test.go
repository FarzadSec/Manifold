package job

import (
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// The checks of expiry and quota hung on the core's traffic poll: with Xray stopped, an
// expired account went on using OpenVPN, WireGuard and L2TP.
func TestExpiredClientIsSwitchedOffWhileXrayIsDown(t *testing.T) {
	setupIntegrationDB(t)
	t.Cleanup(service.SetXrayProcessForTest(nil))
	row := xray.ClientTraffic{Email: "expired", Enable: true, ExpiryTime: time.Now().Add(-time.Minute).UnixMilli()}
	if err := database.GetDB().Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	NewXrayTrafficJob().Run()
	var got xray.ClientTraffic
	if err := database.GetDB().Where("email = ?", "expired").First(&got).Error; err != nil {
		t.Fatal(err)
	}
	if got.Enable {
		t.Fatal("the expired account is still switched on")
	}
}
