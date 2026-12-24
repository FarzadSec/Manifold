package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/crypto"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// udpInbound is an inbound of alice's that the core serves over UDP, and the outbound for it.
type udpInbound struct {
	name             string
	protocol         model.Protocol
	settings, stream map[string]any
	outbound         func(port int) map[string]any
	datagrams        bool
}

func udpInbounds(t *testing.T) []udpInbound {
	t.Helper()
	pair, err := crypto.GenerateNodeCA("udp.example.com")
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(pair.CertPEM)
	pin := sha256.Sum256(block.Bytes)
	serverTLS := func(alpn string) map[string]any {
		return map[string]any{"alpn": []string{alpn}, "certificates": []any{map[string]any{
			"certificate": pemLines(pair.CertPEM), "key": pemLines(pair.KeyPEM),
		}}}
	}
	clientTLS := func(alpn string) map[string]any {
		return map[string]any{"alpn": []string{alpn}, "serverName": "udp.example.com", "pinnedPeerCertSha256": hex.EncodeToString(pin[:])}
	}
	id := cutTestID("alice").String()
	vless := map[string]any{"clients": []any{map[string]any{"email": "alice", "id": id}}, "decryption": "none"}
	vlessOut := func(stream map[string]any) func(int) map[string]any {
		return func(port int) map[string]any {
			return map[string]any{"protocol": "vless", "streamSettings": stream, "settings": map[string]any{"vnext": []any{map[string]any{
				"address": "127.0.0.1", "port": port, "users": []any{map[string]any{"id": id, "encryption": "none"}},
			}}}}
		}
	}
	xhttp := map[string]any{"path": "/x", "mode": "stream-one"}
	return []udpInbound{
		{
			name: "mKCP", protocol: model.VLESS, settings: vless, stream: map[string]any{"network": "kcp"},
			outbound: vlessOut(map[string]any{"network": "kcp"}),
		},
		{
			name: "XHTTP over HTTP/3", protocol: model.VLESS, settings: vless,
			stream:   map[string]any{"network": "xhttp", "security": "tls", "tlsSettings": serverTLS("h3"), "xhttpSettings": xhttp},
			outbound: vlessOut(map[string]any{"network": "xhttp", "security": "tls", "tlsSettings": clientTLS("h3"), "xhttpSettings": xhttp}),
		},
		{
			name: "Hysteria 2", protocol: model.Hysteria,
			settings: map[string]any{"version": 2, "clients": []any{map[string]any{"email": "alice", "auth": "pw-alice"}}},
			stream:   map[string]any{"network": "hysteria", "security": "tls", "tlsSettings": serverTLS("h3"), "hysteriaSettings": map[string]any{"version": 2}},
			outbound: func(port int) map[string]any {
				return map[string]any{
					"protocol": "hysteria", "settings": map[string]any{"version": 2, "address": "127.0.0.1", "port": port},
					"streamSettings": map[string]any{"network": "hysteria", "security": "tls", "tlsSettings": clientTLS("h3"), "hysteriaSettings": map[string]any{"version": 2, "auth": "pw-alice"}},
				}
			},
		},
		{
			name: "Shadowsocks UDP", protocol: model.Shadowsocks, datagrams: true,
			settings: map[string]any{"network": "udp", "clients": []any{map[string]any{"email": "alice", "password": "pw-alice", "method": "aes-256-gcm"}}},
			stream:   map[string]any{"network": "tcp"},
			outbound: func(port int) map[string]any {
				return map[string]any{"protocol": "shadowsocks", "settings": map[string]any{"servers": []any{map[string]any{
					"address": "127.0.0.1", "port": port, "method": "aes-256-gcm", "password": "pw-alice",
				}}}}
			},
		},
	}
}

func pemLines(raw []byte) []string {
	var lines []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		lines = append(lines, line)
	}
	return lines
}

// startUDPSession runs a real core with the inbound beside bob's on TCP, both on one port number,
// and a second core as alice's client; arrives reports whether hers still gets anything.
func startUDPSession(t *testing.T, in udpInbound) (process *xray.Process, port int, bob *cutDownload, arrives func() bool) {
	t.Helper()
	config, process, port, sender := startCutTestCore(t)
	next := config("bob")
	next.InboundConfigs = append(next.InboundConfigs, xray.InboundConfig{
		Listen: mustJSON(t, "127.0.0.1"), Port: port, Protocol: string(in.protocol), Tag: "in-udp", Settings: mustJSON(t, in.settings), StreamSettings: mustJSON(t, in.stream),
	})
	api := xray.XrayAPI{}
	if err := api.Init(process.GetAPIPort()); err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	if err := api.AddInbound(mustJSON(t, next.InboundConfigs[len(next.InboundConfigs)-1])); err != nil {
		t.Fatal(err)
	}
	process.SetConfig(next)

	network := "tcp"
	if in.datagrams {
		network = "udp"
	}
	bob = startDownload(t, "bob", "127.0.0.6", port, sender)
	entry, source := freeLoopbackPort(t), startDripSource(t, network)
	outbound := in.outbound(port)
	outbound["sendThrough"] = "127.0.0.2"
	client := mustJSON(t, map[string]any{
		"log": map[string]any{"loglevel": "warning"}, "outbounds": []any{outbound},
		"inbounds": []any{map[string]any{"listen": "127.0.0.1", "port": entry, "protocol": "tunnel", "settings": map[string]any{
			"network": network, "allowedNetwork": network, "rewriteAddress": "127.0.0.1", "rewritePort": source,
		}}},
	})
	path := filepath.Join(t.TempDir(), "client.json")
	if err := os.WriteFile(path, client, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(context.Background(), os.Getenv("XRAY_E2E_BINARY"), "run", "-c", path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	var received atomic.Int64
	read := func(conn net.Conn) {
		for block := make([]byte, 64*1024); ; {
			n, err := conn.Read(block)
			received.Add(int64(n))
			if err != nil {
				return
			}
		}
	}
	waitFor(t, "the first bytes over "+in.name, 20*time.Second, func() bool {
		conn, err := net.Dial(network, fmt.Sprint("127.0.0.1:", entry))
		if err != nil {
			return false
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _ = conn.Write([]byte("go"))
		if n, err := conn.Read(make([]byte, 100)); err != nil || n == 0 {
			_ = conn.Close()
			return false
		}
		_ = conn.SetReadDeadline(time.Time{})
		t.Cleanup(func() { _ = conn.Close() })
		go read(conn)
		return true
	})
	// Over UDP a client is told nothing; what was served only stops to come.
	return process, port, bob, func() bool {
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

// startDripSource sends a little every few milliseconds to whoever asks, and returns its port.
func startDripSource(t *testing.T, network string) int {
	t.Helper()
	block := make([]byte, 1000)
	if network == "udp" {
		conn, err := net.ListenPacket("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		go func() {
			for {
				_, from, err := conn.ReadFrom(make([]byte, 100))
				if err != nil {
					return
				}
				go func() {
					for err == nil {
						_, err = conn.WriteTo(block, from)
						time.Sleep(5 * time.Millisecond)
					}
				}()
			}
		}()
		return conn.LocalAddr().(*net.UDPAddr).Port
	}
	_, port, _ := net.SplitHostPort(startSpeedSource(t, 0))
	var n int
	_ = json.Unmarshal([]byte(port), &n)
	return n
}

// The usual pair on one port number: switching the UDP inbound off reset every user of the TCP
// one. The core ends its UDP sessions itself, and only them, but not those of a user it drops.
func TestRealCoreEndsTheSessionsOfAUDPInboundAlone(t *testing.T) {
	for _, in := range udpInbounds(t) {
		t.Run(in.name, func(t *testing.T) {
			process, port, bob, arrives := startUDPSession(t, in)
			api := xray.XrayAPI{}
			if err := api.Init(process.GetAPIPort()); err != nil {
				t.Fatal(err)
			}
			defer api.Close()
			if err := api.RemoveUser("in-udp", "alice"); err != nil {
				t.Fatal(err)
			}
			if !arrives() {
				t.Fatal("the core ended a dropped user's session by itself: no restart is needed for it")
			}
			if err := api.DelInbound("in-udp"); err != nil {
				t.Fatal(err)
			}
			off := &model.Inbound{Tag: "in-udp", Port: port, Protocol: in.protocol, Settings: string(mustJSON(t, in.settings)), StreamSettings: string(mustJSON(t, in.stream))}
			if got := inboundTransports(off.Protocol, off.StreamSettings, off.Settings); got != transportUDP {
				t.Fatalf("transports = %b, want UDP alone", got)
			}
			endInboundSessions(off)
			for _, engine := range []model.Protocol{model.WireGuard, model.OpenVPN} {
				endInboundSessions(&model.Inbound{Tag: "engine", Port: port, Protocol: engine, Settings: `{"server":{"proto":"tcp"}}`})
			}
			if arrives() {
				t.Fatal("the inbound is gone and still serves alice")
			}
			had := bob.received.Load()
			waitFor(t, "bob's download to go on", 3*time.Second, func() bool { return bob.received.Load() > had+10_000 })
			if bob.over() || !process.IsRunning() {
				t.Fatal("bob, on the TCP inbound with that port number, was cut")
			}
		})
	}
}
