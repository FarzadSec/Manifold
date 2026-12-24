// Package tunnel links this server to another one: kernel GRE, IPIP and SIT
// links, and BackPack's reverse and layer-3 tunnels, with the ports the relay
// side forwards to this side through them.
package tunnel

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Kinds of tunnel. The first six are kernel links, the last two run BackPack.
const (
	KindGRE       = "gre"
	KindGRETAP    = "gretap"
	KindIP6GRE    = "ip6gre"
	KindIP6GRETAP = "ip6gretap"
	KindIPIP      = "ipip"
	KindSIT       = "sit"
	KindReverse   = "reverse"
	KindL3        = "l3"
)

// The two ends: the client is the panel that serves the accounts, the server
// is the relay users connect to, which forwards its ports to the client.
const (
	RoleClient = "client"
	RoleServer = "server"
)

// The BackPack releases a tunnel can run. Tunnels saved before 0.28 name none and stay on
// v1.8.5, the only one with their direct transports, l3 udp and quic carriers and pck interface.
const (
	EngineV1 = 0
	EngineV2 = 2
)

// The tuning profiles of BackPack v2; throughput is for the kcp transport alone.
const (
	PresetBalance    = "balance"
	PresetTurbo      = "turbo"
	PresetAggressive = "aggressive"
	PresetThroughput = "throughput"
)

const (
	NATMasquerade = "masquerade"
	NATPreserve   = "preserve"
)

const (
	ProtoTCP  = "tcp"
	ProtoUDP  = "udp"
	ProtoBoth = "both"
	// ProtoESP is IPsec's IP protocol 50: no port, and only a kernel link carries it.
	ProtoESP = "esp"
)

var (
	kernelKinds = []string{KindGRE, KindGRETAP, KindIP6GRE, KindIP6GRETAP, KindIPIP, KindSIT}
	// Reverse transports and layer-3 carriers of BackPack v1.8; spoof needs forged-source settings it does not take here.
	reverseTransports = []string{"tcp", "tcpmux", "stealth", "ws", "wsmux", "wss", "wssmux", "kcp", "quic", "udp", "pck", "xdi"}
	l3Carriers        = []string{"udp", "quic", "pck", "sni", "xdi"}
	// directTransports are those of BackPack's direct tunnel, where the side with the ports dials.
	directTransports = []string{"tcp", "stealth", "ws", "wss"}
)

// TunnelSettings is the JSON a tunnel row keeps; each kind reads the fields it needs.
type TunnelSettings struct {
	// LocalAddr binds the outer packets to one of this server's addresses; empty lets the route choose.
	LocalAddr string `json:"localAddr,omitempty" example:"203.0.113.10"`
	// RemoteAddr is the other server's public address, or the relay's host for a reverse client.
	RemoteAddr string `json:"remoteAddr,omitempty" example:"198.51.100.7"`
	// PublicAddr is how the other side reaches this server; empty means the detected public address.
	PublicAddr string `json:"publicAddr,omitempty" example:"203.0.113.10"`
	// PeerAddr is the other server's IP address when this server's firewall is to let that
	// server reach the tunnel port; a tunnel made from a tunnel test has it.
	PeerAddr string `json:"peerAddr,omitempty" example:"198.51.100.7"`
	LocalIP  string `json:"localIp,omitempty" example:"10.80.0.2/30"`
	PeerIP   string `json:"peerIp,omitempty" example:"10.80.0.1"`
	MTU      int    `json:"mtu,omitempty" example:"1476"`
	TTL      int    `json:"ttl,omitempty" example:"255"`
	Key      uint32 `json:"key,omitempty" example:"0"`

	Transport string `json:"transport,omitempty" example:"tcpmux"`
	Carrier   string `json:"carrier,omitempty" example:"udp"`
	// Port is where the listening side of a BackPack tunnel waits for the other.
	Port  int    `json:"port,omitempty" example:"8443"`
	Token string `json:"token,omitempty" example:"3f9c..."`
	// Dialer says which role opens a BackPack tunnel; the other one listens on Port.
	Dialer        string `json:"dialer,omitempty" example:"server"`
	ProxyProtocol bool   `json:"proxyProtocol,omitempty" example:"false"`

	// Engine is the BackPack release this end runs; both ends must run the same one.
	Engine int `json:"engine,omitempty" example:"2"`
	// Preset names the engine's tuning profile; empty is turbo.
	Preset string `json:"preset,omitempty" example:"turbo"`
	// Encryption wraps the stream transports; both ends must name the same mode.
	Encryption string `json:"encryption,omitempty" example:"stealth"`
	// Splash pads the first records of each connection; it needs TLS or an encryption.
	Splash bool `json:"splash,omitempty" example:"false"`
	// Stripe is how many sockets carry one tunnel connection on tcp and tcpmux; 0 is off.
	Stripe int `json:"stripe,omitempty" example:"0"`
	// FECData and FECParity add parity packets to a datagram carrier; both ends must agree.
	FECData   int `json:"fecData,omitempty" example:"0"`
	FECParity int `json:"fecParity,omitempty" example:"0"`
	// FECAuth signs every packet of the error correction, so a forged one is dropped.
	FECAuth bool `json:"fecAuth,omitempty" example:"false"`
	// SNI is the name the tunnel's TLS shows: the cover site of vision, the certificate's of xhttp, native and masque.
	SNI string `json:"sni,omitempty" example:"www.microsoft.com"`
	// CoverPorts are chameleon's own ports for sudoku, entropy and stealth+; empty puts every cover on Port.
	CoverPorts []int `json:"coverPorts,omitempty"`
	// Spoof shapes the packets of the spoof carrier.
	Spoof *SpoofSettings `json:"spoof,omitempty"`

	Forwards []PortForward `json:"forwards,omitempty"`
	// ReverseForwards are the ports the client end exposes and sends to the server end.
	ReverseForwards []PortForward `json:"reverseForwards,omitempty"`
	NAT             string        `json:"nat,omitempty" example:"masquerade"`
}

// SpoofSettings is how the spoof carrier's packets look and which addresses they claim to come from.
type SpoofSettings struct {
	// Profile is what a packet passes for: udp, icmp, tcp, icmpv6, proto58, ipip or gre.
	Profile string `json:"profile,omitempty" example:"udp"`
	// Stealth pads every packet and varies its TTL, DSCP and source port.
	Stealth bool `json:"stealth,omitempty" example:"false"`
	// Sources are the addresses this end claims; empty keeps its real one. PeerSources are the other end's.
	Sources     []string `json:"sources,omitempty" example:"192.0.2.44"`
	PeerSources []string `json:"peerSources,omitempty" example:"192.0.2.45"`
}

// PortForward is one port, or range, one end exposes and sends to the other: the server
// end's Forwards, or the client end's ReverseForwards.
type PortForward struct {
	Listen string `json:"listen" example:"443"`
	Target string `json:"target,omitempty" example:"2096"`
	Proto  string `json:"proto,omitempty" example:"tcp"`
}

// Tunnel is one end of a tunnel as the engines run it.
type Tunnel struct {
	ID       int
	PairID   string
	Name     string
	Kind     string
	Role     string
	Enabled  bool
	Settings TunnelSettings
	// DevName replaces the interface name the id gives, for the tunnel test's ends.
	DevName string
}

// Exposed are the forwards this end listens on and sends through the tunnel to the other end.
func (t Tunnel) Exposed() []PortForward {
	if t.Role == RoleServer {
		return t.Settings.Forwards
	}
	return t.Settings.ReverseForwards
}

// dialerOf is the role that opens a BackPack tunnel; reverse ends saved before either side
// could dial name none, and their client end dialled.
func dialerOf(t Tunnel) string {
	switch {
	case t.Settings.Dialer != "":
		return t.Settings.Dialer
	case t.Kind == KindL3:
		return RoleServer
	}
	return RoleClient
}

// ReachedByOther reports whether the other end needs this server's address to reach it.
func (t Tunnel) ReachedByOther() bool {
	return t.namesBothEnds() || (isBackPack(t.Kind) && dialerOf(t) != t.Role)
}

// namesBothEnds reports whether each end is set up with the other's address, whoever sends first.
func (t Tunnel) namesBothEnds() bool {
	return IsKernel(t.Kind) || (t.onV2() && t.Kind == KindL3 && carrierV2(t.Settings.Carrier).bothAddrs)
}

// namesPeer reports whether this end is set up with the other server's address.
func (t Tunnel) namesPeer() bool {
	return t.namesBothEnds() || (isBackPack(t.Kind) && dialerOf(t) == t.Role)
}

func (t Tunnel) onV2() bool { return t.Settings.Engine == EngineV2 && isBackPack(t.Kind) }

// IsKernel reports whether the kind is a kernel link.
func IsKernel(kind string) bool { return slices.Contains(kernelKinds, kind) }

func isBackPack(kind string) bool { return kind == KindReverse || kind == KindL3 }

// HasInterface reports whether this end has an interface with an address to probe.
func (t Tunnel) HasInterface() bool {
	return IsKernel(t.Kind) || (t.Kind == KindL3 && (!t.onV2() || t.Settings.Carrier != CarrierPCK))
}

// MapsPorts reports whether BackPack itself carries the relay's ports to the client end's loopback,
// with no interface between the two: a reverse tunnel, or v2's pck carrier.
func (t Tunnel) MapsPorts() bool { return isBackPack(t.Kind) && !t.HasInterface() }

// Device is the interface of this end; Linux allows 15 bytes, and BackPack's AmneziaWG wants a
// name that starts with bpawg.
func (t Tunnel) Device() string {
	awg := t.onV2() && t.Kind == KindL3 && t.Settings.Carrier == CarrierAWG
	switch {
	case t.DevName != "" && awg:
		return "bpawg" + t.DevName
	case t.DevName != "":
		return t.DevName
	case awg:
		return fmt.Sprintf("bpawg%d", t.ID)
	case t.Kind == KindL3:
		return fmt.Sprintf("mfbp%d", t.ID)
	}
	return fmt.Sprintf("mft%d", t.ID)
}

func ipv6Outer(kind string) bool { return kind == KindIP6GRE || kind == KindIP6GRETAP }

// Opposite is the other end's role.
func Opposite(role string) string {
	if role == RoleServer {
		return RoleClient
	}
	return RoleServer
}

// NewToken returns a random secret for a BackPack tunnel.
func NewToken() string {
	raw := make([]byte, 24)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

// NewPairID names both ends of one tunnel.
func NewPairID() string {
	raw := make([]byte, 12)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

var (
	pairIDPattern = regexp.MustCompile(`^[a-f0-9]{8,64}$`)
	tokenPattern  = regexp.MustCompile(`^[A-Za-z0-9._~-]{16,128}$`)
	hostPattern   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,62}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,62}[A-Za-z0-9])?)*$`)
)

// Normalize fills defaults and checks one end before it is saved or run.
func Normalize(t Tunnel) (Tunnel, error) {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" || len(t.Name) > 64 || strings.ContainsFunc(t.Name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return t, errors.New("tunnel: a name is 1 to 64 printable characters")
	}
	if t.PairID == "" {
		t.PairID = NewPairID()
	}
	if !pairIDPattern.MatchString(t.PairID) {
		return t, fmt.Errorf("tunnel: pair id %q is not hex", t.PairID)
	}
	t.Kind = strings.ToLower(strings.TrimSpace(t.Kind))
	if !IsKernel(t.Kind) && !isBackPack(t.Kind) {
		return t, fmt.Errorf("tunnel: kind %q is not one of %s", t.Kind, strings.Join(append(slices.Clone(kernelKinds), KindReverse, KindL3), ", "))
	}
	if t.Role != RoleClient && t.Role != RoleServer {
		return t, fmt.Errorf("tunnel: role %q must be %s or %s", t.Role, RoleClient, RoleServer)
	}
	s := &t.Settings
	var err error
	if s.PublicAddr = strings.TrimSpace(s.PublicAddr); s.PublicAddr != "" && !validHost(s.PublicAddr) {
		return t, fmt.Errorf("tunnel: public address %q is not an address or host name", s.PublicAddr)
	}
	if s.Engine != EngineV1 && s.Engine != EngineV2 {
		return t, fmt.Errorf("tunnel: BackPack engine %d is not one this panel has; it may come from a newer one", s.Engine)
	}
	if s.PeerAddr = strings.TrimSpace(s.PeerAddr); s.PeerAddr != "" {
		if _, err := netip.ParseAddr(s.PeerAddr); err != nil {
			return t, fmt.Errorf("tunnel: the other server's address %q must be an IP address", s.PeerAddr)
		}
	}
	switch {
	case IsKernel(t.Kind):
		err = normalizeKernel(t.Kind, s)
	case s.Engine == EngineV2:
		err = normalizeV2(t.Kind, t.Role, s)
	case t.Kind == KindReverse:
		err = normalizeReverse(t.Role, s)
	default:
		err = normalizeL3(t.Role, s)
	}
	if err != nil {
		return t, err
	}
	if !t.onV2() {
		s.clearV2()
	}
	if s.Forwards, err = normalizeForwards(t.Kind, *s, s.Forwards); err != nil {
		return t, err
	}
	if s.ReverseForwards, err = normalizeForwards(t.Kind, *s, s.ReverseForwards); err != nil {
		return t, err
	}
	if len(s.ReverseForwards) == 0 {
		s.ReverseForwards = nil
	}
	if t.onV2() {
		if err := checkV2Ports(t); err != nil {
			return t, err
		}
	} else if hasReturn(t) && s.Dialer == RoleClient {
		if _, ok := returnTransport(t); !ok {
			return t, fmt.Errorf("tunnel: the client end's ports travel through a second tunnel it dials, which BackPack builds over tcp, stealth, ws or wss; with %q let the relay dial, or choose tcp, tcpmux, stealth, ws, wsmux, wss or wssmux", s.Transport)
		}
	}
	return t, checkTunnelPortsFree(t)
}

// checkTunnelPortsFree refuses a forward on a port BackPack itself listens on, at either end.
func checkTunnelPortsFree(t Tunnel) error {
	for _, role := range []string{RoleServer, RoleClient} {
		end := t
		end.Role = role
		for _, f := range end.Exposed() {
			r, err := parsePorts(f.Listen)
			if err != nil {
				continue
			}
			for _, p := range end.tunnelPorts() {
				if r.low <= p.port && p.port <= r.high {
					return fmt.Errorf("tunnel: port %d carries the tunnel itself on %s and cannot be forwarded there", p.port, endName(role))
				}
			}
		}
	}
	return nil
}

func endName(role string) string {
	if role == RoleServer {
		return "the relay"
	}
	return "the client end"
}

func validHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	return len(host) <= 253 && hostPattern.MatchString(host)
}

func normalizeKernel(kind string, s *TunnelSettings) error {
	s.RemoteAddr = strings.TrimSpace(s.RemoteAddr)
	remote, err := netip.ParseAddr(s.RemoteAddr)
	if err != nil {
		return fmt.Errorf("tunnel: the other server's address %q must be an IP address", s.RemoteAddr)
	}
	if remote.Is6() != ipv6Outer(kind) || remote.Is4In6() {
		return fmt.Errorf("tunnel: a %s link needs an IPv%s address for the other server", kind, map[bool]string{true: "6", false: "4"}[ipv6Outer(kind)])
	}
	if s.LocalAddr = strings.TrimSpace(s.LocalAddr); s.LocalAddr != "" {
		local, err := netip.ParseAddr(s.LocalAddr)
		if err != nil || local.Is6() != remote.Is6() {
			return fmt.Errorf("tunnel: this server's address %q must be an IP address of the same family as the other's", s.LocalAddr)
		}
	}
	if err := normalizeInner(kind, s); err != nil {
		return err
	}
	if s.MTU != 0 && (s.MTU < 576 || s.MTU > 9000) {
		return fmt.Errorf("tunnel: MTU %d must be 0 for the default or between 576 and 9000", s.MTU)
	}
	if s.TTL == 0 {
		s.TTL = 255
	}
	if s.TTL < 1 || s.TTL > 255 {
		return fmt.Errorf("tunnel: TTL %d must be between 1 and 255", s.TTL)
	}
	if s.Key != 0 && kind != KindGRE && kind != KindGRETAP && kind != KindIP6GRE && kind != KindIP6GRETAP {
		return fmt.Errorf("tunnel: only GRE links carry a key, not %s", kind)
	}
	switch s.NAT {
	case "":
		s.NAT = NATMasquerade
	case NATMasquerade, NATPreserve:
	default:
		return fmt.Errorf("tunnel: NAT mode %q must be %s or %s", s.NAT, NATMasquerade, NATPreserve)
	}
	s.Transport, s.Carrier, s.Port, s.Token, s.Dialer, s.ProxyProtocol = "", "", 0, "", "", false
	return nil
}

// normalizeInner checks the two tunnel addresses: this end's prefix and the peer inside it.
func normalizeInner(kind string, s *TunnelSettings) error {
	local, err := netip.ParsePrefix(strings.TrimSpace(s.LocalIP))
	if err != nil {
		return fmt.Errorf("tunnel: this end's tunnel address %q must be an address with a prefix, such as 10.80.0.2/30", s.LocalIP)
	}
	peer, err := netip.ParseAddr(strings.TrimSpace(s.PeerIP))
	if err != nil {
		return fmt.Errorf("tunnel: the other end's tunnel address %q is not an IP address", s.PeerIP)
	}
	switch {
	case kind == KindSIT && !local.Addr().Is6():
		return errors.New("tunnel: a SIT link carries IPv6, so its tunnel addresses must be IPv6")
	case kind == KindIPIP && !local.Addr().Is4():
		return errors.New("tunnel: an IPIP link carries IPv4, so its tunnel addresses must be IPv4")
	case local.Addr().Is4() != peer.Is4():
		return errors.New("tunnel: both tunnel addresses must be of one family")
	case local.Addr().Is4() && local.Bits() > 30, local.Addr().Is6() && local.Bits() > 126:
		return fmt.Errorf("tunnel: prefix %s leaves no room for the other end", local)
	case !local.Masked().Contains(peer) || peer == local.Addr():
		return fmt.Errorf("tunnel: the other end's address %s must be another address inside %s", peer, local.Masked())
	}
	s.LocalIP, s.PeerIP = local.String(), peer.String()
	return nil
}

func normalizeBackPack(s *TunnelSettings) error {
	if s.Port < 1 || s.Port > 65535 {
		return fmt.Errorf("tunnel: the tunnel port %d must be between 1 and 65535", s.Port)
	}
	if s.Token = strings.TrimSpace(s.Token); s.Token == "" {
		s.Token = NewToken()
	}
	if !tokenPattern.MatchString(s.Token) {
		return errors.New("tunnel: a token is 16 to 128 letters, digits or . _ ~ -")
	}
	return nil
}

func normalizeReverse(role string, s *TunnelSettings) error {
	if err := normalizeDialer(s, RoleClient); err != nil {
		return err
	}
	switch {
	case s.Dialer == RoleServer && !slices.Contains(directTransports, s.Transport):
		return fmt.Errorf("tunnel: when the relay dials, BackPack carries the tunnel over tcp, stealth, ws or wss, not %q", s.Transport)
	case !slices.Contains(reverseTransports, s.Transport):
		return fmt.Errorf("tunnel: transport %q must be one of %s", s.Transport, strings.Join(reverseTransports, ", "))
	}
	if err := normalizeBackPack(s); err != nil {
		return err
	}
	s.RemoteAddr = strings.TrimSpace(s.RemoteAddr)
	switch {
	case s.Dialer == role && role == RoleClient && !validHost(s.RemoteAddr):
		return fmt.Errorf("tunnel: the relay's address %q must be an IP address or a host name", s.RemoteAddr)
	case s.Dialer == role && !validHost(s.RemoteAddr):
		return fmt.Errorf("tunnel: the side that dials needs the other server's address, not %q", s.RemoteAddr)
	case s.ProxyProtocol && s.Dialer == RoleServer:
		return errors.New("tunnel: BackPack sends the PROXY protocol only when the client end dials")
	}
	// BackPack v1.8.5 ignores proxy_protocol on these transports and says so in its log.
	if slices.Contains([]string{"ws", "wss", "udp"}, s.Transport) {
		s.ProxyProtocol = false
	}
	s.LocalAddr, s.LocalIP, s.PeerIP, s.MTU, s.TTL, s.Key, s.Carrier, s.NAT = "", "", "", 0, 0, 0, "", ""
	return nil
}

func normalizeDialer(s *TunnelSettings, fallback string) error {
	if s.Dialer == "" {
		s.Dialer = fallback
	}
	if s.Dialer != RoleClient && s.Dialer != RoleServer {
		return fmt.Errorf("tunnel: the dialling side %q must be %s or %s", s.Dialer, RoleClient, RoleServer)
	}
	return nil
}

func normalizeL3(role string, s *TunnelSettings) error {
	if !slices.Contains(l3Carriers, s.Carrier) {
		return fmt.Errorf("tunnel: carrier %q must be one of %s", s.Carrier, strings.Join(l3Carriers, ", "))
	}
	if err := normalizeBackPack(s); err != nil {
		return err
	}
	if err := normalizeDialer(s, RoleServer); err != nil {
		return err
	}
	s.RemoteAddr = strings.TrimSpace(s.RemoteAddr)
	if s.Dialer == role && !validHost(s.RemoteAddr) {
		return fmt.Errorf("tunnel: the side that dials needs the other server's address, not %q", s.RemoteAddr)
	}
	if err := normalizeInner(KindL3, s); err != nil {
		return err
	}
	if s.MTU != 0 && (s.MTU < 576 || s.MTU > 9000) {
		return fmt.Errorf("tunnel: MTU %d must be 0 for the default or between 576 and 9000", s.MTU)
	}
	s.LocalAddr, s.TTL, s.Key, s.Transport, s.NAT, s.ProxyProtocol = "", 0, 0, "", "", false
	return nil
}

type portRange struct{ low, high int }

func parsePorts(raw string) (portRange, error) {
	low, high, isRange := strings.Cut(strings.TrimSpace(raw), "-")
	a, err := strconv.Atoi(strings.TrimSpace(low))
	if err != nil || a < 1 || a > 65535 {
		return portRange{}, fmt.Errorf("tunnel: %q is not a port or range of ports", raw)
	}
	b := a
	if isRange {
		if b, err = strconv.Atoi(strings.TrimSpace(high)); err != nil || b <= a || b > 65535 {
			return portRange{}, fmt.Errorf("tunnel: %q is not a port or range of ports", raw)
		}
	}
	return portRange{a, b}, nil
}

func (r portRange) String() string {
	if r.low == r.high {
		return strconv.Itoa(r.low)
	}
	return fmt.Sprintf("%d-%d", r.low, r.high)
}

func (r portRange) overlaps(o portRange) bool { return r.low <= o.high && o.low <= r.high }

// normalizeForwards checks one direction's forwards for a tunnel's settings; the reverse tunnel's
// udp transport exposes its ports over UDP alone, so it takes only UDP and reads both as UDP.
func normalizeForwards(kind string, s TunnelSettings, in []PortForward) ([]PortForward, error) {
	udpTransport := kind == KindReverse && s.Transport == "udp"
	out := make([]PortForward, 0, len(in))
	type taken struct {
		r     portRange
		proto string
	}
	var seen []taken
	esp := false
	total := 0
	for _, f := range in {
		if strings.EqualFold(strings.TrimSpace(f.Proto), ProtoESP) {
			if isBackPack(kind) {
				return nil, errors.New("tunnel: ESP needs a kernel link (GRE, IPIP, SIT…); BackPack carries TCP and UDP only")
			}
			if esp {
				return nil, errors.New("tunnel: ESP is forwarded twice")
			}
			esp = true
			out = append(out, PortForward{Proto: ProtoESP})
			continue
		}
		listen, err := parsePorts(f.Listen)
		if err != nil {
			return nil, err
		}
		target := listen
		if strings.TrimSpace(f.Target) != "" {
			if target, err = parsePorts(f.Target); err != nil {
				return nil, err
			}
		}
		if target.high-target.low != listen.high-listen.low {
			return nil, fmt.Errorf("tunnel: %s and %s are ranges of different sizes", listen, target)
		}
		if IsKernel(kind) && listen.low != listen.high && target != listen {
			return nil, fmt.Errorf("tunnel: a kernel link forwards a range %s to the same ports only", listen)
		}
		proto := strings.ToLower(strings.TrimSpace(f.Proto))
		if proto == "" {
			proto = ProtoTCP
		}
		if proto != ProtoTCP && proto != ProtoUDP && proto != ProtoBoth {
			return nil, fmt.Errorf("tunnel: protocol %q must be tcp, udp or both", f.Proto)
		}
		switch {
		case udpTransport && proto == ProtoTCP:
			return nil, fmt.Errorf("tunnel: BackPack's udp transport carries UDP only, so %s cannot be forwarded as TCP; write %s/udp or choose another transport", listen, listen)
		case udpTransport:
			proto = ProtoUDP
		case isBackPack(kind) && proto == ProtoUDP && !forwardsUDPAlone(s):
			return nil, errors.New("tunnel: a BackPack tunnel forwards TCP, or TCP and UDP together, not UDP alone")
		}
		if count := listen.high - listen.low + 1; isBackPack(kind) && count > backPackRangeMax {
			return nil, fmt.Errorf("tunnel: BackPack forwards at most %d ports in one range, not %d (%s)", backPackRangeMax, count, listen)
		}
		if total += listen.high - listen.low + 1; isBackPack(kind) && total > backPackPortsMax {
			return nil, fmt.Errorf("tunnel: BackPack forwards at most %d ports in all, not %d", backPackPortsMax, total)
		}
		for _, s := range seen {
			if s.r.overlaps(listen) && (s.proto == proto || s.proto == ProtoBoth || proto == ProtoBoth) {
				return nil, fmt.Errorf("tunnel: port %s is forwarded twice", listen)
			}
		}
		seen = append(seen, taken{listen, proto})
		fw := PortForward{Listen: listen.String(), Proto: proto}
		if target != listen {
			fw.Target = target.String()
		}
		out = append(out, fw)
	}
	return out, nil
}

// forwardsUDPAlone reports whether BackPack can open a tunnel's ports for UDP without TCP: v2 can,
// but for the tables of AmneziaWG and the kernel links, which have no such key.
func forwardsUDPAlone(s TunnelSettings) bool {
	return s.Engine == EngineV2 && s.Carrier != CarrierAWG && !carrierV2(s.Carrier).kernel()
}

type tunnelPort struct {
	port  int
	proto string
}

// tunnelPorts are the ports BackPack listens on at this end, in order: the side that does not
// dial holds the tunnel port, and the return tunnel's port beside it.
func (t Tunnel) tunnelPorts() []tunnelPort {
	s := t.Settings
	if t.onV2() {
		return t.tunnelPortsV2()
	}
	if !isBackPack(t.Kind) || dialerOf(t) == t.Role {
		return nil
	}
	proto := ProtoTCP
	switch {
	case t.Kind == KindL3 && s.Carrier != "pck" && s.Carrier != "sni":
		proto = ProtoUDP
	case t.Kind == KindReverse && dialerOf(t) == RoleClient && slices.Contains([]string{"kcp", "quic", "udp"}, s.Transport):
		proto = ProtoUDP
	}
	ports := []tunnelPort{{s.Port, proto}}
	if hasReturn(t) {
		ports = append(ports, tunnelPort{ReturnPort(s.Port), ProtoTCP})
	}
	return ports
}

// ListenPorts returns every port this end listens on, with its protocol, so
// that no inbound is given one of them.
func (t Tunnel) ListenPorts() map[int]string {
	ports := map[int]string{}
	for _, p := range t.tunnelPorts() {
		ports[p.port] = p.proto
	}
	for _, f := range t.Exposed() {
		r, err := parsePorts(f.Listen)
		if err != nil || f.Proto == ProtoESP {
			continue
		}
		for p := r.low; p <= r.high; p++ {
			ports[p] = f.Proto
		}
	}
	return ports
}

// Mirror returns the other end of t, with the sides swapped: what one end
// calls local the other calls remote. publicAddr is how that end reaches this one.
func Mirror(t Tunnel, publicAddr string) Tunnel {
	s := t.Settings
	m := TunnelSettings{
		MTU: s.MTU, TTL: s.TTL, Key: s.Key, Transport: s.Transport, Carrier: s.Carrier, Port: s.Port,
		Token: s.Token, Dialer: s.Dialer, ProxyProtocol: s.ProxyProtocol, NAT: s.NAT,
		Forwards: slices.Clone(s.Forwards), ReverseForwards: slices.Clone(s.ReverseForwards),
		Engine: s.Engine, Preset: s.Preset, Encryption: s.Encryption, Splash: s.Splash, Stripe: s.Stripe,
		FECData: s.FECData, FECParity: s.FECParity, FECAuth: s.FECAuth, SNI: s.SNI, CoverPorts: slices.Clone(s.CoverPorts),
	}
	if s.Spoof != nil {
		m.Spoof = &SpoofSettings{
			Profile: s.Spoof.Profile, Stealth: s.Spoof.Stealth,
			Sources: slices.Clone(s.Spoof.PeerSources), PeerSources: slices.Clone(s.Spoof.Sources),
		}
	}
	if t.HasInterface() {
		local, _ := netip.ParsePrefix(s.LocalIP)
		m.LocalIP = netip.PrefixFrom(mustAddr(s.PeerIP), local.Bits()).String()
		m.PeerIP = local.Addr().String()
	}
	if t.ReachedByOther() {
		m.RemoteAddr = publicAddr
		if s.Transport == TransportNative && s.SNI != "" {
			m.RemoteAddr = s.SNI
		}
	}
	if _, err := netip.ParseAddr(publicAddr); s.PeerAddr != "" && err == nil {
		m.PeerAddr = publicAddr
	}
	return Tunnel{PairID: t.PairID, Name: t.Name, Kind: t.Kind, Role: Opposite(t.Role), Enabled: true, Settings: m}
}

func mustAddr(raw string) netip.Addr {
	addr, _ := netip.ParseAddr(raw)
	return addr
}

// PairingScheme marks a pairing code: the other end of a tunnel, ready to import.
const PairingScheme = "manifold-tunnel://"

type pairing struct {
	Version  int            `json:"v"`
	PairID   string         `json:"pairId"`
	Name     string         `json:"name"`
	Kind     string         `json:"kind"`
	Role     string         `json:"role"`
	Settings TunnelSettings `json:"settings"`
}

// pairingVersionMax is the newest pairing code this panel reads.
const pairingVersionMax = 3

// pairingVersion is 2 for a reverse tunnel an older panel would run wrongly: one the relay
// dials, or one with client end ports. Such a panel refuses a code of version 2. Version 3 is an
// end on BackPack v2, which a panel before 0.28 would run on the v1 release it has.
func pairingVersion(t Tunnel) int {
	if t.onV2() {
		return 3
	}
	if t.Kind == KindReverse && (dialerOf(t) == RoleServer || len(t.Settings.ReverseForwards) > 0) {
		return 2
	}
	return 1
}

// PairingCode encodes the other end of t for the server that will run it.
func PairingCode(t Tunnel, publicAddr string) (string, error) {
	other := Mirror(t, publicAddr)
	if _, err := Normalize(other); err != nil {
		return "", fmt.Errorf("tunnel: the other end would not be valid: %w", err)
	}
	raw, err := json.Marshal(pairing{Version: pairingVersion(other), PairID: other.PairID, Name: other.Name, Kind: other.Kind, Role: other.Role, Settings: other.Settings})
	if err != nil {
		return "", err
	}
	return PairingScheme + base64URL(raw), nil
}

// ParsePairingCode reads a code another panel made into this end of the tunnel.
func ParsePairingCode(code string) (Tunnel, error) {
	body, ok := strings.CutPrefix(strings.TrimSpace(code), PairingScheme)
	if !ok {
		return Tunnel{}, fmt.Errorf("tunnel: a pairing code starts with %s", PairingScheme)
	}
	raw, err := decodeBase64URL(body)
	if err != nil {
		return Tunnel{}, errors.New("tunnel: the pairing code is damaged")
	}
	var p pairing
	if err := json.Unmarshal(raw, &p); err != nil || p.Version < 1 || p.Version > pairingVersionMax {
		return Tunnel{}, errors.New("tunnel: the pairing code is damaged or from a newer panel")
	}
	return Normalize(Tunnel{PairID: p.PairID, Name: p.Name, Kind: p.Kind, Role: p.Role, Enabled: true, Settings: p.Settings})
}

func base64URL(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

func decodeBase64URL(text string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(strings.TrimSpace(text), "="))
}
