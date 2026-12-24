package service

import (
	"encoding/json"
	"net/netip"
	"net/url"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

// TrustedInfrastructure lists the addresses of this panel's own servers: both ends of its
// tunnels, its relays and its nodes. Everyone behind a relay arrives from the relay's address,
// so it says nothing about how many devices an account uses, and banning it cuts them all off.
func TrustedInfrastructure() ([]netip.Prefix, error) {
	db := database.GetDB()
	var ends []model.TunnelEnd
	if err := db.Select("settings").Find(&ends).Error; err != nil {
		return nil, err
	}
	var relays []model.TunnelRelay
	if err := db.Select("url").Find(&relays).Error; err != nil {
		return nil, err
	}
	var nodes []string
	if err := db.Model(&model.Node{}).Pluck("address", &nodes).Error; err != nil {
		return nil, err
	}
	var out []netip.Prefix
	add := func(text string) {
		text = strings.Trim(strings.TrimSpace(text), "[]")
		if prefix, err := netip.ParsePrefix(text); err == nil {
			out = append(out, prefix.Masked())
		} else if addr, err := netip.ParseAddr(text); err == nil {
			addr = addr.Unmap()
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	for _, end := range ends {
		var settings tunnel.TunnelSettings
		if json.Unmarshal([]byte(end.Settings), &settings) != nil {
			continue
		}
		for _, text := range []string{settings.RemoteAddr, settings.LocalAddr, settings.PublicAddr, settings.LocalIP, settings.PeerIP} {
			add(text)
		}
	}
	for _, relay := range relays {
		if u, err := url.Parse(relay.Url); err == nil {
			add(u.Hostname())
		}
	}
	for _, address := range nodes {
		add(address)
	}
	return out, nil
}

// DeviceOfIP is what one device counts as: an IPv4 address, or the /64 its IPv6 addresses
// come from, of which it takes new ones as it pleases.
func DeviceOfIP(ip string) string {
	addr, err := netip.ParseAddr(strings.Trim(ip, "[]"))
	if err != nil || addr.Is4() || addr.Is4In6() {
		return ip
	}
	prefix, _ := addr.Prefix(64)
	return prefix.String()
}
