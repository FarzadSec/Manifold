package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/egress"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

// benchEnd is one running end of a test candidate.
type benchEnd interface {
	Stop()
	Err() error
}

// benchEngine is what a tunnel test does to this host; tests substitute it.
type benchEngine interface {
	startEnd(t tunnel.Tunnel) (benchEnd, error)
	listen(port int, key []byte, allow func(local, remote netip.Addr) bool) (io.Closer, error)
	run(ctx context.Context, t tunnel.BenchTask, phase func(string)) tunnel.BenchOutcome
	openFirewall(peer []netip.Addr, base int) error
	closeFirewall()
	portsFree(base int) error
	ephemeralPorts() [2]int
	hasBackPack() bool
	// cleanup takes down what a test this process never finished left on the host.
	cleanup()
}

type osBenchEngine struct{}

// benchConfined says ConfineBench holds the other server of the running test to its own port.
var benchConfined atomic.Bool

func benchDir() string { return filepath.Join(config.GetBinFolderPath(), "tunnel-test") }

func (osBenchEngine) startEnd(t tunnel.Tunnel) (benchEnd, error) {
	confined := benchConfined.Load()
	if !confined && t.OpensServer() {
		return nil, tunnel.ErrBenchUnconfined
	}
	return tunnel.StartBenchEnd(t, benchDir(), t.Binary(), confined)
}

func (osBenchEngine) listen(port int, key []byte, allow func(local, remote netip.Addr) bool) (io.Closer, error) {
	return tunnel.ListenBench(port, key, allow)
}

func (osBenchEngine) run(ctx context.Context, t tunnel.BenchTask, phase func(string)) tunnel.BenchOutcome {
	return tunnel.RunBenchTask(ctx, t, phase)
}

// openFirewall lets the other server reach the test's ports and holds it to them, whichever side made
// the link; without the hold, startEnd leaves out the tunnels that would open more.
func (osBenchEngine) openFirewall(peer []netip.Addr, base int) error {
	opened := egress.OpenInput(tunnel.BenchFirewallOwner, tunnel.BenchOpening(peer, base))
	held := tunnel.ConfineBench(peer, base)
	benchConfined.Store(held == nil)
	if held != nil {
		held = fmt.Errorf("%w (%v)", tunnel.ErrBenchUnconfined, held)
	}
	return errors.Join(opened, held)
}

func (osBenchEngine) closeFirewall() {
	benchConfined.Store(false)
	tunnel.ReleaseBench()
	egress.CloseInput(tunnel.BenchFirewallOwner)
}

func (osBenchEngine) portsFree(base int) error { return tunnel.BenchPortsFree(base) }

func (osBenchEngine) ephemeralPorts() [2]int { return tunnel.EphemeralPorts() }

func (osBenchEngine) hasBackPack() bool {
	info, err := os.Stat(tunnel.BackPack2Path())
	return err == nil && !info.IsDir()
}

func (osBenchEngine) cleanup() {
	tunnel.RemoveBenchLeftovers(benchDir(), tunnel.BackPackPath(), tunnel.BackPack2Path())
	tunnel.ReleaseBench()
	egress.CloseInput(tunnel.BenchFirewallOwner)
}
