package tunnel

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/egress"
)

// A test end's link carries this alias, so leftovers are found after a crash and the
// tunnel job, which only knows its own mft links, never mistakes them for its own.
const benchAliasPrefix = "manifold-tunnel-test:"

var benchLinkPattern = regexp.MustCompile(`^mfx[0-9]+$`)

// BenchDevice is the interface of the n-th candidate a tunnel test brings up.
func BenchDevice(n int) string { return "mfx" + strconv.Itoa(n) }

// BenchPortsFree reports the first port of a test's span that this server already uses.
func BenchPortsFree(base int) error {
	if base < 1024 || base+BenchPortSpan-1 > 65535 {
		return fmt.Errorf("tunnel: ports %d to %d are out of range", base, base+BenchPortSpan-1)
	}
	lc := net.ListenConfig{}
	for port := base; port < base+BenchPortSpan; port++ {
		addr := ":" + strconv.Itoa(port)
		l, err := lc.Listen(context.Background(), "tcp", addr)
		if err != nil {
			return fmt.Errorf("tunnel: port %d/tcp of the test is in use on this server", port)
		}
		_ = l.Close()
		c, err := lc.ListenPacket(context.Background(), "udp", addr)
		if err != nil {
			return fmt.Errorf("tunnel: port %d/udp of the test is in use on this server", port)
		}
		_ = c.Close()
	}
	return nil
}

// linuxEphemeral is the kernel's default range for outgoing connections' ports, assumed
// for the other server, whose own range this one cannot read.
var linuxEphemeral = [2]int{32768, 60999}

// inboundFormPorts is where the inbound forms draw a new inbound's random port.
var inboundFormPorts = [2]int{10000, 60000}

// panelPorts are what a panel listens on for itself, which one server cannot see of the other:
// the tunnels' health check, Xray's API and the egress bridges, TUIC's and AmneziaWG's relays.
var panelPorts = [][2]int{{HealthPort, HealthPort}, {62789, 63800}, {64001, 65000}, {65101, 65535}}

// PanelPorts are the ranges a panel listens on for itself.
func PanelPorts() [][2]int { return slices.Clone(panelPorts) }

const benchLowestPort = 10000

// EphemeralPorts is the range this server's kernel takes outgoing connections' ports from.
func EphemeralPorts() [2]int {
	raw, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range")
	if err != nil {
		return linuxEphemeral
	}
	f := strings.Fields(string(raw))
	if len(f) != 2 {
		return linuxEphemeral
	}
	lo, err1 := strconv.Atoi(f[0])
	hi, err2 := strconv.Atoi(f[1])
	if err1 != nil || err2 != nil || lo > hi {
		return linuxEphemeral
	}
	return [2]int{lo, hi}
}

// PickBenchBase picks the first port of a test's span that free accepts, always off panelPorts and,
// where such a span is left, off the ports of outgoing connections and of new inbounds.
func PickBenchBase(ephemeral [2]int, free func(base int) error) (int, error) {
	passes := [][][2]int{{ephemeral, linuxEphemeral, inboundFormPorts}, {ephemeral, linuxEphemeral}, nil}
	for _, keepOff := range passes {
		spans := benchSpans(append(keepOff, panelPorts...))
		total := 0
		for _, s := range spans {
			total += s[1] - s[0] + 1
		}
		for try := 0; total > 0 && try < 20; try++ {
			n, err := rand.Int(rand.Reader, big.NewInt(int64(total)))
			if err != nil {
				return 0, err
			}
			base := benchBaseAt(spans, int(n.Int64()))
			if free(base) == nil {
				return base, nil
			}
		}
	}
	return 0, errors.New("tunnel: no free range of ports for the test was found on this server")
}

// benchSpans are the ranges of first ports whose whole span stays off every range in keepOff.
func benchSpans(keepOff [][2]int) [][2]int {
	var spans [][2]int
	start := benchLowestPort
	for port := benchLowestPort; port <= 65536; port++ {
		blocked := port == 65536
		for _, r := range keepOff {
			blocked = blocked || (port >= r[0] && port <= r[1])
		}
		if !blocked {
			continue
		}
		if last := port - BenchPortSpan; last >= start {
			spans = append(spans, [2]int{start, last})
		}
		start = port + 1
	}
	return spans
}

func benchBaseAt(spans [][2]int, n int) int {
	for _, s := range spans {
		if size := s[1] - s[0] + 1; n >= size {
			n -= size
			continue
		}
		return s[0] + n
	}
	return spans[len(spans)-1][1]
}

// BenchFirewallOwner tags the firewall rules a test opens, so they are lifted after it.
const BenchFirewallOwner = "bench"

// BenchOpening is what a test lets in from the other server while it runs: its ports,
// the protocols of ICMP, GRE, IPIP and SIT, and whatever arrives through a test interface.
func BenchOpening(peer []netip.Addr, base int) egress.InputOpening {
	return egress.InputOpening{
		From: peer, FirstPort: base, LastPort: base + BenchPortSpan - 1,
		Protocols: []string{"1", "gre", "4", "41"}, Devices: []string{"mfx+", "bpawgmfx+"},
	}
}

// BenchEnd is one end of a test candidate, up until Stop.
type BenchEnd struct {
	t      Tunnel
	child  *child
	config string
}

// StartBenchEnd brings up one end of a candidate; BackPack's configuration goes in dir. With confined
// its BackPack runs under the group ConfineBench holds, where it dials for the other server.
func StartBenchEnd(t Tunnel, dir, binary string, confined bool) (*BenchEnd, error) {
	if !benchLinkPattern.MatchString(t.DevName) {
		return nil, fmt.Errorf("tunnel: a test end needs a test interface name, not %q", t.DevName)
	}
	t, err := Normalize(t)
	if err != nil {
		return nil, err
	}
	e := &BenchEnd{t: t}
	if IsKernel(t.Kind) {
		removeBenchLink(t.DevName)
		for _, args := range linkPlan(t, benchAliasPrefix+t.PairID) {
			if out, err := host.run("ip", args...); err != nil {
				removeBenchLink(t.DevName)
				return nil, fmt.Errorf("tunnel: ip %s: %w (%s)", strings.Join(args, " "), err, out)
			}
		}
		return e, nil
	}
	if info, err := os.Stat(binary); err != nil || info.IsDir() {
		return nil, ErrNoBackPack
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	for _, tool := range HelpersFor(t) {
		if err := helpers.ensure(tool); err != nil {
			return nil, err
		}
	}
	e.config = filepath.Join(dir, t.DevName+".toml")
	if err := writeBenchConfig(t, e.config); err != nil {
		return nil, err
	}
	options := childOptions(t.queuesPackets())
	confined = confined && t.dialsForOther()
	if confined {
		options = append(options, inBenchGroup)
	}
	if e.child, err = startChild(binary, e.config, t.DevName, options...); err != nil {
		_ = os.Remove(e.config)
		return nil, err
	}
	if confined && len(HelpersFor(t)) > 0 {
		go e.letHelpersIn()
	}
	e.child.crafted = t.craftedPort()
	return e, nil
}

// writeBenchConfig writes a test end's configuration and the files it names at path.
func writeBenchConfig(t Tunnel, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if t, err = onThisServer(t); err != nil {
		return err
	}
	beside, err := certificateFiles(t)
	if err != nil {
		return err
	}
	base := strings.TrimSuffix(abs, ".toml")
	if err := beside.write(base); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(renderBackPackWith(t, extraPorts{}, endFiles{base: base})), 0o600)
}

// Tunnel is the end as it runs.
func (e *BenchEnd) Tunnel() Tunnel { return e.t }

// ErrBenchNoLink is a kernel link BackPack was to make that the kernel did not give it.
var ErrBenchNoLink = errors.New("the kernel did not make the link")

// Err says why a BackPack end does not work on its own account: it stopped, or it runs on
// without the kernel link it was to make. nil while nothing is wrong here.
func (e *BenchEnd) Err() error {
	if e.child == nil {
		return nil
	}
	if e.child.running() {
		if e.t.Kind == KindL3 && carrierV2(e.t.Settings.Carrier).kernel() {
			if _, err := host.read(sysNet(e.t.Device(), "mtu")); err != nil {
				return fmt.Errorf("%w: %s", ErrBenchNoLink, e.child.log.lastLine())
			}
		}
		return nil
	}
	if line := e.child.log.lastLine(); line != "" {
		return errors.New("backpack stopped: " + line)
	}
	return errors.New("backpack stopped")
}

// Stop takes the end down and removes what it wrote.
func (e *BenchEnd) Stop() {
	if e.child != nil {
		e.child.stop()
		_ = os.Remove(e.config)
		removeBeside(strings.TrimSuffix(e.config, ".toml"))
	}
	if IsKernel(e.t.Kind) {
		removeBenchLink(e.t.DevName)
	}
}

func removeBenchLink(dev string) {
	alias, err := host.read(sysNet(dev, "ifalias"))
	if err == nil && (strings.HasPrefix(alias, benchAliasPrefix) || alias == backPackLinkAlias+dev) {
		_, _ = host.run("ip", "link", "del", "dev", dev)
	}
}

// RemoveBenchLeftovers takes down what a test that never finished left behind: its
// BackPack processes with what they set up on the host, its links, and its configurations.
func RemoveBenchLeftovers(dir string, binaries ...string) {
	if abs, err := filepath.Abs(dir); err == nil {
		for _, binary := range binaries {
			reapOrphans(binary, abs)
		}
	}
	if ports := configuredPorts(dir); len(ports) > 0 {
		clearCraftedRules(ports...)
	}
	if out, err := host.run("ip", "-o", "link", "show"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			name, _, _ := strings.Cut(strings.TrimSuffix(fields[1], ":"), "@")
			if benchLinkPattern.MatchString(name) {
				removeBenchLink(name)
			}
		}
	}
	_ = os.RemoveAll(dir)
}
