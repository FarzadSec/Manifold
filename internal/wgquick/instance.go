// Package wgquick runs WireGuard inbounds on the kernel's WireGuard through
// the standard tools: a wg-quick config per inbound, peers applied with wg set.
package wgquick

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/pathmtu"
	wgutil "github.com/mhsanaei/3x-ui/v3/internal/util/wireguard"
)

// defaultSubnet is where the panel allocates client addresses when an inbound
// names no subnet (service.defaultWireguardBase); the server takes its first host.
const defaultSubnet = "10.0.0.0/24"

// wg-quick's own rule for an interface name.
var interfacePattern = regexp.MustCompile(`^[a-zA-Z0-9_=+.-]{1,15}$`)

// Peer is one account's device on an interface.
type Peer struct {
	Name         string
	PublicKey    string
	PresharedKey string
	AllowedIPs   []netip.Prefix
	// Limit is the account's user limit, counted with its other connections; 0 is none.
	Limit int
}

// Hooks are the commands wg-quick runs around bringing the interface up and down.
type Hooks struct {
	PreUp, PostUp, PreDown, PostDown []string
}

// Instance is the desired state of one WireGuard inbound's interface.
type Instance struct {
	Id         int
	Tag        string
	Interface  string
	ListenPort int
	PrivateKey string
	// Addresses are the interface's own; one of them is IPv4.
	Addresses []netip.Prefix
	MTU       int
	// DNS are the servers the clients' configs name, which stay in reach also on a private network.
	DNS   []string
	Hooks Hooks
	Peers []Peer
}

type inboundSettings struct {
	SecretKey  string `json:"secretKey"`
	MTU        int    `json:"mtu"`
	SubnetIP   string `json:"subnetIp"`
	SubnetCIDR int    `json:"subnetCidr"`
	Interface  string `json:"interface"`
	// Address overrides the first host of the subnet, for a server taken over with another.
	Address  string         `json:"address"`
	DNS      string         `json:"dns"`
	PreUp    string         `json:"preUp"`
	PostUp   string         `json:"postUp"`
	PreDown  string         `json:"preDown"`
	PostDown string         `json:"postDown"`
	Clients  []model.Client `json:"clients"`
}

// DefaultInterface is the interface of an inbound that names none.
func DefaultInterface(inboundID int) string { return fmt.Sprintf("mfwg%d", inboundID) }

// ValidateInterface reports whether name can be a WireGuard interface.
func ValidateInterface(name string) error {
	if !interfacePattern.MatchString(name) {
		return fmt.Errorf("wireguard: %q cannot be an interface name: use 1 to 15 letters, digits or _ = + . -", name)
	}
	return nil
}

func validKey(key string) bool {
	_, ok := wgutil.DecodeConfigKey(key)
	return ok
}

// ParseAddresses reads the interface addresses an inbound names, separated by
// commas. Nothing named is no addresses; a list needs an IPv4 address.
func ParseAddresses(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	hasIPv4 := false
	for _, entry := range strings.Split(list, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(entry)
		if err != nil || prefix.Bits() == 0 {
			return nil, fmt.Errorf("wireguard: %q is not an address like 10.0.0.1/24", entry)
		}
		hasIPv4 = hasIPv4 || prefix.Addr().Is4()
		out = append(out, prefix)
	}
	if len(out) > 0 && !hasIPv4 {
		return nil, errors.New("wireguard: the interface needs an IPv4 address")
	}
	return out, nil
}

// ValidateSettings refuses inbound settings that could not become an interface
// the way they read; InstanceFromInbound itself falls back instead of failing.
func ValidateSettings(settings string) error {
	var parsed inboundSettings
	if err := json.Unmarshal([]byte(settings), &parsed); err != nil {
		return nil
	}
	if name := strings.TrimSpace(parsed.Interface); name != "" {
		if err := ValidateInterface(name); err != nil {
			return err
		}
	}
	_, err := ParseAddresses(parsed.Address)
	return err
}

// serverAddresses are the interface's own: the ones the inbound names, else
// the first host of its subnet.
func serverAddresses(s inboundSettings) []netip.Prefix {
	if named, err := ParseAddresses(s.Address); err == nil && len(named) > 0 {
		return named
	}
	return []netip.Prefix{serverAddress(s)}
}

func hookLines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// ErrHooksNeedFullAdmin refuses settings that would change the commands wg-quick runs as root.
var ErrHooksNeedFullAdmin = errors.New("wireguard: only an account that manages the admins sets the commands the server runs (PreUp, PostUp, PreDown, PostDown)")

// Empty reports whether no command runs around the interface.
func (h Hooks) Empty() bool {
	return len(h.PreUp)+len(h.PostUp)+len(h.PreDown)+len(h.PostDown) == 0
}

func (s inboundSettings) hookTexts() map[string]string {
	return map[string]string{"preUp": s.PreUp, "postUp": s.PostUp, "preDown": s.PreDown, "postDown": s.PostDown}
}

// hookKeyOf names the hook a settings key sets, the way encoding/json matches it: without regard to case.
func hookKeyOf(key string) (string, bool) {
	for _, hook := range []string{"preUp", "postUp", "preDown", "postDown"} {
		if strings.EqualFold(key, hook) {
			return hook, true
		}
	}
	return "", false
}

// KeepStoredHooks returns settings carrying the hook commands of stored in place of their own, for an
// account that may not choose what root runs; a hook naming other commands is refused.
func KeepStoredHooks(settings, stored string) (string, error) {
	root := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(settings), &root); err != nil {
		return "", fmt.Errorf("wireguard: invalid settings: %w", err)
	}
	var kept inboundSettings
	if strings.TrimSpace(stored) != "" {
		if err := json.Unmarshal([]byte(stored), &kept); err != nil {
			return "", fmt.Errorf("wireguard: the stored settings cannot be read: %w", err)
		}
	}
	keep := kept.hookTexts()
	touched := false
	for key, raw := range root {
		hook, isHook := hookKeyOf(key)
		if !isHook {
			continue
		}
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", ErrHooksNeedFullAdmin
		}
		if lines := hookLines(text); len(lines) > 0 && !slices.Equal(lines, hookLines(keep[hook])) {
			return "", ErrHooksNeedFullAdmin
		}
		delete(root, key)
		touched = true
	}
	for hook, text := range keep {
		if len(hookLines(text)) > 0 {
			root[hook], _ = json.Marshal(text)
			touched = true
		}
	}
	if !touched {
		return settings, nil
	}
	out, err := json.MarshalIndent(root, "", "  ")
	return string(out), err
}

// serverAddress is the first host of the subnet the inbound names, else of
// the /24 its first client lives in, else of the default.
func serverAddress(s inboundSettings) netip.Prefix {
	subnet := netip.MustParsePrefix(defaultSubnet)
	explicit, err := netip.ParsePrefix(fmt.Sprintf("%s/%d", strings.TrimSpace(s.SubnetIP), s.SubnetCIDR))
	// A subnet needs room for the server and a client; "ip/0" is a half-filled form.
	if err == nil && explicit.Addr().Is4() && s.SubnetCIDR >= 1 && s.SubnetCIDR <= 30 {
		subnet = explicit.Masked()
	} else if first, ok := firstClientAddress(s.Clients); ok {
		subnet, _ = first.Prefix(24)
	}
	return netip.PrefixFrom(subnet.Addr().Next(), subnet.Bits())
}

func firstClientAddress(clients []model.Client) (netip.Addr, bool) {
	for _, c := range clients {
		for _, entry := range c.AllowedIPs {
			if prefix, ok := parseAllowedIP(entry); ok && prefix.Addr().Is4() && !prefix.Addr().IsUnspecified() {
				return prefix.Addr(), true
			}
		}
	}
	return netip.Addr{}, false
}

// parseAllowedIP reads "10.0.0.2/32" or a bare address, which means that one host.
func parseAllowedIP(entry string) (netip.Prefix, bool) {
	entry = strings.TrimSpace(entry)
	if prefix, err := netip.ParsePrefix(entry); err == nil {
		return prefix.Masked(), true
	}
	if addr, err := netip.ParseAddr(entry); err == nil {
		return netip.PrefixFrom(addr, addr.BitLen()), true
	}
	return netip.Prefix{}, false
}

// InstanceFromInbound derives the interface to run from a WireGuard inbound,
// with one peer per enabled client that has a key and an address. It reports
// false when the inbound cannot be an interface at all.
func InstanceFromInbound(ib *model.Inbound) (Instance, bool) {
	if ib == nil || ib.Protocol != model.WireGuard {
		return Instance{}, false
	}
	var parsed inboundSettings
	if err := json.Unmarshal([]byte(ib.Settings), &parsed); err != nil || !validKey(parsed.SecretKey) {
		return Instance{}, false
	}
	name := strings.TrimSpace(parsed.Interface)
	if name == "" {
		name = DefaultInterface(ib.Id)
	}
	if ValidateInterface(name) != nil || ib.Port <= 0 || ib.Port > 65535 {
		return Instance{}, false
	}
	inst := Instance{
		Id:         ib.Id,
		Tag:        ib.Tag,
		Interface:  name,
		ListenPort: ib.Port,
		PrivateKey: parsed.SecretKey,
		Addresses:  serverAddresses(parsed),
		MTU:        pathmtu.WireGuardMTU(parsed.MTU),
		DNS:        strings.FieldsFunc(parsed.DNS, func(r rune) bool { return r == ',' || r == ' ' }),
		Hooks: Hooks{
			PreUp:    hookLines(parsed.PreUp),
			PostUp:   hookLines(parsed.PostUp),
			PreDown:  hookLines(parsed.PreDown),
			PostDown: hookLines(parsed.PostDown),
		},
	}
	seen := map[string]bool{}
	for _, c := range parsed.Clients {
		if !c.Enable || !validKey(c.PublicKey) || seen[c.PublicKey] {
			continue
		}
		if c.PreSharedKey != "" && !validKey(c.PreSharedKey) {
			continue
		}
		var allowed []netip.Prefix
		for _, entry := range c.AllowedIPs {
			// A client's own 0.0.0.0/0 is what it routes into the tunnel, not what it is.
			if prefix, ok := parseAllowedIP(entry); ok && prefix.Bits() > 0 {
				allowed = append(allowed, prefix)
			}
		}
		if len(allowed) == 0 {
			continue
		}
		seen[c.PublicKey] = true
		inst.Peers = append(inst.Peers, Peer{
			Name:         c.Email,
			PublicKey:    c.PublicKey,
			PresharedKey: c.PreSharedKey,
			AllowedIPs:   allowed,
			Limit:        max(c.UserLimit, 0),
		})
	}
	return inst, true
}

func egressOwner(id int) string { return fmt.Sprintf("wg%d", id) }

func (p Peer) allowedIPs() string {
	return strings.ReplaceAll(joinPrefixes(p.AllowedIPs), ", ", ",")
}

func joinPrefixes(prefixes []netip.Prefix) string {
	parts := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		parts = append(parts, prefix.String())
	}
	return strings.Join(parts, ", ")
}

func (p Peer) fingerprint() string {
	return p.PublicKey + "\x00" + p.PresharedKey + "\x00" + p.allowedIPs()
}

// structuralFingerprint moves with what only bringing the interface down and
// up can apply; peers are applied to the live interface.
func (inst Instance) structuralFingerprint() string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		inst.Interface,
		fmt.Sprint(inst.ListenPort),
		inst.PrivateKey,
		joinPrefixes(inst.Addresses),
		fmt.Sprint(inst.MTU),
		fmt.Sprintf("%q", inst.Hooks),
	}, "\x00")))
	return hex.EncodeToString(sum[:])
}

func (inst Instance) peersByKey() map[string]Peer {
	out := make(map[string]Peer, len(inst.Peers))
	for _, p := range inst.Peers {
		out[p.PublicKey] = p
	}
	return out
}

func sortedKeys(peers map[string]Peer) []string {
	keys := make([]string, 0, len(peers))
	for key := range peers {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// TunnelSubnets are the networks an inbound's interface takes on its host, the
// way InstanceFromInbound reads its settings; nil when they cannot be read.
func TunnelSubnets(settings string) []netip.Prefix {
	var parsed inboundSettings
	if err := json.Unmarshal([]byte(settings), &parsed); err != nil {
		return nil
	}
	addresses := serverAddresses(parsed)
	out := make([]netip.Prefix, 0, len(addresses))
	for _, a := range addresses {
		out = append(out, a.Masked())
	}
	return out
}

// NamesSubnet reports whether the settings fix the interface's network: a subnet other than the
// default the form fills in, named addresses, or clients whose addresses imply it.
func NamesSubnet(settings string) bool {
	var parsed inboundSettings
	if err := json.Unmarshal([]byte(settings), &parsed); err != nil {
		return true
	}
	if _, fromClients := firstClientAddress(parsed.Clients); fromClients || strings.TrimSpace(parsed.Address) != "" {
		return true
	}
	subnet := strings.TrimSpace(parsed.SubnetIP)
	return subnet != "" && serverAddress(parsed).Masked() != netip.MustParsePrefix(defaultSubnet)
}
