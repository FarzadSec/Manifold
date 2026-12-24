package tunnel

import (
	"fmt"
	"net/netip"
	"strconv"

	"github.com/mhsanaei/3x-ui/v3/internal/egress"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

func tunnelInputOwner(id int) string { return "tp" + strconv.Itoa(id) }

// peerOpening is what the host firewall must let in from the other server for this end to be
// dialled. Only a tunnel that names that server's address has one: the tunnel test sets it.
func (t Tunnel) peerOpening() (egress.InputOpening, bool) {
	peer, err := netip.ParseAddr(t.Settings.PeerAddr)
	ports := t.tunnelPorts()
	if err != nil || len(ports) == 0 {
		return egress.InputOpening{}, false
	}
	o := egress.InputOpening{From: []netip.Addr{peer}, FirstPort: ports[0].port, LastPort: ports[0].port}
	for _, p := range ports {
		o.FirstPort, o.LastPort = min(o.FirstPort, p.port), max(o.LastPort, p.port)
	}
	if t.Settings.Transport == CarrierXDI || t.Settings.Carrier == CarrierXDI {
		o.Protocols = []string{"1"}
	}
	return o, true
}

// openPeersLocked keeps the host firewall open to the other server of each tunnel that names
// it, as the test that measured the tunnel had it, and closes it when the tunnel goes.
func (m *Manager) openPeersLocked() {
	want := map[int]egress.InputOpening{}
	for id, e := range m.entries {
		if o, ok := e.t.peerOpening(); ok && !e.disabled {
			want[id] = o
		}
	}
	if m.peersOpen == nil {
		m.peersOpen = map[int]string{}
	}
	for id := range m.peersOpen {
		if _, ok := want[id]; !ok {
			closeHealthInput(tunnelInputOwner(id))
			delete(m.peersOpen, id)
		}
	}
	for id, o := range want {
		if key := fmt.Sprint(o); key != m.peersOpen[id] || (m.looked && !m.present.Opened(tunnelInputOwner(id), o)) {
			m.peersOpen[id] = key
			if err := openHealthInput(tunnelInputOwner(id), o); err != nil {
				logger.Warning("tunnel ", id, ": letting the other server through the firewall: ", err)
			}
		}
	}
}
