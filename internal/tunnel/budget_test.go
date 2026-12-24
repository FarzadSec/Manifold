package tunnel

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// withMemory makes the ends of a test those of a server with that much memory.
func withMemory(t *testing.T, bytes uint64) {
	t.Helper()
	before := serverMemory
	serverMemory = func() uint64 { return bytes }
	t.Cleanup(func() { serverMemory = before })
}

// Setup's numbers took 700 MB for a thousand slow users, let one stalled phone stop seven others, and gave
// kcp, pck and xdi room for 64 connections. The pool's bounds are muxPoolLimit's in BackPack 2.1.
func TestAMuxedTunnelSurvivesACrowdOnSlowLines(t *testing.T) {
	const users, burst = 1000, 256 << 10
	for _, ram := range []uint64{512 * mib, 960 * mib, 2 << 30, 8 << 30, 64 << 30} {
		withMemory(t, ram)
		for _, tr := range transportsV2 {
			if !tr.muxed() {
				continue
			}
			for _, preset := range []string{PresetBalance, PresetTurbo, PresetAggressive, PresetThroughput} {
				if preset == PresetThroughput && tr.name != "kcp" {
					continue
				}
				t.Run(fmt.Sprintf("%s.%s.%dMiB", tr.name, preset, ram/mib), func(t *testing.T) {
					relay, err := normalized2(TunnelSettings{Transport: tr.name, Preset: preset, Forwards: []PortForward{{Listen: "9443"}}}, RoleServer)
					if err != nil {
						t.Fatal(err)
					}
					client := normalized(t, Mirror(relay, "203.0.113.10"))
					read := func(end Tunnel, key string) int {
						text := tomlKeys(renderBackPackWith(end, extraPorts{}, endFiles{base: "/run/t1"}))[key]
						n, err := strconv.Atoi(text)
						if err != nil {
							t.Fatalf("%s = %q", key, text)
						}
						return n
					}
					if a, b := read(relay, "server.mux_version"), read(client, "client.mux_version"); a != 2 || b != 2 {
						t.Fatalf("mux versions %d and %d: two that differ carry nothing, and 1 has no share for each user", a, b)
					}
					stream, session, streams := read(relay, "server.mux_streambuffer"), read(relay, "server.mux_recievebuffer"), read(relay, "server.mux_con")
					if held := users * stream; uint64(held) > ram*3/10 {
						t.Errorf("%d slow users make the relay hold %d MiB", users, held/mib)
					}
					if stream < 128<<10 {
						t.Errorf("one connection has %d KiB on its way, too little for a far server", stream>>10)
					}
					if session < streams*max(stream, burst) {
						t.Errorf("%d phones that stop reading fill the session's %d KiB and stop the others", session/max(stream, burst), session>>10)
					}
					if up, whole := read(client, "client.mux_streambuffer"), read(client, "client.mux_recievebuffer"); up > whole {
						t.Errorf("a stream's %d is more than its session's %d, which BackPack refuses", up, whole)
					}
					if tr.kcp() {
						pool := read(client, "client.connection_pool")
						sessions := min(4*pool, max(pool, 128*mib/read(client, "client.mux_recievebuffer")))
						if room := sessions * streams; room < 4*users {
							t.Errorf("room for %d connections, and what comes after them waits in vain", room)
						}
					}
				})
			}
		}
	}
}

// A tunnel's file changes with the memory it is made for and a changed file restarts BackPack, so the few
// MB by which two boots of one server differ may not show in it.
func TestABootThatReportsALittleLessMemoryChangesNoFile(t *testing.T) {
	for _, gib := range []uint64{1, 2, 4} {
		if a, b := streamWindow(gib<<30-40*mib), streamWindow(gib<<30-48*mib); a != b {
			t.Errorf("%d GiB: %d and %d", gib, a, b)
		}
	}
}

// AmneziaWG of BackPack 2 grew to 700 MB on a fast path, which ends a relay of 512 MB or 1 GB. The buffers
// of a muxed transport are in use: over a limit Go collects without end, a core and more of it.
func TestOnlyBackPacksAmneziaWGIsGivenAMemoryLimit(t *testing.T) {
	for total, want := range map[uint64]uint64{512 * mib: 64 * mib, 1024 * mib: 128 * mib, 64 << 30: 256 * mib} {
		if got := memoryBudget(total); got != want {
			t.Errorf("with %d MiB: %d MiB, want %d", total/mib, got/mib, want/mib)
		}
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "backpack-test")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\necho \"limit ${GOMEMLIMIT:-none}\"\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOMEMLIMIT", "")
	for name, c := range map[string]struct {
		settings TunnelSettings
		limited  bool
	}{
		"awg":    {TunnelSettings{Engine: EngineV2, Carrier: CarrierAWG}, true},
		"tcpmux": {TunnelSettings{Engine: EngineV2, Transport: "tcpmux"}, false},
		"kcp":    {TunnelSettings{Engine: EngineV2, Transport: "kcp"}, false},
		"pck":    {TunnelSettings{Engine: EngineV2, Carrier: CarrierPCK}, false},
		"1.8.5":  {TunnelSettings{Carrier: "udp"}, false},
	} {
		child, err := startChild(binary, filepath.Join(dir, "t.toml"), "t", childOptions(Tunnel{Kind: kindOf(c.settings), Settings: c.settings}.queuesPackets())...)
		if err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(5 * time.Second); child.log.lastLine() == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		}
		child.stop()
		if line := child.log.lastLine(); !strings.HasPrefix(line, "limit ") || (line != "limit none") != c.limited {
			t.Errorf("%s: %q", name, line)
		}
	}
}
