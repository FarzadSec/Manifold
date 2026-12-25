package service

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/egress"
)

// An installation from before the switch has no row for it, and is closed like a new one; the admin's leave
// holds until it is taken back, by the page or by a reset of the settings.
func TestPrivateNetworksFollowTheSetting(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	t.Cleanup(func() { _ = egress.AllowPrivate(false) })
	s := SettingService{}
	lan := func() string {
		t.Helper()
		SyncVpnPrivate()
		text, err := egress.Guard("wg1", "mfwg1", nil)
		if err != nil {
			t.Fatal(err)
		}
		_, after, found := strings.Cut(text, "192.168.0.0/16 } ")
		if !found {
			t.Fatalf("no rule for the LAN in\n%s", text)
		}
		verdict, _, _ := strings.Cut(after, "\n")
		return verdict
	}
	save := func(allow bool) {
		t.Helper()
		all, err := s.GetAllSetting()
		if err != nil {
			t.Fatal(err)
		}
		all.VpnAllowPrivate = allow
		if err := s.UpdateAllSetting(all, SecretClears{}); err != nil {
			t.Fatal(err)
		}
	}
	if got := lan(); got != "drop" {
		t.Fatalf("without a setting the LAN is %q, want drop", got)
	}
	save(true)
	if got := lan(); got != "accept" {
		t.Fatalf("with the admin's leave the LAN is %q, want accept", got)
	}
	save(false)
	if got := lan(); got != "drop" {
		t.Fatalf("with the leave taken back the LAN is %q, want drop", got)
	}
	save(true)
	lan()
	if err := s.ResetSettings(); err != nil {
		t.Fatal(err)
	}
	if got := lan(); got != "drop" {
		t.Fatalf("after a reset the LAN is %q, want drop", got)
	}
}
