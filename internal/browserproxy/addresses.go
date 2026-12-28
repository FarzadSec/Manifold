package browserproxy

import (
	"net/netip"
	"sync/atomic"

	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

// uncounted are the addresses an operator told the IP limit never to count, such as an office's.
var uncounted atomic.Pointer[[]netip.Prefix]

// SetIPLimitAllowlist names the addresses the IP limit leaves out, on browsers as on V2Ray.
func SetIPLimitAllowlist(prefixes []netip.Prefix) { uncounted.Store(&prefixes) }

// countedAddress is the address an IP limit counts a browser at: IPv6 by its /64, as the panel's
// IP limit counts V2Ray. False for one that stands for many people or that the operator left out.
func countedAddress(remote string) (netip.Prefix, bool) {
	addr, err := netip.ParseAddr(remote)
	if err != nil || sharedByMany(addr.Unmap()) {
		return netip.Prefix{}, false
	}
	addr = addr.Unmap()
	if list := uncounted.Load(); list != nil {
		for _, prefix := range *list {
			if prefix.Contains(addr) {
				return netip.Prefix{}, false
			}
		}
	}
	bits := 32
	if addr.Is6() {
		bits = 64
	}
	place, _ := addr.Prefix(bits)
	return place, true
}

// crowded reports whether the account's browser on seat, from remote, is at one address more than its
// IP limit allows. Only the browsers before it count where it is new, so of two at once the later loses.
func (s *server) crowded(user User, seat, device, remote string, isNew bool) bool {
	at, counted := countedAddress(remote)
	if user.MaxAddresses <= 0 || !counted {
		return false
	}
	others := map[netip.Prefix]bool{}
	for _, held := range s.seats.Held(user.Name) {
		if held.ID == seat {
			if isNew {
				break
			}
			continue
		}
		if held.Protocol != Protocol || held.Dead || device != "" && held.Device == device {
			continue
		}
		if place, ok := countedAddress(held.Remote); ok {
			others[place] = true
		}
	}
	return !others[at] && len(others) >= user.MaxAddresses
}

// holdToAddresses cuts the account's browsers at the addresses that came after its IP limit was full.
func (s *server) holdToAddresses(user User) {
	if user.MaxAddresses <= 0 {
		return
	}
	kept := map[netip.Prefix]bool{}
	var cut []string
	for _, held := range s.seats.Held(user.Name) {
		place, counted := countedAddress(held.Remote)
		if held.Protocol != Protocol || held.Dead || !counted {
			continue
		}
		if !kept[place] && len(kept) < user.MaxAddresses {
			kept[place] = true
		}
		if !kept[place] {
			cut = append(cut, held.ID)
		}
	}
	s.seats.Cut(cut)
}

// refuseAddress turns away a browser at one address too many: its extension is told that the plan's
// users are all connected, the admin that the IP limit refused it.
func (s *server) refuseAddress(user User, remote string) entry {
	s.refuse(user.Name, remote, seats.ReasonIPLimit)
	return refused(seats.ReasonUserLimit)
}
