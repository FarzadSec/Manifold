package service

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// startCutTestCore runs a real core with alice and bob on one VLESS inbound and makes it the
// panel's, and a server that sends without end to whoever they connect to.
func startCutTestCore(t *testing.T) (cfg func(clients ...string) *xray.Config, process *xray.Process, port int, source string) {
	t.Helper()
	bin := os.Getenv("XRAY_E2E_BINARY")
	if bin == "" {
		t.Skip("set XRAY_E2E_BINARY to an xray built from go.mod's xray-core")
	}
	if os.Geteuid() != 0 {
		t.Skip("resetting a connection needs CAP_NET_ADMIN")
	}
	setupConflictDB(t)
	binDir := t.TempDir()
	if err := os.Symlink(bin, filepath.Join(binDir, xray.GetBinaryName())); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XUI_BIN_FOLDER", binDir)
	t.Setenv("XUI_LOG_FOLDER", binDir)

	sender, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sender.Close() })
	go func() {
		for {
			conn, err := sender.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				for block := make([]byte, 1000); err == nil; time.Sleep(5 * time.Millisecond) {
					_, err = conn.Write(block)
				}
			}()
		}
	}()

	apiPort := freeLoopbackPort(t)
	port = freeLoopbackPort(t)
	cfg = func(clients ...string) *xray.Config {
		var users []any
		for _, email := range clients {
			users = append(users, map[string]any{"email": email, "id": cutTestID(email).String()})
		}
		return &xray.Config{
			LogConfig: mustJSON(t, map[string]any{"loglevel": "warning"}),
			Stats:     mustJSON(t, map[string]any{}),
			Policy: ensureStatsPolicy(mustJSON(t, map[string]any{
				"levels": map[string]any{"0": map[string]any{"statsUserUplink": true, "statsUserDownlink": true}},
				"system": map[string]any{"statsInboundUplink": true, "statsInboundDownlink": true},
			})),
			API:             ensureAPIServices(mustJSON(t, map[string]any{"tag": "api"})),
			OutboundConfigs: mustJSON(t, []any{map[string]any{"tag": "direct", "protocol": "freedom", "settings": map[string]any{"finalRules": []any{map[string]any{"action": "allow"}}}}}),
			RouterConfig:    mustJSON(t, map[string]any{"rules": []any{map[string]any{"type": "field", "inboundTag": []string{"api"}, "outboundTag": "api"}}}),
			InboundConfigs: []xray.InboundConfig{
				{Listen: mustJSON(t, "127.0.0.1"), Port: apiPort, Protocol: "tunnel", Settings: mustJSON(t, map[string]any{"rewriteAddress": "127.0.0.1"}), Tag: "api"},
				{
					Listen: mustJSON(t, "127.0.0.1"), Port: port, Protocol: "vless", Tag: "in-vless",
					Settings: mustJSON(t, map[string]any{"clients": users, "decryption": "none"}), StreamSettings: mustJSON(t, map[string]any{"network": "tcp"}),
				},
			},
		}
	}
	process = xray.NewTestProcess(cfg("alice", "bob"), filepath.Join(binDir, "config.json"))
	if err := process.Start(); err != nil {
		t.Fatalf("start xray: %v", err)
	}
	t.Cleanup(func() { _ = process.Stop() })
	previous := currentXrayProcess()
	xrayState.replace(process)
	t.Cleanup(func() { xrayState.replace(previous); takeOwedXrayTraffic() })
	waitFor(t, "the core to answer", 15*time.Second, func() bool {
		_, supported, err := (&XrayService{}).GetOnlineUsers()
		return err == nil && supported
	})
	return cfg, process, port, sender.Addr().String()
}

func clientCutsDone() bool {
	clientCuts.Lock()
	defer clientCuts.Unlock()
	return !clientCuts.running
}

func waitFor(t *testing.T, what string, within time.Duration, check func() bool) time.Duration {
	t.Helper()
	began := time.Now()
	for time.Since(began) < within {
		if check() {
			return time.Since(began)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", within, what)
	return 0
}

func cutTestID(email string) uuid.UUID { return uuid.NewSHA1(uuid.NameSpaceDNS, []byte(email)) }

// cutDownload is a VLESS client that reads what the target sends through the core.
type cutDownload struct {
	conn     net.Conn
	received atomic.Int64
	ended    chan struct{}
}

func startDownload(t *testing.T, email, from string, port int, target string) *cutDownload {
	t.Helper()
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}, Timeout: time.Second}
	conn, err := dialer.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	to := netip.MustParseAddrPort(target)
	id, addr := cutTestID(email), to.Addr().As4()
	// Version 0, the user's id, no addons, TCP, the port and an IPv4 address.
	request := slices.Concat([]byte{0}, id[:], []byte{0, 1, byte(to.Port() >> 8), byte(to.Port()), 1}, addr[:], []byte("go"))
	if _, err := io.Copy(conn, bytes.NewReader(request)); err != nil {
		t.Fatal(err)
	}
	d := &cutDownload{conn: conn, ended: make(chan struct{})}
	go func() {
		defer close(d.ended)
		for buffer := make([]byte, 4096); ; {
			n, err := conn.Read(buffer)
			d.received.Add(int64(n))
			if err != nil {
				return
			}
		}
	}()
	return d
}

func (d *cutDownload) over() bool {
	select {
	case <-d.ended:
		return true
	default:
		return false
	}
}

// Catches the restart that cut every V2Ray user each time one client's quota ran out: alice is
// taken out of the config in the middle of a download, and bob must not notice.
func TestDroppedClientIsCutWithoutTouchingTheOthers(t *testing.T) {
	for name, aliceFrom := range map[string]string{"from an address of her own": "127.0.0.5", "through a tunnel on this host": "127.0.0.1"} {
		t.Run(name, func(t *testing.T) {
			cfg, process, port, source := startCutTestCore(t)
			setRestartOnClientDisable(t, true)
			// The queue still looks after the cut; the next core must not be the one it asks.
			t.Cleanup(func() { waitFor(t, "the cut to be over", 20*time.Second, clientCutsDone) })
			alice := startDownload(t, "alice", aliceFrom, port, source)
			bob := startDownload(t, "bob", "127.0.0.6", port, source)
			waitFor(t, "both downloads to run", 5*time.Second, func() bool { return alice.received.Load() > 0 && bob.received.Load() > 0 })
			process.RefreshLocalOnline([]string{"alice", "bob"}, nil, time.Now().UnixMilli(), onlineGracePeriodMs)

			lock.Lock()
			began := time.Now()
			applied, err := (&XrayService{}).tryHotApply(process, cfg("bob"))
			took := time.Since(began)
			lock.Unlock()
			if err != nil || !applied {
				t.Fatalf("tryHotApply = %v, %v: a restart would cut bob too", applied, err)
			}
			t.Logf("applied in %s, cut %s later", took.Round(time.Millisecond), waitFor(t, "alice's download to end", 10*time.Second, alice.over).Round(time.Millisecond))
			had := bob.received.Load()
			waitFor(t, "bob's download to go on", 2*time.Second, func() bool { return bob.received.Load() > had+10_000 })
			if bob.over() {
				t.Fatal("bob was cut with her")
			}
			again := startDownload(t, "alice", aliceFrom, port, source)
			waitFor(t, "alice to be refused", 3*time.Second, again.over)
			if again.received.Load() != 0 {
				t.Fatal("alice is still served")
			}
		})
	}
}

// Catches the traffic since the last poll that was lost each time the core was stopped, and the
// first seconds of the next core that were taken for a baseline.
func TestStoppedCoreStillBillsWhatItCounted(t *testing.T) {
	_, process, port, source := startCutTestCore(t)
	bob := startDownload(t, "bob", "127.0.0.6", port, source)
	waitFor(t, "a hundred kilobytes", 10*time.Second, func() bool { return bob.received.Load() > 100_000 })
	if err := stopCore(process); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the download to end", 3*time.Second, bob.over)
	svc := &XrayService{}
	if !svc.HasXrayTraffic() {
		t.Fatal("nothing left to collect")
	}
	tags, clients, err := svc.GetXrayTraffic()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(clients, func(c *xray.ClientTraffic) bool { return c.Email == "bob" })
	// What crossed while the core was told to stop is not in its counters any more.
	if got := bob.received.Load(); i < 0 || clients[i].Down < got*9/10 || clients[i].Down > got+10_000 {
		t.Fatalf("clients = %+v, want about the %d bytes bob received", clients, got)
	}
	j := slices.IndexFunc(tags, func(tr *xray.Traffic) bool { return tr.Tag == "in-vless" && tr.IsInbound })
	if j < 0 {
		t.Fatal("nothing was billed to the inbound")
	}
	if down := tags[j].Down; down < clients[i].Down*9/10 || down > clients[i].Down*11/10 {
		t.Fatalf("the inbound was billed %d bytes, bob %d", down, clients[i].Down)
	}
	if _, _, err := svc.GetXrayTraffic(); !errors.Is(err, ErrXrayNotRunning) {
		t.Fatalf("a second collection: %v, want nothing twice", err)
	}
}

// Two rows for one client in a batch would each be written over the same stored total.
func TestOwedTrafficIsMergedIntoOneRowEach(t *testing.T) {
	var total xrayTraffic
	total.add([]*xray.Traffic{{IsInbound: true, Tag: "a", Up: 1, Down: 2}}, []*xray.ClientTraffic{{Email: "x", Up: 1, Down: 2}})
	total.add([]*xray.Traffic{{IsInbound: true, Tag: "a", Up: 10, Down: 20}, {IsOutbound: true, Tag: "a", Up: 5}}, []*xray.ClientTraffic{{Email: "x", Up: 10, Down: 20}, {Email: "y", Down: 7}})
	if len(total.tags) != 2 || *total.tags[0] != (xray.Traffic{IsInbound: true, Tag: "a", Up: 11, Down: 22}) || *total.tags[1] != (xray.Traffic{IsOutbound: true, Tag: "a", Up: 5}) {
		t.Fatalf("tags = %+v", total.tags)
	}
	if len(total.clients) != 2 || total.clients[0].Up != 11 || total.clients[0].Down != 22 || total.clients[1].Down != 7 {
		t.Fatalf("clients = %+v", total.clients)
	}
}
