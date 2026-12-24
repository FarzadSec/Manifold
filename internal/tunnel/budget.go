package tunnel

import (
	"os"
	"os/exec"
	"strconv"
	"sync"

	"github.com/shirou/gopsutil/v4/mem"
)

// serverMemory is this server's memory in bytes, taken as 1 GiB where it cannot be read; it is read
// once, since a tunnel's file, and so its process, follows from it.
var serverMemory = sync.OnceValue(func() uint64 {
	ram, err := mem.VirtualMemory()
	if err != nil {
		return 1 << 30
	}
	return ram.Total
})

// crowd is how many users, all reading more slowly than the tunnel brings, one end has to survive: what
// it holds for them stays within a quarter of the server's memory.
const crowd = 1000

// streamWindow is what a mux may hold for one user, and so what one connection has on its way: 256 KiB on
// a 1 GiB server, 17 Mbit/s at 100 ms. Steps of 64 KiB keep it the same when two boots differ by a few MB.
func streamWindow(ram uint64) int {
	const step = 64 << 10
	return int(max((ram/4/crowd+step/2)/step, 2)) * step
}

// kcpStreams is how many connections one KCP session takes. BackPack bounds the sessions, so Setup's 8
// on each leave a kcp, pck or xdi tunnel 64 connections in all, and the next waits in vain.
const kcpStreams = 256

// fitMux fits Setup's numbers for a mux to a crowd on slow lines. Its mux version 1 has one buffer for all
// users of a session: slow ones fill 4 MiB each session, and a phone that stops reading stops the rest.
func fitMux(t tuningV2, tr transportV2, exposes bool, ram uint64) tuningV2 {
	if !tr.muxed() {
		return t
	}
	if t.muxVersion == 1 {
		// Version 1 does not read the stream buffer Setup writes for it, so this is the one it gives kcp.
		t.muxVersion, t.muxStream = 2, 2*mib
	}
	t.muxStream = min(t.muxStream, streamWindow(ram))
	switch {
	case tr.kcp() && !exposes:
		// The client end opens no more sessions than 128 MiB of these make, and at least its pool.
		t.muxReceive = max(4*mib, t.muxStream)
		return t
	case tr.kcp():
		t.muxCon = kcpStreams
	}
	// Room for every user's share, so none waits for another's; it is a bound and takes no memory. A new
	// stream may send 256 KiB before it hears of a smaller share.
	t.muxReceive = max(t.muxReceive, t.muxCon*max(t.muxStream, 256<<10))
	return t
}

// queuesPackets reports whether an end's process is the one whose memory is bounded: AmneziaWG's queue
// fills with packets as they pass. Live data over the limit, such as mux buffers, costs a core instead.
func (t Tunnel) queuesPackets() bool { return t.onV2() && t.Settings.Carrier == CarrierAWG }

// memoryBudget is what AmneziaWG's process is asked to stay within: its queue holds whatever arrives
// faster than it leaves, 700 MB of it on a fast path, more than a small relay has in all.
func memoryBudget(total uint64) uint64 {
	return min(max(total/8, 64*mib), 256*mib)
}

// childOptions are what a BackPack process is started with.
func childOptions(budget bool) []func(*exec.Cmd) {
	if !budget {
		return nil
	}
	limit := "GOMEMLIMIT=" + strconv.FormatUint(memoryBudget(serverMemory()), 10)
	return []func(*exec.Cmd){func(cmd *exec.Cmd) { cmd.Env = append(os.Environ(), limit) }}
}
