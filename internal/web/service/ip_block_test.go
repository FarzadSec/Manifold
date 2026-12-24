package service

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

func acceptAll(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			if _, err := ln.Accept(); err != nil {
				return
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func dialFrom(from string, port int) (net.Conn, error) {
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}, Timeout: time.Second}
	return d.DialContext(context.Background(), "tcp", fmt.Sprintf("127.0.0.1:%d", port))
}

func TestKernelBlocksAnAddressFromTheClientsPortsAlone(t *testing.T) {
	if os.Getenv("XUI_SPEED_E2E") != "1" {
		t.Skip("set XUI_SPEED_E2E=1 (as root, with nft) to block an address in a real kernel")
	}
	t.Cleanup(func() {
		_ = exec.CommandContext(context.Background(), "nft", "delete", "table", "inet", ipBlockTable).Run()
	})
	inbound, other := acceptAll(t), acceptAll(t)
	open, err := dialFrom("127.0.0.9", inbound)
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()

	// Twice, as for a client that is over its limit again before the first block ends.
	for range 2 {
		if err := blockAddresses([]entry{{port: inbound, tcp: true}, {port: other, udp: true}}, []netip.Addr{netip.MustParseAddr("127.0.0.9"), netip.MustParseAddr("2001:db8::9")}); err != nil {
			t.Fatal(err)
		}
	}
	_ = open.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := open.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Fatalf("the open connection goes on: %v", err)
	}
	if conn, err := dialFrom("127.0.0.9", inbound); err == nil {
		conn.Close()
		t.Fatal("the blocked address connected to the inbound")
	}
	for from, port := range map[string]int{"127.0.0.9": other, "127.0.0.8": inbound} {
		conn, err := dialFrom(from, port)
		if err != nil {
			t.Fatalf("%s to port %d: %v; only the pair was to be blocked", from, port, err)
		}
		conn.Close()
	}
}

func TestClientEntriesFollowTheWayInFromOutside(t *testing.T) {
	const tcp = `{"network":"tcp"}`
	type row struct {
		listen string
		port   int
		stream string
	}
	tests := []struct {
		name     string
		inbounds []row
		shared   *model.IngressListener
		fallback *model.InboundFallback
		want     []entry
	}{
		{name: "an inbound of its own", inbounds: []row{{"", 443, tcp}}, want: []entry{{port: 443, tcp: true}}},
		{name: "over mKCP", inbounds: []row{{"", 443, `{"network":"kcp"}`}}, want: []entry{{port: 443, udp: true}}},
		{
			name: "behind the shared port", inbounds: []row{{"127.0.0.1", 18443, tcp}},
			shared: &model.IngressListener{Enable: true, Port: 443, Routes: []model.IngressRoute{{Hosts: []string{"a.example.com"}, Target: "127.0.0.1:18443", ProxyProtocol: 2}}},
			want:   []entry{{port: 443, tcp: true}},
		},
		{
			name: "the shared port's default", inbounds: []row{{"127.0.0.1", 18443, tcp}},
			shared: &model.IngressListener{Enable: true, Port: 8443, DefaultTarget: "localhost:18443"},
			want:   []entry{{port: 8443, tcp: true}},
		},
		{
			name: "a shared port that leads elsewhere", inbounds: []row{{"127.0.0.1", 18443, tcp}},
			shared: &model.IngressListener{Enable: true, Port: 443, DefaultTarget: "127.0.0.1:2053"},
		},
		{name: "a fallback of another inbound", inbounds: []row{{"127.0.0.1", 18443, tcp}, {"", 443, tcp}}, fallback: &model.InboundFallback{MasterId: 2, ChildId: 1}, want: []entry{{port: 443, tcp: true}}},
		{name: "a fallback written as a port", inbounds: []row{{"127.0.0.1", 18443, tcp}, {"", 443, tcp}}, fallback: &model.InboundFallback{MasterId: 2, Dest: "18443"}, want: []entry{{port: 443, tcp: true}}},
		{name: "a fallback to a unix socket", inbounds: []row{{"@child", 0, tcp}, {"", 443, tcp}}, fallback: &model.InboundFallback{MasterId: 2, Dest: "@child"}, want: []entry{{port: 443, tcp: true}}},
		{
			name: "a fallback of an inbound behind the shared port", inbounds: []row{{"127.0.0.1", 18443, tcp}, {"127.0.0.1", 18444, tcp}},
			fallback: &model.InboundFallback{MasterId: 2, ChildId: 1}, shared: &model.IngressListener{Enable: true, Port: 443, DefaultTarget: "127.0.0.1:18444"},
			want: []entry{{port: 443, tcp: true}},
		},
		{name: "a fallback that comes back to itself", inbounds: []row{{"127.0.0.1", 18443, tcp}}, fallback: &model.InboundFallback{MasterId: 1, ChildId: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupConflictDB(t)
			db := database.GetDB()
			for i, r := range tt.inbounds {
				ib := model.Inbound{Id: i + 1, Tag: fmt.Sprint("in-", i), Enable: true, Listen: r.listen, Port: r.port, Protocol: model.VLESS, StreamSettings: r.stream, Settings: `{"clients":[]}`}
				if err := db.Create(&ib).Error; err != nil {
					t.Fatal(err)
				}
			}
			carol := model.ClientRecord{Email: "carol", Enable: true}
			if err := db.Create(&carol).Error; err != nil {
				t.Fatal(err)
			}
			for _, r := range []any{&model.ClientInbound{ClientId: carol.Id, InboundId: 1}, tt.shared, tt.fallback} {
				if v := reflect.ValueOf(r); v.IsNil() {
					continue
				}
				if err := db.Create(r).Error; err != nil {
					t.Fatal(err)
				}
			}
			got, err := clientEntries("carol")
			if err != nil || !slices.Equal(got, tt.want) {
				t.Fatalf("entries = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

// Behind a CDN the core knows a customer by the address the CDN hands on, and the kernel sees the
// CDN. The admin was told that address was blocked.
func TestFirewallSeesOnlyWhoIsConnectedToItsPorts(t *testing.T) {
	setupConflictDB(t)
	db := database.GetDB()
	previous := connectedPeers
	t.Cleanup(func() { connectedPeers = previous })
	connectedPeers = func([]netip.AddrPort) (map[netip.Addr]bool, error) {
		return map[netip.Addr]bool{netip.MustParseAddr("203.0.113.5"): true, netip.MustParseAddr("2001:db8::5"): true, netip.MustParseAddr("104.16.0.1"): true}, nil
	}
	ib := model.Inbound{Id: 1, Tag: "ws", Enable: true, Port: 443, Protocol: model.VLESS, StreamSettings: `{"network":"ws"}`, Settings: `{"clients":[]}`}
	carol := model.ClientRecord{Email: "carol", Enable: true}
	for _, r := range []any{&ib, &carol, &model.NodeClientIp{NodeGuid: "another-server", Email: "carol", Ips: fmt.Sprintf(`[{"ip":"198.51.100.9","timestamp":%d}]`, time.Now().Unix())}} {
		if err := db.Create(r).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&model.ClientInbound{ClientId: carol.Id, InboundId: ib.Id}).Error; err != nil {
		t.Fatal(err)
	}
	ips := []string{"203.0.113.5", "[2001:db8::5]", "198.51.100.7", "198.51.100.9"}
	if got, want := FirewallSees("carol", ips), []string{"203.0.113.5", "[2001:db8::5]", "198.51.100.9"}; !slices.Equal(got, want) {
		t.Fatalf("seen = %v, want %v: the one behind the CDN is out of reach, another server's its own", got, want)
	}
	if err := db.Model(&ib).Update("stream_settings", `{"network":"kcp"}`).Error; err != nil {
		t.Fatal(err)
	}
	if got := FirewallSees("carol", ips); !slices.Equal(got, ips) {
		t.Fatalf("over UDP, seen = %v, want all: nothing tells", got)
	}
	if err := db.Model(&ib).Updates(map[string]any{"stream_settings": `{"network":"ws"}`, "listen": "127.0.0.1"}).Error; err != nil {
		t.Fatal(err)
	}
	if got := FirewallSees("carol", ips); len(got) != 0 {
		t.Fatalf("behind a web server, seen = %v, want none", got)
	}
}
