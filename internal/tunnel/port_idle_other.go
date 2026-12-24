//go:build !linux

package tunnel

// PortIdle is for tunnels, which run on Linux alone.
func PortIdle(int) bool { return true }
