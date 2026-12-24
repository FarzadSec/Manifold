//go:build linux

package tunnel

import (
	"io"
	"os"
	"time"
)

// runBalanceHelper drives tunnels and groups as the service's loop does, until standard input ends.
func runBalanceHelper(m *Manager, in fbGroups) {
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(ended)
	}()
	groups, tunnels := time.NewTicker(GroupCheckEvery), time.NewTicker(15*time.Second)
	defer groups.Stop()
	defer tunnels.Stop()
	m.ReconcileGroups(in.Groups)
	for {
		select {
		case <-ended:
			return
		case <-tunnels.C:
			if len(in.Tunnels) > 0 {
				m.Reconcile(in.Tunnels)
			}
		case <-m.Changed():
		case <-groups.C:
		}
		m.ReconcileGroups(in.Groups)
	}
}
