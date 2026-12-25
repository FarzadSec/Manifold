package service

import (
	"encoding/json"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

// TrustedInfrastructure lists this panel's own tunnel ends, relays and nodes. Everyone behind a
// relay arrives from its address, so a ban would cut them all off.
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

// cloudflareRanges are where Cloudflare connects to origins from (www.cloudflare.com/ips), and where
// the visitors of its WARP come from: many people at each address.
var cloudflareRanges = func() (out []netip.Prefix) {
	for _, text := range []string{
		"173.245.48.0/20", "103.21.244.0/22", "103.22.200.0/22", "103.31.4.0/22", "141.101.64.0/18", "108.162.192.0/18", "190.93.240.0/20", "188.114.96.0/20",
		"197.234.240.0/22", "198.41.128.0/17", "162.158.0.0/15", "104.16.0.0/13", "104.24.0.0/14", "172.64.0.0/13", "131.0.72.0/22",
		"2400:cb00::/32", "2606:4700::/32", "2803:f800::/32", "2405:b500::/32", "2405:8100::/32", "2a06:98c0::/29", "2c0f:f248::/32",
	} {
		out = append(out, netip.MustParsePrefix(text))
	}
	return out
}()

// FrontProxies lists the proxies known to stand in front of inbounds: Cloudflare's, and those the
// admin named as trusted.
func FrontProxies() []netip.Prefix {
	out := slices.Clone(cloudflareRanges)
	named, err := (&SettingService{}).GetTrustedProxyCIDRs()
	if err != nil {
		return out
	}
	for text := range strings.SplitSeq(named, ",") {
		text = strings.TrimSpace(text)
		if prefix, err := netip.ParsePrefix(text); err == nil && prefix.Bits() > 0 {
			// Trusting everybody names nobody.
			out = append(out, prefix.Masked())
		} else if addr, err := netip.ParseAddr(text); err == nil {
			addr = addr.Unmap()
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return out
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
