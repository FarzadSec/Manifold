package service

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

func TestRestartXrayRespectsManualStop(t *testing.T) {
	setupSettingTestDB(t)
	if err := (&SettingService{}).saveSetting("xrayTemplateConfig", "{ not valid json"); err != nil {
		t.Fatalf("seed template: %v", err)
	}
	t.Cleanup(func() { isManuallyStopped.Store(false) })

	isManuallyStopped.Store(true)
	_ = (&XrayService{}).RestartXray(false)

	if !isManuallyStopped.Load() {
		t.Fatal("a non-forced restart cleared a deliberate manual stop and would revive xray")
	}
}

func TestApplyPendingRestartReArmsFlagOnFailure(t *testing.T) {
	setupSettingTestDB(t)
	if err := (&SettingService{}).saveSetting("xrayTemplateConfig", "{ not valid json"); err != nil {
		t.Fatalf("seed template: %v", err)
	}
	t.Cleanup(func() {
		isManuallyStopped.Store(false)
		isNeedXrayRestart.Store(false)
	})
	isManuallyStopped.Store(false)

	svc := &XrayService{}
	svc.SetToNeedRestart()
	svc.ApplyPendingRestart()

	if !isNeedXrayRestart.Load() {
		t.Fatal("a failed restart must re-arm the need-restart flag so the pending config change is retried")
	}
}

// A config the core will not load never stops the core that serves: the restart asks the
// binary first and keeps the running one when it refuses (P5-06).
func TestRestartKeepsTheRunningCoreWhenTheNewConfigDoesNotLoad(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("the fake cores are shell scripts")
	}
	dbDir := t.TempDir()
	t.Setenv("XUI_DB_FOLDER", dbDir)
	dbtest.InitDB(t, filepath.Join(dbDir, "x-ui.db"))
	binFolder := t.TempDir()
	t.Setenv("XUI_BIN_FOLDER", binFolder)
	t.Setenv("XUI_LOG_FOLDER", t.TempDir())
	binary := filepath.Join(binFolder, xray.GetBinaryName())
	if err := os.WriteFile(binary, []byte(fakeXrayCore("26.6.27", true)), 0o755); err != nil {
		t.Fatal(err)
	}
	running := startFakeCore(t)
	if err := os.WriteFile(binary, []byte(fakeXrayCore("26.6.27", false)), 0o755); err != nil {
		t.Fatal(err)
	}

	err := (&XrayService{}).RestartXray(true)
	if err == nil || !strings.Contains(err.Error(), "fake core refuses this config") {
		t.Fatalf("restart = %v, want the core's refusal", err)
	}
	if XrayProcess() != running || !running.IsRunning() {
		t.Fatal("the running core was stopped for a config that does not load")
	}
}
