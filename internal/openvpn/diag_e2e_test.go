//go:build linux

package openvpn

import (
	"context"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestRealServerTCPVariants is temporary: it tells which side's choice loses packets over TCP.
func TestRealServerTCPVariants(t *testing.T) {
	if os.Getenv("XUI_OPENVPN_E2E") == "" {
		t.Skip("set XUI_OPENVPN_E2E=1 and run as root to drive a real openvpn")
	}
	clientNS := e2eNetwork(t)
	pki, _ := generatePKI()
	tlsCrypt, _ := generateStaticKey()
	out := func(name string, args ...string) string {
		raw, _ := exec.CommandContext(context.Background(), name, args...).CombinedOutput()
		return strings.TrimSpace(string(raw))
	}
	t.Log(out("uname", "-r"), out("sh", "-c", "openvpn --version | head -4; lsmod | grep -i ovpn; modinfo ovpn | head -5"))
	for i, v := range []struct{ name, directives string }{
		{"as shipped", ""},
		{"client without offload", "disable-dco"},
		{"client ignores the pushed socket flags", `pull-filter ignore "socket-flags"`},
		{"client ignores the pushed tun-mtu", `pull-filter ignore "tun-mtu"`},
		{"without offload and flags", "disable-dco\npull-filter ignore \"socket-flags\""},
		{"as shipped again", ""},
	} {
		func() {
			baseDir, _ := os.MkdirTemp("/tmp", "mfovpn")
			defer os.RemoveAll(baseDir)
			server := ServerSettings{Proto: ProtoTCP, CACert: pki.caCert, TLSCryptKey: tlsCrypt, ClientDirectives: v.directives}
			inst := Instance{
				Id: e2eInboundID + 3 + i, Tag: "diag", Port: 21199 + i, Proto: ProtoTCP, Subnet: netip.MustParsePrefix("10.196.0.0/24"),
				CACert: pki.caCert, ServerCert: pki.serverCert, ServerKey: pki.serverKey, TLSCryptKey: tlsCrypt,
				Users: []User{{Name: "dora", Password: "dora-pass"}},
			}
			mgr := newManager(baseDir)
			defer mgr.StopAll()
			if err := mgr.Ensure(inst); err != nil {
				t.Logf("VARIANT %q: %v", v.name, err)
				return
			}
			c := startE2EClient(t, clientNS, baseDir, "dora", Profile{Host: e2eServerAddr, Port: inst.Port, Server: server, Username: "dora", Password: "dora-pass"})
			c.waitFor(t, "Initialization Sequence Completed", 40*time.Second)
			inTunnel := out("ip", "netns", "exec", clientNS, "ping", "-c", "10", "-i", "0.05", "-W", "2", "10.196.0.1")
			beyond := out("ip", "netns", "exec", clientNS, "ping", "-c", "10", "-i", "0.05", "-s", "1000", "-W", "2", e2eInternetAddr)
			small := out("ip", "netns", "exec", clientNS, "ping", "-c", "10", "-i", "0.05", "-W", "2", e2eInternetAddr)
			last := func(s string) string {
				for _, l := range strings.Split(s, "\n") {
					if strings.Contains(l, "packet loss") {
						return l
					}
				}
				return s
			}
			t.Logf("VARIANT %q: server %s | beyond 1000 %s | beyond small %s", v.name, last(inTunnel), last(beyond), last(small))
			t.Logf("client link: %s", out("ip", "netns", "exec", clientNS, "ip", "-s", "-d", "link", "show", "type", "ovpn"))
			t.Logf("client tun: %s", out("ip", "netns", "exec", clientNS, "ip", "-s", "link", "show", "tun0"))
			t.Logf("server tun: %s", out("ip", "-s", "link", "show", deviceName(inst.Id)))
			t.Logf("client log:\n%s", c.out.String())
			_ = c.cmd.Process.Kill()
			<-c.done
		}()
	}
}
