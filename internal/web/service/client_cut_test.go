package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

func cutConfig(t *testing.T, ports map[int][]string) *xray.Config {
	t.Helper()
	config := &xray.Config{}
	for port, emails := range ports {
		clients := []map[string]string{}
		for _, email := range emails {
			clients = append(clients, map[string]string{"email": email})
		}
		settings, _ := json.Marshal(map[string]any{"clients": clients})
		config.InboundConfigs = append(config.InboundConfigs, xray.InboundConfig{Port: port, Tag: fmt.Sprint("in-", port), Settings: settings})
	}
	return config
}

func onlineAt(users map[string]string) []xray.OnlineUser {
	var out []xray.OnlineUser
	for email, ip := range users {
		out = append(out, xray.OnlineUser{Email: email, IPs: []xray.OnlineIP{{IP: ip}}})
	}
	return out
}

// fakeCore answers what a cut asks: who is online before and after it, and whose bytes moved.
type fakeCore struct {
	before, after map[string]string
	moved         []string
	served        map[string][]string
	closed        []string
	// looked runs whenever the cut takes time to see what is left.
	looked  func()
	failing bool
	// behind is the tunnel or proxy whose address the kernel sees instead of alice's own.
	behind netip.Addr
}

// reach ends alice's session when the connections closed were those that carry it.
func (f *fakeCore) reach(from []netip.Addr) {
	if f.behind.IsValid() && slices.Contains(from, f.behind) {
		f.after, f.moved = nil, nil
	}
}

func (f *fakeCore) cutter() *clientCutter {
	looks := 0
	return &clientCutter{
		online: func() ([]xray.OnlineUser, bool, error) {
			if f.failing {
				return nil, false, errors.New("no answer")
			}
			if looks++; looks == 1 {
				return onlineAt(f.before), true, nil
			}
			return onlineAt(f.after), true, nil
		},
		served: func([]string) (map[string][]string, error) { return f.served, nil },
		traffic: func() ([]*xray.ClientTraffic, error) {
			var out []*xray.ClientTraffic
			for _, email := range f.moved {
				out = append(out, &xray.ClientTraffic{Email: email, Down: 1})
			}
			return out, nil
		},
		closed: func(listeners []netip.AddrPort, from []netip.Addr) error {
			slices.SortFunc(listeners, netip.AddrPort.Compare)
			if len(listeners) > 0 && len(from) > 0 {
				f.closed = append(f.closed, fmt.Sprint(from, " to ", listeners))
				f.reach(from)
			}
			return nil
		},
		closedAll: func(listeners []netip.AddrPort) error {
			slices.SortFunc(listeners, netip.AddrPort.Compare)
			f.closed = append(f.closed, fmt.Sprint("everyone on ", listeners))
			f.reach([]netip.Addr{f.behind})
			return nil
		},
		pause: func(time.Duration) {
			if f.looked != nil {
				f.looked()
			}
		},
	}
}

func TestCutClosesOnlyTheClientsOwnConnections(t *testing.T) {
	config := cutConfig(t, map[int][]string{443: {"alice", "bob"}, 8443: {"alice"}, 2053: {"bob"}})
	tests := []struct {
		name       string
		core       fakeCore
		wantClosed []string
		wantLeft   []string
	}{
		{
			name:       "a connected client",
			core:       fakeCore{before: map[string]string{"alice": "203.0.113.5", "bob": "203.0.113.6"}, after: map[string]string{"bob": "203.0.113.6"}, moved: []string{"bob"}},
			wantClosed: []string{"[203.0.113.5] to [0.0.0.0:443 0.0.0.0:8443]"},
		},
		{
			name:       "a client whose connections the kernel could not close",
			core:       fakeCore{before: map[string]string{"alice": "[2001:db8::5]"}, after: map[string]string{"alice": "[2001:db8::5]"}},
			wantClosed: []string{"[2001:db8::5] to [0.0.0.0:443 0.0.0.0:8443]", "[127.0.0.1 ::1] to [0.0.0.0:443 0.0.0.0:8443]", "everyone on [0.0.0.0:443 0.0.0.0:8443]"},
			wantLeft:   []string{"alice"},
		},
		{
			name:       "a client that comes over loopback, which the core counts nowhere",
			core:       fakeCore{moved: []string{"alice"}, behind: netip.MustParseAddr("127.0.0.1")},
			wantClosed: []string{"[127.0.0.1 ::1] to [0.0.0.0:443 0.0.0.0:8443]"},
		},
		{
			name:       "a client whose address a proxy elsewhere passes on",
			core:       fakeCore{before: map[string]string{"alice": "203.0.113.5"}, after: map[string]string{"alice": "203.0.113.5"}, behind: netip.MustParseAddr("198.51.100.1")},
			wantClosed: []string{"[203.0.113.5] to [0.0.0.0:443 0.0.0.0:8443]", "[127.0.0.1 ::1] to [0.0.0.0:443 0.0.0.0:8443]", "everyone on [0.0.0.0:443 0.0.0.0:8443]"},
		},
		{
			name: "a client that is gone already",
			core: fakeCore{},
		},
		{
			name:       "a client taken off one of its inbounds",
			core:       fakeCore{before: map[string]string{"alice": "203.0.113.5"}, after: map[string]string{"alice": "203.0.113.5"}, served: map[string][]string{"alice": {"in-443"}}},
			wantClosed: []string{"[203.0.113.5] to [0.0.0.0:8443]"},
		},
		{name: "a core that does not answer", core: fakeCore{failing: true}, wantLeft: []string{"alice"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			left := tt.core.cutter().cut(map[string][]*xray.Config{"alice": {config}})
			if !slices.Equal(left, tt.wantLeft) || !slices.Equal(tt.core.closed, tt.wantClosed) {
				t.Fatalf("closed %v, left %v; want %v and %v", tt.core.closed, left, tt.wantClosed, tt.wantLeft)
			}
		})
	}
}

// cutInbound serves its clients on 443 the way one of the usual pairs on that port does.
func cutInbound(tag, listen, protocol, stream string, emails ...string) xray.InboundConfig {
	clients, _ := json.Marshal(map[string]any{"network": "tcp,udp", "clients": []map[string]string{}})
	if len(emails) > 0 {
		var list []map[string]string
		for _, email := range emails {
			list = append(list, map[string]string{"email": email})
		}
		clients, _ = json.Marshal(map[string]any{"network": "tcp,udp", "clients": list})
	}
	address, _ := json.Marshal(listen)
	port := 443
	if strings.HasPrefix(listen, "/") {
		port = 0
	}
	return xray.InboundConfig{Tag: tag, Listen: address, Port: port, Protocol: protocol, StreamSettings: []byte(stream), Settings: clients}
}

// TCP 443 for REALITY and UDP 443 for Hysteria 2 is the usual pair. One Hysteria client that ran
// out reset every TCP user on 443, and was connected still.
func TestCutLeavesTheOtherTransportsUsersAlone(t *testing.T) {
	const tcp, hysteria, kcp, h3 = `{"network":"tcp"}`, `{"network":"hysteria"}`, `{"network":"kcp"}`, `{"network":"xhttp","security":"tls","tlsSettings":{"alpn":["h3"]}}`
	here, home := map[string]string{"alice": "203.0.113.5"}, netip.MustParseAddr("127.0.0.1")
	reality := cutInbound("reality", "", "vless", tcp, "bob")
	tests := []struct {
		name       string
		inbounds   []xray.InboundConfig
		core       fakeCore
		wantClosed []string
		wantLeft   []string
	}{
		{
			name: "Hysteria 2", inbounds: []xray.InboundConfig{reality, cutInbound("hy2", "", "hysteria", hysteria, "alice")},
			core: fakeCore{before: here, after: here}, wantLeft: []string{"alice"},
		},
		{
			name: "mKCP", inbounds: []xray.InboundConfig{reality, cutInbound("kcp", "", "vless", kcp, "alice")},
			core: fakeCore{before: here, after: here}, wantLeft: []string{"alice"},
		},
		{
			name: "XHTTP over HTTP/3", inbounds: []xray.InboundConfig{reality, cutInbound("h3", "", "vless", h3, "alice")},
			core: fakeCore{before: here, after: here}, wantLeft: []string{"alice"},
		},
		{
			name: "a unix socket behind a web server", inbounds: []xray.InboundConfig{reality, cutInbound("sock", "/run/xray.sock,0666", "vless", tcp, "alice")},
			core: fakeCore{moved: []string{"alice"}}, wantLeft: []string{"alice"},
		},
		{
			name: "Hysteria 2 that ended by itself", inbounds: []xray.InboundConfig{reality, cutInbound("hy2", "", "hysteria", hysteria, "alice")},
			core: fakeCore{before: here},
		},
		{
			name: "Shadowsocks over TCP and UDP", inbounds: []xray.InboundConfig{cutInbound("ss", "", "shadowsocks", tcp, "alice", "bob")},
			core:       fakeCore{before: here, after: here},
			wantClosed: []string{"[203.0.113.5] to [0.0.0.0:443]"}, wantLeft: []string{"alice"},
		},
		{
			name: "REALITY and Hysteria 2 on one subscription", inbounds: []xray.InboundConfig{cutInbound("reality", "", "vless", tcp, "alice", "bob"), cutInbound("hy2", "", "hysteria", hysteria, "alice")},
			core:       fakeCore{before: here, after: here},
			wantClosed: []string{"[203.0.113.5] to [0.0.0.0:443]"}, wantLeft: []string{"alice"},
		},
		{
			name: "both, and connected through a tunnel that ends here", inbounds: []xray.InboundConfig{cutInbound("reality", "", "vless", tcp, "alice", "bob"), cutInbound("hy2", "", "hysteria", hysteria, "alice")},
			core:       fakeCore{moved: []string{"alice"}, behind: home},
			wantClosed: []string{"[127.0.0.1 ::1] to [0.0.0.0:443]"},
		},
		{
			name: "one of two inbounds on two addresses", inbounds: []xray.InboundConfig{cutInbound("one", "192.0.2.1", "vless", tcp, "alice"), cutInbound("two", "192.0.2.2", "vless", tcp, "bob")},
			core:       fakeCore{before: here, after: here, behind: netip.MustParseAddr("198.51.100.1")},
			wantClosed: []string{"[203.0.113.5] to [192.0.2.1:443]", "[127.0.0.1 ::1] to [192.0.2.1:443]", "everyone on [192.0.2.1:443]"},
		},
		{
			name: "taken off mKCP and served over REALITY", inbounds: []xray.InboundConfig{cutInbound("reality", "", "vless", tcp, "alice", "bob"), cutInbound("kcp", "", "vless", kcp, "alice")},
			core: fakeCore{before: here, after: here, served: map[string][]string{"alice": {"reality"}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			left := tt.core.cutter().cut(map[string][]*xray.Config{"alice": {{InboundConfigs: tt.inbounds}}})
			if !slices.Equal(left, tt.wantLeft) || !slices.Equal(tt.core.closed, tt.wantClosed) {
				t.Fatalf("closed %q, left %q; want %q and %q", tt.core.closed, left, tt.wantClosed, tt.wantLeft)
			}
		})
	}
}

// The cut takes seconds to see what is left. A client renewed meanwhile is connected by right, and
// each further step costs everybody on its port, the last one everybody on the server.
func TestCutStopsForAClientThatIsServedAgain(t *testing.T) {
	config := cutConfig(t, map[int][]string{443: {"alice", "bob"}})
	for renewedAt, wantClosed := range map[int][]string{
		1: {"[203.0.113.5] to [0.0.0.0:443]"},
		3: {"[203.0.113.5] to [0.0.0.0:443]", "[127.0.0.1 ::1] to [0.0.0.0:443]"},
		5: {"[203.0.113.5] to [0.0.0.0:443]", "[127.0.0.1 ::1] to [0.0.0.0:443]", "everyone on [0.0.0.0:443]"},
	} {
		online := map[string]string{"alice": "203.0.113.5"}
		core := &fakeCore{before: online, after: online}
		looks := 0
		core.looked = func() {
			if looks++; looks == renewedAt {
				core.served = map[string][]string{"alice": {"in-443"}}
			}
		}
		if left := core.cutter().cut(map[string][]*xray.Config{"alice": {config}}); len(left) != 0 || !slices.Equal(core.closed, wantClosed) {
			t.Errorf("renewed during look %d: closed %q, left %q; want %q and nobody", renewedAt, core.closed, left, wantClosed)
		}
	}
}

func TestServingInboundsLeavesOutWhatIsSwitchedOff(t *testing.T) {
	setupConflictDB(t)
	db := database.GetDB()
	inbound := func(port int, enable bool) int {
		ib := model.Inbound{Port: port, Tag: fmt.Sprint("in-", port), Protocol: model.VLESS, Enable: true}
		if err := db.Create(&ib).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&ib).Update("enable", enable).Error; err != nil {
			t.Fatal(err)
		}
		return ib.Id
	}
	on, off := inbound(443, true), inbound(8443, false)
	// Being served by an engine beside the core says nothing of the sessions the core has.
	openvpn := inbound(1194, true)
	if err := db.Model(&model.Inbound{}).Where("id = ?", openvpn).Update("protocol", model.OpenVPN).Error; err != nil {
		t.Fatal(err)
	}
	for email, enabled := range map[string][2]bool{"alice": {true, true}, "disabled": {false, true}, "spent": {true, false}} {
		client := model.ClientRecord{Email: email}
		db.Create(&client)
		db.Model(&client).Update("enable", enabled[0])
		traffic := xray.ClientTraffic{Email: email}
		db.Create(&traffic)
		db.Model(&traffic).Update("enable", enabled[1])
		for _, id := range []int{on, off, openvpn} {
			if err := db.Create(&model.ClientInbound{ClientId: client.Id, InboundId: id}).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := servingInbounds([]string{"alice", "disabled", "spent"})
	if want := []servingInbound{{Email: "alice", Tag: "in-443", Id: on, Port: 443}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("serving = %+v, %v; want %+v", got, err, want)
	}
}

// Both ends of a real core: the client whose credential went loses its download while another
// client's, on the same inbound, goes on in the same process.
func TestRealCoreClientIsCutWithoutARestart(t *testing.T) {
	bin := os.Getenv("XRAY_E2E_BINARY")
	if bin == "" {
		t.Skip("set XRAY_E2E_BINARY to an xray core to cut a client's sessions in it")
	}
	setupConflictDB(t)
	binDir := t.TempDir()
	if err := os.Symlink(bin, filepath.Join(binDir, xray.GetBinaryName())); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XUI_BIN_FOLDER", binDir)
	apiPort, port := freeLoopbackPort(t), freeLoopbackPort(t)
	account := func(email string) map[string]any {
		return map[string]any{"password": "pw-" + email, "email": email, "level": 0}
	}
	config := &xray.Config{
		LogConfig:       mustJSON(t, map[string]any{"loglevel": "warning"}),
		RouterConfig:    mustJSON(t, map[string]any{"rules": []any{map[string]any{"type": "field", "inboundTag": []string{"api"}, "outboundTag": "api"}}}),
		OutboundConfigs: mustJSON(t, []any{map[string]any{"tag": "direct", "protocol": "freedom", "settings": map[string]any{"finalRules": []any{map[string]any{"action": "allow"}}}}}),
		Policy:          mustJSON(t, map[string]any{"levels": map[string]any{"0": map[string]any{"statsUserUplink": true, "statsUserDownlink": true, "statsUserOnline": true}}}),
		Stats:           mustJSON(t, map[string]any{}),
		API:             mustJSON(t, map[string]any{"tag": "api", "services": []string{"HandlerService", "StatsService"}}),
		InboundConfigs: []xray.InboundConfig{
			{Listen: mustJSON(t, "127.0.0.1"), Port: apiPort, Protocol: "tunnel", Tag: "api", Settings: mustJSON(t, map[string]any{"rewriteAddress": "127.0.0.1"})},
			{Listen: mustJSON(t, "0.0.0.0"), Port: port, Protocol: "trojan", Tag: "in", Settings: mustJSON(t, map[string]any{"clients": []any{account("alice"), account("bob")}})},
		},
	}
	process := xray.NewTestProcess(config, filepath.Join(binDir, "config.json"))
	if err := process.Start(); err != nil {
		t.Fatalf("start xray: %v", err)
	}
	t.Cleanup(func() { _ = process.Stop() })
	t.Cleanup(SetXrayProcessForTest(process))

	source := startSpeedSource(t, 0)
	// Each from an address of its own: the core leaves 127.0.0.1 out of its count.
	alice, bob := trojanDownload(t, port, "127.0.0.2", "pw-alice", source), trojanDownload(t, port, "127.0.0.3", "pw-bob", source)
	service := &XrayService{}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		if users, ok, err := service.GetOnlineUsers(); err == nil && ok && len(users) == 2 {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("online users = %+v, %v, %v", users, ok, err)
		}
	}

	api := xray.XrayAPI{}
	if err := api.Init(apiPort); err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	if err := api.RemoveUser("in", "alice"); err != nil {
		t.Fatal(err)
	}
	if !alice.moves(t) {
		t.Fatal("the session ended with the credential: nothing is left to cut")
	}
	if left := newClientCutter().cut(map[string][]*xray.Config{"alice": {config}}); len(left) != 0 {
		t.Fatalf("still connected: %v", left)
	}
	if alice.moves(t) {
		t.Fatal("alice's download goes on after the cut")
	}
	if !bob.moves(t) {
		t.Fatal("bob's download was cut with alice's")
	}

	if err := api.DelInbound("in"); err != nil {
		t.Fatal(err)
	}
	if !bob.moves(t) {
		t.Fatal("the core ended the sessions of the inbound it dropped: nothing is left to end")
	}
	endInboundSessions(&model.Inbound{Tag: "in", Port: port, Listen: "192.0.2.1"})
	if !bob.moves(t) {
		t.Fatal("bob's download was cut with those of an inbound on another address")
	}
	endInboundSessions(&model.Inbound{Tag: "in", Port: port, Listen: "0.0.0.0"})
	if bob.moves(t) {
		t.Fatal("bob's download goes on after its inbound was dropped")
	}
}

type download struct{ conn net.Conn }

// moves reports whether anything arrives, past what was already on its way.
func (d download) moves(t *testing.T) bool {
	t.Helper()
	buffer := make([]byte, 256*1024)
	_ = d.conn.SetReadDeadline(time.Now().Add(time.Second))
	var got int
	for {
		n, err := d.conn.Read(buffer)
		got += n
		if err != nil {
			var timeout net.Error
			return errors.As(err, &timeout) && timeout.Timeout() && got > 0
		}
	}
}

func trojanDownload(t *testing.T, port int, from, password, target string) download {
	t.Helper()
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}, Timeout: 5 * time.Second}
	var conn net.Conn
	var err error
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if conn, err = dialer.DialContext(context.Background(), "tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = conn.Close() })
	at := netip.MustParseAddrPort(target)
	address := at.Addr().As4()
	request := []byte(fmt.Sprintf("%x\r\n\x01\x01", sha256.Sum224([]byte(password))))
	request = append(request, address[:]...)
	request = append(request, byte(at.Port()>>8), byte(at.Port()))
	if _, err := conn.Write(append(request, "\r\nhello"...)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, make([]byte, 1024)); err != nil {
		t.Fatalf("no download from %s: %v", from, err)
	}
	return download{conn}
}

// quotaSpender is a client on a VLESS inbound whose core counts it as connected, with one byte
// of its quota left, and a local runtime that takes the core's calls.
func quotaSpender(t *testing.T) string {
	t.Helper()
	setupConflictDB(t)
	mgr := runtime.NewManager(runtime.LocalDeps{APIPort: func() int { return 0 }})
	mgr.SetLocalRuntimeOverride(&fakeNodeRuntime{})
	runtime.SetManager(mgr)
	t.Cleanup(func() { runtime.SetManager(nil) })
	seedInboundConflict(t, "vless-shared", "", 46321, model.VLESS, `{"network":"tcp"}`, `{"clients":[{"email":"shared","enable":true}]}`)
	ib := loadInboundByTag(t, "vless-shared")
	clients, err := (&InboundService{}).GetClients(ib)
	if err != nil {
		t.Fatal(err)
	}
	if err := (&ClientService{}).SyncInbound(nil, ib.Id, clients); err != nil {
		t.Fatal(err)
	}
	seedClientTraffic(t, ib.Id, "shared", true)
	if err := database.GetDB().Model(&xray.ClientTraffic{}).Where("email = ?", "shared").
		Updates(map[string]any{"up": 99, "total": 100}).Error; err != nil {
		t.Fatal(err)
	}
	process := useOnlineTestProcess(t)
	process.SetOnlineAPISupport(xray.OnlineAPISupported)
	process.RefreshLocalOnline([]string{"shared"}, nil, time.Now().UnixMilli(), onlineGracePeriodMs)
	return "shared"
}

// A plan is one quota over every protocol. Spent on OpenVPN or WireGuard, it used to leave the
// client's open V2Ray connections running for as long as they lasted.
func TestQuotaSpentOnAnotherEngineEndsTheCoresSessionsToo(t *testing.T) {
	email := quotaSpender(t)
	holdClientCuts(t)
	needRestart, disabled, err := (&InboundService{}).AddTraffic(nil, []*xray.ClientTraffic{{Email: email, Down: 1}})
	if err != nil || !disabled || needRestart {
		t.Fatalf("AddTraffic: restart %v, disabled %v, %v", needRestart, disabled, err)
	}
	clientCuts.Lock()
	defer clientCuts.Unlock()
	if _, asked := clientCuts.waiting[email]; !asked {
		t.Fatalf("clients to cut = %v, want %s", clientCuts.waiting, email)
	}
}

type countingRestartRuntime struct {
	fakeNodeRuntime
	restarts chan struct{}
	ends     bool
}

func (c *countingRestartRuntime) RestartXray(context.Context) error {
	c.restarts <- struct{}{}
	return nil
}

func (c *countingRestartRuntime) EndsDroppedClients() bool { return c.ends }

// Every client of a node that ran out, on whatever protocol and connected or not, used to
// restart that node's core and drop all of its users.
func TestNodeCoreIsRestartedOnlyForAClientItServes(t *testing.T) {
	tests := []struct {
		name     string
		protocol model.Protocol
		online   []string
		ends     bool
		want     int
	}{
		{name: "connected to the core of an older node", protocol: model.VLESS, online: []string{"spent"}, want: 1},
		{name: "not connected", protocol: model.VLESS, online: []string{"other"}},
		{name: "on WireGuard", protocol: model.WireGuard, online: []string{"spent"}},
		{name: "on a node that ends the sessions itself", protocol: model.VLESS, online: []string{"spent"}, ends: true},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupConflictDB(t)
			setRestartOnClientDisable(t, true)
			nodeID, _ := setupNodeRuntime(t)
			node := &countingRestartRuntime{restarts: make(chan struct{}, 4), ends: tt.ends}
			runtime.GetManager().SetRuntimeOverride(nodeID, node)
			ib := nodeInbound(t, nodeID, 46330+i, []model.Client{{Email: "spent", Enable: true}})
			if err := database.GetDB().Model(ib).Update("protocol", tt.protocol).Error; err != nil {
				t.Fatal(err)
			}
			if err := database.GetDB().Create(&xray.ClientTraffic{InboundId: ib.Id, Email: "spent", Enable: true, Up: 100, Total: 100}).Error; err != nil {
				t.Fatal(err)
			}
			useOnlineTestProcess(t).SetNodeOnlineTree(nodeID, map[string][]string{"guid": tt.online})
			if _, disabled, err := (&InboundService{}).AddTraffic(nil, nil); err != nil || !disabled {
				t.Fatalf("AddTraffic: disabled %v, %v", disabled, err)
			}
			restarts := 0
			for done := false; !done; {
				select {
				case <-node.restarts:
					restarts++
				case <-time.After(300 * time.Millisecond):
					done = true
				}
			}
			if restarts != tt.want {
				t.Fatalf("%d restarts of the node's core, want %d", restarts, tt.want)
			}
		})
	}
}

// A node keeps the default of the setting. It would have restarted its core for a master whose
// admin had switched that off, and an older master restarts the node by itself.
func TestNodeEndsSessionsOnlyWhereTheMasterAsksForIt(t *testing.T) {
	const idA, idB = "5f2eb9d6-3a2f-4a55-9812-6ea1e2f7a301", "5f2eb9d6-3a2f-4a55-9812-6ea1e2f7a302"
	stored := []model.Client{hotUsersClient("a", idA, true), hotUsersClient("b", idB, true)}
	for _, asked := range []bool{false, true} {
		t.Run(fmt.Sprintf("asked=%v", asked), func(t *testing.T) {
			setupConflictDB(t)
			setRestartOnClientDisable(t, !asked)
			useTestRuntimeManager(t).SetLocalRuntimeOverride(&inboundOpsProbe{})
			holdClientCuts(t)
			process := useOnlineTestProcess(t)
			process.SetOnlineAPISupport(xray.OnlineAPISupported)
			process.RefreshLocalOnline([]string{"a", "b"}, nil, time.Now().UnixMilli(), onlineGracePeriodMs)

			seedInboundConflict(t, "pushed", "0.0.0.0", 50084, model.VLESS, `{"network":"tcp"}`, clientsSettings(t, stored))
			pushed := *loadInboundByTag(t, "pushed")
			if err := (&ClientService{}).SyncInbound(nil, pushed.Id, stored); err != nil {
				t.Fatal(err)
			}
			pushed.Settings = clientsSettings(t, []model.Client{stored[0], hotUsersClient("b", idB, false)})
			if _, needRestart, err := (&InboundService{FromNodeSync: true, EndsDropped: asked}).UpdateInbound(&pushed); err != nil || needRestart {
				t.Fatalf("UpdateInbound: restart %v, %v", needRestart, err)
			}
			clientCuts.Lock()
			defer clientCuts.Unlock()
			if _, cut := clientCuts.waiting["b"]; cut != asked || len(clientCuts.waiting) > 1 {
				t.Fatalf("clients to cut = %v, want b only where the master asked", clientCuts.waiting)
			}
		})
	}
}

// An inbound past its own cap, switched off or deleted went on carrying the connections it had.
func TestInboundThatGoesOffEndsItsSessions(t *testing.T) {
	previous := endInboundSessions
	t.Cleanup(func() { endInboundSessions = previous })
	svc := &InboundService{}
	for _, tt := range []struct {
		name string
		off  func(ib *model.Inbound) error
		want []int
	}{
		{"its traffic cap is reached", func(ib *model.Inbound) error {
			if err := database.GetDB().Model(ib).Updates(map[string]any{"total": 100, "up": 100}).Error; err != nil {
				return err
			}
			_, _, err := svc.AddTraffic(nil, nil)
			return err
		}, []int{50085}},
		{"switched off", func(ib *model.Inbound) error { _, err := svc.SetInboundEnable(ib.Id, false); return err }, []int{50085}},
		{"deleted", func(ib *model.Inbound) error { _, err := svc.DelInbound(ib.Id); return err }, []int{50085}},
		{"switched off by an edit or a master's push", func(ib *model.Inbound) error {
			ib.Enable = false
			_, _, err := (&InboundService{FromNodeSync: true}).UpdateInbound(ib)
			return err
		}, []int{50085}},
		{"edited and still on", func(ib *model.Inbound) error {
			ib.Remark, ib.StreamSettings = "renamed", `{"network":"ws"}`
			_, _, err := svc.UpdateInbound(ib)
			return err
		}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setupConflictDB(t)
			useTestRuntimeManager(t).SetLocalRuntimeOverride(&inboundOpsProbe{})
			var ended []int
			endInboundSessions = func(ib *model.Inbound) { ended = append(ended, ib.Port) }
			seedInboundConflict(t, "goes-off", "", 50085, model.VLESS, `{"network":"tcp"}`, `{"clients":[]}`)
			if err := tt.off(loadInboundByTag(t, "goes-off")); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(ended, tt.want) {
				t.Fatalf("ended the sessions on ports %v, want %v", ended, tt.want)
			}
		})
	}
}
