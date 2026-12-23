//go:build linux

package tunnel

import (
	"bufio"
	"encoding/json"
	"os"
	"time"
)

// runBalanceHelper drives the groups as the service's loop does, until standard input ends.
func runBalanceHelper(m *Manager, groups []Group) {
	next := make(chan []Group)
	go func() {
		defer close(next)
		s := bufio.NewScanner(os.Stdin)
		for s.Scan() {
			var g []Group
			if json.Unmarshal(s.Bytes(), &g) == nil {
				next <- g
			}
		}
	}()
	tick := time.NewTicker(GroupCheckEvery)
	defer tick.Stop()
	m.ReconcileGroups(groups)
	for {
		select {
		case g, ok := <-next:
			if !ok {
				return
			}
			groups = g
			m.ReconcileGroups(groups)
		case <-m.Changed():
			m.ReconcileGroups(groups)
		case <-tick.C:
			m.ReconcileGroups(groups)
		}
	}
}
