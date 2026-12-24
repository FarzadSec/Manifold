package job

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/op/go-logging"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

const kcpUser = "5f2eb9d6-3a2f-4a55-9812-6ea1e2f7a301"

// startKCPPanel is a panel whose real core serves alice over mKCP, with a download of hers
// running; arrives reports whether anything of it comes within the next three seconds.
func startKCPPanel(t *testing.T) (arrives func() bool) {
	t.Helper()
	bin := os.Getenv("XRAY_E2E_BINARY")
	if bin == "" {
		t.Skip("set XRAY_E2E_BINARY to an xray core to run a client over UDP out of its quota")
	}
	dir := t.TempDir()
	if err := os.Symlink(bin, filepath.Join(dir, xray.GetBinaryName())); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XUI_BIN_FOLDER", dir)
	t.Setenv("XUI_LOG_FOLDER", dir)
	logger.InitLogger(logging.ERROR)
	dbtest.InitDB(t, filepath.Join(dir, "x-ui.db"))
	db := database.GetDB()
	apiPort, port, entry := freeUDPAndTCPPort(t), freeUDPAndTCPPort(t), freeUDPAndTCPPort(t)
	template := fmt.Sprintf(`{"log":{"loglevel":"warning"},"api":{"services":["HandlerService","LoggerService","StatsService","RoutingService"],"tag":"api"},
"inbounds":[{"tag":"api","listen":"127.0.0.1","port":%d,"protocol":"tunnel","settings":{"rewriteAddress":"127.0.0.1"}}],
"outbounds":[{"tag":"direct","protocol":"freedom","settings":{"finalRules":[{"action":"allow"}]}}],
"policy":{"levels":{"0":{"statsUserDownlink":true,"statsUserUplink":true,"statsUserOnline":true}},"system":{"statsInboundDownlink":true,"statsInboundUplink":true}},
"routing":{"rules":[{"type":"field","inboundTag":["api"],"outboundTag":"api"}]},"stats":{}}`, apiPort)
	clients := []model.Client{{Email: "alice", ID: kcpUser, Enable: true, TotalGB: 1 << 40}}
	settings, err := json.Marshal(map[string]any{"clients": clients, "decryption": "none"})
	if err != nil {
		t.Fatal(err)
	}
	const stream = `{"network":"kcp","security":"none"}`
	inbound := &model.Inbound{UserId: 1, Tag: "in-kcp", Enable: true, Port: port, Protocol: model.VLESS, Settings: string(settings), StreamSettings: stream, Sniffing: `{}`}
	for _, row := range []any{&model.Setting{Key: "xrayTemplateConfig", Value: template}, inbound} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := (&service.ClientService{}).SyncInbound(nil, inbound.Id, clients); err != nil {
		t.Fatal(err)
	}
	if err := db.Save(&xray.ClientTraffic{InboundId: inbound.Id, Email: "alice", Enable: true, Total: 1 << 40}).Error; err != nil {
		t.Fatal(err)
	}
	core := &service.XrayService{}
	runtime.SetManager(runtime.NewManager(runtime.LocalDeps{APIPort: core.GetXrayAPIPort, SetNeedRestart: core.SetToNeedRestart}))
	t.Cleanup(func() { runtime.SetManager(nil) })
	if err := core.RestartXray(true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.StopXray() })

	source := endlessSource(t)
	client := fmt.Sprintf(`{"log":{"loglevel":"warning"},"inbounds":[{"listen":"127.0.0.1","port":%d,"protocol":"tunnel","settings":{"network":"tcp","allowedNetwork":"tcp","rewriteAddress":"127.0.0.1","rewritePort":%d}}],
"outbounds":[{"protocol":"vless","sendThrough":"127.0.0.2","settings":{"vnext":[{"address":"127.0.0.1","port":%d,"users":[{"id":%q,"encryption":"none"}]}]},"streamSettings":%s}]}`,
		entry, source, port, kcpUser, stream)
	path := filepath.Join(dir, "client.json")
	if err := os.WriteFile(path, []byte(client), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(context.Background(), bin, "run", "-c", path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	var conn net.Conn
	began := time.Now()
	for conn == nil {
		c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", fmt.Sprint(entry)))
		if err == nil {
			_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
			if _, err = io.ReadFull(c, make([]byte, 20_000)); err == nil {
				conn = c
				break
			}
			_ = c.Close()
		}
		if time.Since(began) > 20*time.Second {
			t.Fatalf("alice's download does not start: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetReadDeadline(time.Time{})
	var received atomic.Int64
	go func() {
		for block := make([]byte, 64*1024); ; {
			n, err := conn.Read(block)
			received.Add(int64(n))
			if err != nil {
				return
			}
		}
	}()
	// mKCP tells a client nothing of a server that is gone; its download only stands still.
	return func() bool {
		time.Sleep(500 * time.Millisecond)
		had := received.Load()
		for began := time.Now(); time.Since(began) < 3*time.Second; time.Sleep(50 * time.Millisecond) {
			if received.Load() > had {
				return true
			}
		}
		return false
	}
}

func freeUDPAndTCPPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// endlessSource sends without end to whoever connects and returns its port.
func endlessSource(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				for block := make([]byte, 10_000); ; time.Sleep(10 * time.Millisecond) {
					if _, err := c.Write(block); err != nil {
						return
					}
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

// The kernel can close no session over UDP. A client past its quota on mKCP was dropped from the
// config and downloaded on for ever: the restart meant to end that found the config unchanged.
func TestRealCoreEndsAUDPClientPastItsQuota(t *testing.T) {
	arrives := startKCPPanel(t)
	job, core := NewXrayTrafficJob(), &service.XrayService{}
	job.Run()
	first := service.XrayProcess()
	if err := database.GetDB().Model(&xray.ClientTraffic{}).Where("email = ?", "alice").Update("total", 1000).Error; err != nil {
		t.Fatal(err)
	}
	poll := func() {
		job.Run()
		core.ApplyPendingRestart()
	}
	began := time.Now()
	for poll(); arrives(); poll() {
		if time.Since(began) > 40*time.Second {
			t.Fatal("alice is past her quota and downloads on")
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("alice was cut %s after her quota was spent", time.Since(began).Round(100*time.Millisecond))
	second := service.XrayProcess()
	if second == first {
		t.Fatal("her download ended without the core being replaced: the test no longer reaches the fallback")
	}
	// One restart is enough: the core is not replaced again for a client the last one had dropped.
	for range 12 {
		poll()
		time.Sleep(time.Second)
	}
	if service.XrayProcess() != second {
		t.Fatal("the core was replaced a second time for the same client")
	}
}

// The admin who switched the setting off chose sessions that run out by themselves over a restart.
func TestRealCoreIsNotReplacedWhereDroppedClientsAreLeftAlone(t *testing.T) {
	arrives := startKCPPanel(t)
	if err := (&service.SettingService{}).SetRestartXrayOnClientDisable(false); err != nil {
		t.Fatal(err)
	}
	job, core := NewXrayTrafficJob(), &service.XrayService{}
	job.Run()
	process := service.XrayProcess()
	if err := database.GetDB().Model(&xray.ClientTraffic{}).Where("email = ?", "alice").Update("total", 1000).Error; err != nil {
		t.Fatal(err)
	}
	for range 12 {
		job.Run()
		core.ApplyPendingRestart()
		time.Sleep(time.Second)
	}
	if !arrives() {
		t.Fatal("alice's session was ended")
	}
	if service.XrayProcess() != process {
		t.Fatal("the core was replaced")
	}
}
