package tunnel

import (
	"os"
	"os/exec"
	"strconv"

	"github.com/shirou/gopsutil/v4/mem"
)

// memoryBudget is what BackPack v2's process is asked to stay within. AmneziaWG's queue holds whatever
// arrives faster than it leaves, 700 MB of it on a fast path, more than a small relay has in all.
func memoryBudget(total uint64) uint64 {
	const mib = 1 << 20
	return min(max(total/8, 64*mib), 256*mib)
}

// childOptions are what a BackPack process is started with; v1 ones run as they always have.
func childOptions(v2 bool) []func(*exec.Cmd) {
	if !v2 {
		return nil
	}
	ram, err := mem.VirtualMemory()
	if err != nil {
		return nil
	}
	limit := "GOMEMLIMIT=" + strconv.FormatUint(memoryBudget(ram.Total), 10)
	return []func(*exec.Cmd){func(cmd *exec.Cmd) { cmd.Env = append(os.Environ(), limit) }}
}
