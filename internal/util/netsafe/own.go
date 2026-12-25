package netsafe

import (
	"net"
	"net/netip"
	"sync"
	"time"
)

const ownAddressesFor = 30 * time.Second

var own struct {
	sync.Mutex
	interfaces map[netip.Addr]bool
	readAt     time.Time
	public     netip.Addr
}

// SetPublicAddress names the address this server is reached at where no interface carries it, as
// behind a cloud provider's NAT.
func SetPublicAddress(ip string) {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return
	}
	own.Lock()
	defer own.Unlock()
	own.public = addr.Unmap()
}

// interfaceAddrs is what the system says; tests substitute their own.
var interfaceAddrs = net.InterfaceAddrs

// IsOwnAddress reports an address of this server, public or not. What is sent there never leaves the
// machine, so the firewall between its services and the internet does not see it.
func IsOwnAddress(addr netip.Addr) bool {
	addr = addr.Unmap().WithZone("")
	own.Lock()
	defer own.Unlock()
	if now := time.Now(); own.interfaces == nil || now.Sub(own.readAt) >= ownAddressesFor {
		if addrs, err := interfaceAddrs(); err == nil {
			own.interfaces, own.readAt = make(map[netip.Addr]bool, len(addrs)), now
			for _, a := range addrs {
				if prefix, err := netip.ParsePrefix(a.String()); err == nil {
					own.interfaces[prefix.Addr().Unmap().WithZone("")] = true
				}
			}
		}
	}
	return own.interfaces[addr] || addr == own.public
}
