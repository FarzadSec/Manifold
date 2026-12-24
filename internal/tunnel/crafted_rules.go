package tunnel

import (
	"cmp"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// craftedPort is the tunnel port of an end whose packets BackPack makes itself, 0 for any
// other: it has rules on the host that keep the kernel from answering those packets.
func (t Tunnel) craftedPort() int {
	if name := cmp.Or(t.Settings.Transport, t.Settings.Carrier); IsKernel(t.Kind) || name != CarrierPCK && name != CarrierSNI {
		return 0
	}
	return t.Settings.Port
}

// CraftedListen is the port such an end waits on, 0 when it dials or is of another kind.
func (t Tunnel) CraftedListen() int {
	if dialerOf(t) == t.Role {
		return 0
	}
	return t.craftedPort()
}

// clearCraftedRules takes away the rules BackPack made for these ports. Stopped by a signal it
// ends before it has done so, and they would go on dropping what a later tunnel there sends.
func clearCraftedRules(ports ...int) {
	for _, tool := range []string{"iptables", "ip6tables"} {
		for _, table := range []string{"filter", "raw", "mangle"} {
			out, err := host.run(tool, "-w", "5", "-t", table, "-S")
			if err != nil {
				continue
			}
			for _, line := range strings.Split(out, "\n") {
				if rule := strings.Fields(strings.ReplaceAll(line, `"`, "")); craftedFor(rule, ports) {
					_, _ = host.run(tool, append([]string{"-w", "5", "-t", table, "-D"}, rule[1:]...)...)
				}
			}
		}
	}
}

func craftedFor(rule []string, ports []int) bool {
	if len(rule) < 2 || rule[0] != "-A" {
		return false
	}
	ours, crafted := false, false
	for i := 1; i+1 < len(rule); i++ {
		switch rule[i] {
		case "--comment":
			crafted = strings.HasPrefix(rule[i+1], "backpack-")
		case "--sport", "--dport":
			port, err := strconv.Atoi(rule[i+1])
			ours = ours || err == nil && slices.Contains(ports, port)
		}
	}
	return ours && crafted
}

var tomlPort = regexp.MustCompile(`:(\d{2,5})"`)

// configuredPorts are the ports the BackPack configurations in dir name.
func configuredPorts(dir string) []int {
	var out []int
	configs, _ := filepath.Glob(filepath.Join(dir, "*.toml"))
	for _, path := range configs {
		raw, _ := os.ReadFile(path)
		for _, m := range tomlPort.FindAllStringSubmatch(string(raw), -1) {
			if port, err := strconv.Atoi(m[1]); err == nil && !slices.Contains(out, port) {
				out = append(out, port)
			}
		}
	}
	return out
}
