package service

import (
	"bytes"
	"errors"
	"io"
	"maps"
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

var (
	homeOfAlice = netip.MustParseAddr("203.0.113.7")
	loopbackV4  = netip.MustParseAddr("127.0.0.1")
)

// cutTestHost is a core with one open connection of alice's: recorded is the address the core
// knows it by, invalid when it keeps none, and socket the peer the kernel sees.
type cutTestHost struct {
	recorded, socket netip.Addr
	udp              bool
	closeErr         error
	open             bool
	resets           []string
}

func (h *cutTestHost) addresses(map[string]bool) (map[netip.Addr]bool, bool, error) {
	if !h.open || !h.recorded.IsValid() {
		return map[netip.Addr]bool{}, false, nil
	}
	return map[netip.Addr]bool{h.recorded: true}, true, nil
}

func (h *cutTestHost) moving(map[string]bool) (bool, error) { return h.open, nil }

func (h *cutTestHost) closeConnections(_ map[int]bool, peers map[netip.Addr]bool) (int, error) {
	if h.closeErr != nil {
		return 0, h.closeErr
	}
	if peers == nil {
		h.resets = append(h.resets, "everyone")
	} else {
		var names []string
		for _, p := range slices.SortedFunc(maps.Keys(peers), netip.Addr.Compare) {
			names = append(names, p.String())
		}
		h.resets = append(h.resets, names...)
	}
	if h.udp || peers != nil && !peers[h.socket] {
		return 0, nil
	}
	h.open = false
	return 1, nil
}

func TestCutClientsResetsNoMoreThanItMust(t *testing.T) {
	for name, tc := range map[string]struct {
		host   cutTestHost
		want   bool
		resets []string
	}{
		"connected directly": {
			cutTestHost{recorded: homeOfAlice, socket: homeOfAlice, open: true}, true, []string{"203.0.113.7"},
		},
		"behind a tunnel that ends on this host": {
			cutTestHost{socket: loopbackV4, open: true}, true, []string{"127.0.0.1", "::1"},
		},
		"behind a proxy that passes the address on": {
			cutTestHost{recorded: homeOfAlice, socket: loopbackV4, open: true}, true, []string{"203.0.113.7", "everyone"},
		},
		"gone already": {
			cutTestHost{}, true, []string{"127.0.0.1", "::1"},
		},
		"out of reach": {
			cutTestHost{recorded: homeOfAlice, socket: homeOfAlice, udp: true, open: true}, false, []string{"203.0.113.7", "everyone"},
		},
		"a kernel that resets nothing": {
			cutTestHost{recorded: homeOfAlice, socket: homeOfAlice, open: true, closeErr: errors.ErrUnsupported}, false, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			host := tc.host
			got := cutClients(&host, droppedClients{emails: map[string]bool{"alice": true}, ports: map[int]bool{443: true}})
			if got != tc.want || !slices.Equal(host.resets, tc.resets) {
				t.Fatalf("cutClients = %v after resetting %v, want %v after %v", got, host.resets, tc.want, tc.resets)
			}
			if got && host.open {
				t.Fatal("reported done with the connection still open")
			}
		})
	}
}

// A port that takes UDP too has sessions no reset reaches: treating it as TCP would leave a
// client without quota online for as long as it likes.
func TestPlanCutLeavesPortsThatTakeUDPToARestart(t *testing.T) {
	diff := func(tag string) *xray.HotDiff {
		return &xray.HotDiff{
			RemovedUsers: []xray.UserOp{{Tag: tag, Email: "alice"}, {Tag: "edited", Email: "bob"}},
			AddedUsers:   []xray.UserOp{{Tag: "edited", Email: "bob"}},
		}
	}
	for name, tc := range map[string]struct {
		protocol, stream string
		want             bool
	}{
		"plain TCP":            {"vless", `{"network":"tcp","security":"reality"}`, true},
		"no transport named":   {"trojan", ``, true},
		"WebSocket":            {"vmess", `{"network":"ws"}`, true},
		"XHTTP over HTTP/2":    {"vless", `{"network":"xhttp","tlsSettings":{"alpn":["h2"]}}`, true},
		"XHTTP with HTTP/3":    {"vless", `{"network":"xhttp","tlsSettings":{"alpn":["h3"]}}`, false},
		"mKCP":                 {"vless", `{"network":"kcp"}`, false},
		"Hysteria":             {"hysteria", `{"network":"hysteria"}`, false},
		"Shadowsocks":          {"shadowsocks", `{"network":"tcp"}`, false},
		"a transport to come":  {"vless", `{"network":"carrier-pigeon"}`, false},
		"unreadable transport": {"vless", `{`, false},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := &xray.Config{InboundConfigs: []xray.InboundConfig{
				{Tag: "in-443", Port: 443, Protocol: tc.protocol, StreamSettings: []byte(tc.stream)},
				{Tag: "edited", Port: 8443, Protocol: "vless"},
			}}
			drop, ok := planCut(cfg, diff("in-443"))
			if ok != tc.want {
				t.Fatalf("planCut = %v, want %v", ok, tc.want)
			}
			if ok && (!maps.Equal(drop.ports, map[int]bool{443: true}) || !maps.Equal(drop.emails, map[string]bool{"alice": true})) {
				t.Fatalf("plan = %+v, want alice on 443: bob was only edited", drop)
			}
		})
	}
}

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

// download is a VLESS client that reads what the target sends through the core.
type download struct {
	conn     net.Conn
	received atomic.Int64
	ended    chan struct{}
}

func startDownload(t *testing.T, email, from string, port int, target string) *download {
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
	d := &download{conn: conn, ended: make(chan struct{})}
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

func (d *download) over() bool {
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
			t.Logf("applied in %s", took.Round(time.Millisecond))
			waitFor(t, "alice's download to end", time.Second, alice.over)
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
