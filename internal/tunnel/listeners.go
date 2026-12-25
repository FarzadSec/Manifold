package tunnel

import (
	"encoding/hex"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Listener is a port a program of this server waits on.
type Listener struct {
	Proto string
	Addr  netip.Addr
	Port  int
	inode string
}

// Program names who holds a listener, "" when it cannot be told.
func (l Listener) Program() string {
	pid := l.holder()
	if pid == "" {
		return ""
	}
	name, _ := os.ReadFile(filepath.Join("/proc", pid, "comm"))
	return strings.TrimSpace(string(name))
}

// holder is the process that holds a listener, "" when it cannot be told. It walks every process, so
// it is asked only about a listener that matters.
func (l Listener) holder() string {
	dirs, _ := filepath.Glob("/proc/[0-9]*/fd")
	for _, dir := range dirs {
		fds, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			if link, err := os.Readlink(filepath.Join(dir, fd.Name())); err == nil && link == "socket:["+l.inode+"]" {
				return filepath.Base(filepath.Dir(dir))
			}
		}
	}
	return ""
}

// Own reports whether the address is one BackPack listens on for this panel alone: a health
// forward's or a group's.
func (l Listener) Own() bool {
	for _, p := range []string{"127.77.0.0/16", "169.254.64.0/18"} {
		if netip.MustParsePrefix(p).Contains(l.Addr) {
			return true
		}
	}
	return false
}

// Listeners are the TCP and UDP ports programs of this server wait on.
func Listeners() []Listener { return listenersIn("/proc/net") }

func listenersIn(dir string) []Listener {
	var out []Listener
	for _, table := range []struct{ file, proto, state string }{
		{"tcp", ProtoTCP, "0A"},
		{"tcp6", ProtoTCP, "0A"},
		{"udp", ProtoUDP, "07"},
		{"udp6", ProtoUDP, "07"},
	} {
		raw, err := os.ReadFile(filepath.Join(dir, table.file))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n")[1:] {
			// sl local_address rem_address st tx:rx tr:when retrnsmt uid timeout inode
			f := strings.Fields(line)
			if len(f) < 10 || f[3] != table.state {
				continue
			}
			if at, ok := procAddr(f[1]); ok {
				out = append(out, Listener{Proto: table.proto, Addr: at.Addr(), Port: int(at.Port()), inode: f[9]})
			}
		}
	}
	return out
}

// procAddr reads an address of /proc/net: groups of four bytes, each in the CPU's order, and a port.
func procAddr(text string) (netip.AddrPort, bool) {
	host, port, ok := strings.Cut(text, ":")
	raw, err := hex.DecodeString(host)
	p, perr := strconv.ParseUint(port, 16, 16)
	if !ok || err != nil || perr != nil || len(raw)%4 != 0 {
		return netip.AddrPort{}, false
	}
	for i := 0; i < len(raw); i += 4 {
		slices.Reverse(raw[i : i+4])
	}
	addr, ok := netip.AddrFromSlice(raw)
	return netip.AddrPortFrom(addr.Unmap(), uint16(p)), ok
}

// openConnections counts, by local port, the TCP connections programs of this server have open.
func openConnections() map[int]int {
	out := map[int]int{}
	for _, table := range []string{"tcp", "tcp6"} {
		raw, err := os.ReadFile(filepath.Join("/proc/net", table))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n")[1:] {
			f := strings.Fields(line)
			if len(f) < 10 || f[3] != "01" {
				continue
			}
			if at, ok := procAddr(f[1]); ok {
				out[int(at.Port())]++
			}
		}
	}
	return out
}

// EphemeralFrom is the first port this server's own outgoing connections use.
func EphemeralFrom() int {
	raw, err := os.ReadFile("/proc/sys/net/ipv4/ip_local_port_range")
	if err == nil {
		if f := strings.Fields(string(raw)); len(f) == 2 {
			if n, err := strconv.Atoi(f[0]); err == nil {
				return n
			}
		}
	}
	return 32768
}
