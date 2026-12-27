package tunnel

import (
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/egress"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// benchGroup is what tells a test's BackPack from every other program, to the firewall. It lies in
// 60578-61183, which systemd documents as given to nobody.
const benchGroup = 60790

// ErrBenchUnconfined refuses an end through which the other server would get further than the test.
var ErrBenchUnconfined = errors.New("tunnel: this server cannot hold the other one to the test's own port, so it leaves out the tunnels that open more")

// OpensServer reports whether the other end decides what is reached on this server through a tunnel:
// BackPack dials the target the relay names, and an interface takes any packet.
func (t Tunnel) OpensServer() bool { return t.HasInterface() || t.dialsForOther() }

func (t Tunnel) dialsForOther() bool { return t.MapsPorts() && t.Role == RoleClient }

// ConfineBench holds the other server, for the length of a test, to the test's first port on this
// one and to pinging it, whatever its BackPack asks for and whatever it sends into a test's link.
func ConfineBench(peer []netip.Addr, base int) error {
	if !maySetGroup() {
		return errors.New("the panel may not start programs under a group of their own (CAP_SETGID)")
	}
	return egress.Confine(BenchFirewallOwner, egress.Confinement{
		Group: benchGroup, Peer: peer, Devices: []string{"mfx*", "bpawgmfx*"}, Served: base,
	})
}

// ReleaseBench lifts what ConfineBench set up.
func ReleaseBench() { egress.Unconfine(BenchFirewallOwner) }

// maySetGroup reads the capability from the kernel's own account: root in a sandbox may lack it.
func maySetGroup() bool {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return false
	}
	_, after, _ := strings.Cut(string(raw), "\nCapEff:")
	mask, err := strconv.ParseUint(strings.TrimSpace(strings.SplitN(after, "\n", 2)[0]), 16, 64)
	const capSetgid = 6
	return err == nil && mask&(1<<capSetgid) != 0
}

// inBenchGroup starts a program under the group the confinement is written for.
func inBenchGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(os.Geteuid()), Gid: benchGroup, NoSetGroups: true}
}

// letHelpersIn opens the loopback ports that programs BackPack started for this end wait on. They
// pick them freely, so they are known only once they listen.
func (e *BenchEnd) letHelpersIn() {
	judged := map[string]bool{}
	var opened []int
	defer func() {
		for _, port := range opened {
			_ = egress.AllowConfined(BenchFirewallOwner, port, false)
		}
	}()
	for ticker := time.NewTicker(100 * time.Millisecond); ; {
		for _, l := range Listeners() {
			if l.Proto != ProtoTCP || l.Addr != netip.AddrFrom4([4]byte{127, 0, 0, 1}) || judged[l.inode] {
				continue
			}
			judged[l.inode] = true
			if !l.heldByGroup(benchGroup) {
				continue
			}
			if err := egress.AllowConfined(BenchFirewallOwner, l.Port, true); err != nil {
				logger.Warning("tunnel test: ", err)
				continue
			}
			opened = append(opened, l.Port)
		}
		select {
		case <-e.child.done:
			ticker.Stop()
			return
		case <-ticker.C:
		}
	}
}

// heldByGroup reports whether a program running under a group holds the listener.
func (l Listener) heldByGroup(gid int) bool {
	pid := l.holder()
	raw, err := os.ReadFile(filepath.Join("/proc", pid, "status"))
	if pid == "" || err != nil {
		return false
	}
	_, after, _ := strings.Cut(string(raw), "\nGid:")
	ids := strings.Fields(strings.SplitN(after, "\n", 2)[0])
	return len(ids) > 1 && ids[1] == strconv.Itoa(gid)
}
