package tunnel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// AmneziaWG of BackPack 2 grew to 700 MB on a fast path, which ends a relay of 512 MB or 1 GB.
func TestBackPack2IsGivenAShareOfTheServersMemory(t *testing.T) {
	const mib = 1 << 20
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
	for v2, want := range map[bool]bool{true: true, false: false} {
		c, err := startChild(binary, filepath.Join(dir, "t.toml"), "t", childOptions(v2)...)
		if err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(5 * time.Second); c.log.lastLine() == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		}
		c.stop()
		if line := c.log.lastLine(); !strings.HasPrefix(line, "limit ") || (line != "limit none") != want {
			t.Errorf("BackPack 2 %v: %q", v2, line)
		}
	}
}
