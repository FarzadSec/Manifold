//go:build linux

package tunnel

import (
	"encoding/json"
	"os"
	"time"
)

// runBalanceHelper drives tunnels and groups as the service's loop does, until standard input ends; what
// comes there before is what the admin saved since.
func runBalanceHelper(m *Manager, in fbGroups) {
	saved := make(chan fbGroups)
	go func() {
		defer close(saved)
		for d := json.NewDecoder(os.Stdin); ; {
			var next fbGroups
			if d.Decode(&next) != nil {
				return
			}
			saved <- next
		}
	}()
	groups, tunnels := time.NewTicker(GroupCheckEvery), time.NewTicker(15*time.Second)
	defer groups.Stop()
	defer tunnels.Stop()
	m.ReconcileGroups(in.Groups)
	for {
		select {
		case next, ok := <-saved:
			if !ok {
				return
			}
			in = next
			m.Reconcile(in.Tunnels)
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
