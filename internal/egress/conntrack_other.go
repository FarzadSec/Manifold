//go:build !linux

package egress

func (osSystem) deleteConntrack(bool, []PortForward) error { return nil }
