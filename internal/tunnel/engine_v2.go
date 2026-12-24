package tunnel

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// Transports and carriers only BackPack v2 has. The HTTPS family runs its tcp engine on
// loopback behind a helper program; the last four carriers are tables of their own in its file.
const (
	TransportNative = "native"
	TransportXHTTP  = "xhttp"
	TransportVision = "vision"

	TransportChameleon = "chameleon"
	// defaultCover is the site whose TLS vision shows when none is chosen, BackPack's first suggestion.
	defaultCover = "www.microsoft.com"

	CarrierPCK     = "pck"
	CarrierSNI     = "sni"
	CarrierXDI     = "xdi"
	CarrierSpoof   = "spoof"
	CarrierMASQUE  = "masque"
	CarrierAWG     = "awg"
	CarrierFOUGRE  = "fou-gre"
	CarrierGUEIPIP = "gue-ipip"
	CarrierXGRE    = "xgre"
)

// Encryptions of the stream transports, as BackPack names them; none is "".
const (
	EncryptionStealth     = "stealth"
	EncryptionStealthPlus = "stealth+"
	EncryptionScrap       = "scrap"
)

// transportV2 is one reverse transport of BackPack v2: how its file names it and what may be set on it.
type transportV2 struct {
	name string
	// engine is the transport the file names and mode the encryption that makes this one of it.
	engine, mode string
	// listens is the protocol the relay's tunnel port takes.
	listens     string
	encryptions []string
	// splash needs an encryption unless the transport has TLS of its own.
	splash, tls, stripe, proxy, proof bool
	// helpers are the programs the relay end and the client end run beside BackPack.
	helpers [2]string
}

func (t transportV2) managed() bool { return t.helpers[0] != "" }

var (
	shaped  = []string{EncryptionStealth, EncryptionStealthPlus}
	dressed = []string{EncryptionStealth, EncryptionStealthPlus, EncryptionScrap}
)

// transportsV2 is in the order the form offers them.
var transportsV2 = []transportV2{
	{name: "tcp", listens: ProtoTCP, encryptions: dressed, splash: true, stripe: true, proxy: true, proof: true},
	{name: "tcpmux", listens: ProtoTCP, encryptions: dressed, splash: true, stripe: true, proxy: true, proof: true},
	{name: "stealth", listens: ProtoTCP, proxy: true},
	{name: "ws", listens: ProtoTCP, encryptions: shaped, splash: true, proof: true},
	{name: "wsmux", listens: ProtoTCP, encryptions: shaped, splash: true, proxy: true, proof: true},
	{name: "wss", listens: ProtoTCP, encryptions: shaped, splash: true, tls: true, proof: true},
	{name: "wssmux", listens: ProtoTCP, encryptions: shaped, splash: true, tls: true, proxy: true, proof: true},
	{name: TransportNative, engine: "tcp", listens: ProtoTCP, encryptions: shaped, proxy: true, helpers: [2]string{HelperSingBox, HelperNaive}},
	{name: TransportXHTTP, engine: "tcp", listens: ProtoTCP, encryptions: shaped, proxy: true, helpers: [2]string{HelperXray, HelperXray}},
	{name: TransportVision, engine: "tcp", listens: ProtoTCP, encryptions: shaped, proxy: true, helpers: [2]string{HelperXray, HelperXray}},
	{name: "kcp", listens: ProtoUDP, proxy: true},
	{name: "quic", listens: ProtoUDP, proxy: true},
	{name: "udp", listens: ProtoBoth, proof: true},
	{name: "pck", listens: ProtoTCP, proxy: true},
	{name: "xdi", listens: ProtoUDP, proxy: true},
	{name: "sudoku", engine: "tcpmux", mode: "sudoku", listens: ProtoTCP, stripe: true, proxy: true, proof: true},
	{name: "ledger", engine: "tcpmux", mode: "ledger", listens: ProtoTCP, stripe: true, proxy: true, proof: true},
	{name: "tide", engine: "tcpmux", mode: "tide", listens: ProtoTCP, proxy: true, proof: true},
	{name: TransportChameleon, engine: "tcpmux", mode: "chameleon", listens: ProtoTCP, stripe: true, proxy: true, proof: true},
}

// fileTransport is the transport BackPack's file names.
func (t transportV2) fileTransport() string {
	if t.engine != "" {
		return t.engine
	}
	return t.name
}

func (t transportV2) muxed() bool { return strings.HasSuffix(t.fileTransport(), "mux") || t.kcp() }

// kcp reports whether a transport is BackPack's KCP, over UDP, crafted TCP segments or ICMP.
func (t transportV2) kcp() bool { return t.name == "kcp" || t.name == "pck" || t.name == "xdi" }

// carrierOfV2 is one direct carrier of BackPack v2.
type carrierOfV2 struct {
	name string
	// dialer is the only role that can open it, "" when either can; usual is the one a new tunnel takes.
	dialer, usual string
	// bothAddrs carriers are set up with each end's address on the other.
	bothAddrs bool
	// listens is the protocol of the tunnel port, "" for a carrier without one.
	listens string
	// datagram carriers take error correction.
	datagram bool
	// mtu is what a tunnel that names none gets, as BackPack's Setup writes it.
	mtu      int
	mtuRange [2]int
}

// kernel reports whether BackPack only sets up a link of the kernel's, from its [kernel] table.
func (c carrierOfV2) kernel() bool {
	return c.name == CarrierFOUGRE || c.name == CarrierGUEIPIP || c.name == CarrierXGRE
}

// carriersV2 is in the order the form offers them.
var carriersV2 = []carrierOfV2{
	{name: CarrierPCK, dialer: RoleServer, listens: ProtoTCP},
	{name: CarrierSNI, usual: RoleServer, listens: ProtoTCP, datagram: true, mtu: 1400, mtuRange: [2]int{576, 9000}},
	{name: CarrierXDI, usual: RoleServer, listens: ProtoUDP, datagram: true, mtu: 1400, mtuRange: [2]int{576, 9000}},
	{name: CarrierSpoof, usual: RoleServer, bothAddrs: true, listens: ProtoUDP, datagram: true, mtu: 1400, mtuRange: [2]int{576, 9000}},
	{name: CarrierMASQUE, dialer: RoleClient, listens: ProtoUDP, datagram: true, mtu: 1400, mtuRange: [2]int{576, 9000}},
	{name: CarrierAWG, usual: RoleClient, listens: ProtoUDP, mtu: 1280, mtuRange: [2]int{1280, 1380}},
	{name: CarrierFOUGRE, usual: RoleServer, bothAddrs: true, listens: ProtoUDP, mtu: 1380, mtuRange: [2]int{576, 9000}},
	{name: CarrierGUEIPIP, usual: RoleServer, bothAddrs: true, listens: ProtoUDP, mtu: 1380, mtuRange: [2]int{576, 9000}},
	{name: CarrierXGRE, usual: RoleServer, bothAddrs: true, mtu: 1472, mtuRange: [2]int{576, 9000}},
}

func transportOfV2(name string) (transportV2, bool) {
	i := slices.IndexFunc(transportsV2, func(t transportV2) bool { return t.name == name })
	if i < 0 {
		return transportV2{}, false
	}
	return transportsV2[i], true
}

// carrierV2 is the carrier of that name, or a zero one.
func carrierV2(name string) carrierOfV2 {
	if i := slices.IndexFunc(carriersV2, func(c carrierOfV2) bool { return c.name == name }); i >= 0 {
		return carriersV2[i]
	}
	return carrierOfV2{}
}

func namesOf[T any](list []T, name func(T) string) string {
	out := make([]string, len(list))
	for i, item := range list {
		out[i] = name(item)
	}
	return strings.Join(out, ", ")
}

var spoofProfiles = []string{"udp", "icmp", "tcp", "icmpv6", "proto58", "ipip", "gre"}

// sniPattern is a DNS name of at least two labels, which is what a certificate or a TLS hello names.
var sniPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

// derivedTokenMin keeps a secret that certificates and keys are made from out of reach of
// guessing: their public halves are shown to whoever connects.
const derivedTokenMin = 32

// clearV2 drops what only a BackPack v2 tunnel has, so another end keeps nothing it does not use.
func (s *TunnelSettings) clearV2() {
	s.Engine, s.Preset, s.Encryption, s.Splash, s.Stripe = EngineV1, "", "", false, 0
	s.FECData, s.FECParity, s.FECAuth, s.SNI, s.CoverPorts, s.Spoof = 0, 0, false, "", nil, nil
}

func normalizeV2(kind, role string, s *TunnelSettings) error {
	if err := normalizeBackPack(s); err != nil {
		return err
	}
	if len(s.Token) < derivedTokenMin {
		return fmt.Errorf("tunnel: a BackPack 2 tunnel's token is at least %d characters; let the panel make one", derivedTokenMin)
	}
	s.RemoteAddr = strings.TrimSpace(s.RemoteAddr)
	if s.Preset == "" {
		s.Preset = PresetTurbo
	}
	presets := []string{PresetBalance, PresetTurbo, PresetAggressive}
	if kind == KindReverse && s.Transport == "kcp" {
		presets = append(presets, PresetThroughput)
	}
	if !slices.Contains(presets, s.Preset) {
		return fmt.Errorf("tunnel: preset %q must be one of %s; throughput is for kcp alone", s.Preset, strings.Join(presets, ", "))
	}
	if kind == KindReverse {
		return normalizeReverseV2(role, s)
	}
	return normalizeL3V2(role, s)
}

func normalizeReverseV2(role string, s *TunnelSettings) error {
	tr, ok := transportOfV2(s.Transport)
	if !ok {
		return fmt.Errorf("tunnel: transport %q must be one of %s", s.Transport, namesOf(transportsV2, func(t transportV2) string { return t.name }))
	}
	if err := normalizeDialer(s, RoleClient); err != nil {
		return err
	}
	if s.Dialer != RoleClient {
		return errors.New("tunnel: BackPack 2 has no reverse tunnel the relay dials; let the client end dial, or choose a direct carrier such as pck")
	}
	if role == RoleClient && !validHost(s.RemoteAddr) {
		return fmt.Errorf("tunnel: the relay's address %q must be an IP address or a host name", s.RemoteAddr)
	}
	if role == RoleServer {
		s.RemoteAddr = ""
	}
	if a, err := netip.ParseAddr(s.RemoteAddr); err == nil && !a.Is4() && (s.Transport == "pck" || s.Transport == "xdi") {
		return fmt.Errorf("tunnel: %s works over IPv4 only, so %s cannot be reached with it", s.Transport, s.RemoteAddr)
	}
	switch s.Encryption = strings.ToLower(strings.TrimSpace(s.Encryption)); {
	case s.Encryption == "" || s.Encryption == "none":
		s.Encryption = ""
	case !slices.Contains(tr.encryptions, s.Encryption):
		if len(tr.encryptions) == 0 {
			return fmt.Errorf("tunnel: %s takes no extra encryption", s.Transport)
		}
		return fmt.Errorf("tunnel: %s can be wrapped in %s, not %q", s.Transport, strings.Join(tr.encryptions, ", "), s.Encryption)
	}
	if s.Splash && (!tr.splash || (!tr.tls && s.Encryption == "")) {
		return errors.New("tunnel: splash pads encrypted records: it needs wss, wssmux, or an encryption on tcp, tcpmux, ws or wsmux")
	}
	if s.Stripe != 0 && !tr.stripe {
		return fmt.Errorf("tunnel: %s cannot spread a connection over several sockets; tcp, tcpmux, sudoku, ledger and chameleon can", s.Transport)
	}
	if s.Stripe != 0 && (s.Stripe < 2 || s.Stripe > 32) {
		return fmt.Errorf("tunnel: a connection is spread over 2 to 32 sockets, not %d", s.Stripe)
	}
	if !tr.proxy {
		s.ProxyProtocol = false
	}
	if s.Transport != "kcp" {
		s.FECData, s.FECParity = 0, 0
	}
	s.FECAuth = false
	if err := checkFEC(s); err != nil {
		return err
	}
	if err := normalizeSNI(s, role); err != nil {
		return err
	}
	if err := normalizeCoverPorts(s); err != nil {
		return err
	}
	s.LocalIP, s.PeerIP, s.LocalAddr, s.MTU, s.TTL, s.Key, s.Carrier, s.NAT, s.Spoof = "", "", "", 0, 0, 0, "", "", nil
	return nil
}

// normalizeLocalAddr keeps this server's own address only where BackPack can be bound to it.
func normalizeLocalAddr(s *TunnelSettings, used bool) error {
	if s.LocalAddr = strings.TrimSpace(s.LocalAddr); s.LocalAddr == "" || !used {
		s.LocalAddr = ""
		return nil
	}
	if local, err := netip.ParseAddr(s.LocalAddr); err != nil || !local.Is4() {
		return fmt.Errorf("tunnel: this server's address %q must be an IPv4 address", s.LocalAddr)
	}
	return nil
}

// normalizeSNI checks the name a transport's TLS shows; those that show none keep none.
func normalizeSNI(s *TunnelSettings, role string) error {
	s.SNI = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s.SNI), "."))
	switch {
	case s.Carrier == CarrierSNI || s.Carrier == CarrierMASQUE || s.Transport == TransportXHTTP:
		if s.SNI != "" && !sniPattern.MatchString(s.SNI) {
			return fmt.Errorf("tunnel: %q is not a domain name", s.SNI)
		}
	case s.Transport == TransportVision:
		if s.SNI == "" {
			s.SNI = defaultCover
		}
		if !sniPattern.MatchString(s.SNI) {
			return fmt.Errorf("tunnel: the cover site %q must be the domain of a site with TLS 1.3, such as %s", s.SNI, defaultCover)
		}
	case s.Transport == TransportNative:
		// The certificate names the address the client end dials, so both ends must know it.
		if role == RoleClient {
			s.SNI = strings.ToLower(s.RemoteAddr)
		}
		if !validHost(s.SNI) {
			return errors.New("tunnel: native needs the relay's address as the client end dials it, since its certificate names it")
		}
	default:
		s.SNI = ""
	}
	return nil
}

func normalizeCoverPorts(s *TunnelSettings) error {
	if s.Transport != TransportChameleon || len(s.CoverPorts) == 0 {
		s.CoverPorts = nil
		return nil
	}
	if len(s.CoverPorts) != len(coversWithPorts) {
		return fmt.Errorf("tunnel: chameleon takes %d ports of its own (for %s) or none", len(coversWithPorts), strings.Join(coversWithPorts, ", "))
	}
	for i, p := range s.CoverPorts {
		if p < 1 || p > 65535 || p == s.Port || slices.Contains(s.CoverPorts[:i], p) {
			return fmt.Errorf("tunnel: chameleon's port %d must be a port of its own, apart from the tunnel's %d", p, s.Port)
		}
	}
	return nil
}

func checkFEC(s *TunnelSettings) error {
	switch {
	case s.FECData == 0 && s.FECParity == 0:
		s.FECAuth = false
	case s.FECData < 1 || s.FECParity < 1 || s.FECParity >= s.FECData || s.FECData+s.FECParity > 256:
		return fmt.Errorf("tunnel: error correction sends some parity packets for more data packets, such as 10 and 3, not %d and %d", s.FECParity, s.FECData)
	}
	return nil
}

func normalizeL3V2(role string, s *TunnelSettings) error {
	c := carrierV2(s.Carrier)
	if c.name == "" {
		if s.Carrier == "udp" || s.Carrier == "quic" {
			return fmt.Errorf("tunnel: BackPack 2 no longer has the %s carrier; awg is the nearest, encrypted and over UDP", s.Carrier)
		}
		return fmt.Errorf("tunnel: carrier %q must be one of %s", s.Carrier, namesOf(carriersV2, func(c carrierOfV2) string { return c.name }))
	}
	if err := normalizeDialer(s, c.usual+c.dialer); err != nil {
		return err
	}
	if c.dialer != "" && s.Dialer != c.dialer {
		return fmt.Errorf("tunnel: with %s it is %s that dials", s.Carrier, endName(c.dialer))
	}
	if c.kernel() || c.bothAddrs {
		s.Dialer = c.usual
	}
	needsPeer := Tunnel{Kind: KindL3, Role: role, Settings: *s}.namesPeer()
	if !needsPeer {
		s.RemoteAddr = ""
	}
	remote, ipErr := netip.ParseAddr(s.RemoteAddr)
	switch {
	case !needsPeer:
	case c.bothAddrs && (ipErr != nil || !remote.Is4()):
		return fmt.Errorf("tunnel: %s needs the other server's IPv4 address on both ends, not %q", s.Carrier, s.RemoteAddr)
	case s.Carrier == CarrierAWG && ipErr != nil:
		return fmt.Errorf("tunnel: AmneziaWG dials an IP address, not %q", s.RemoteAddr)
	case (s.Carrier == CarrierPCK || s.Carrier == CarrierSNI || s.Carrier == CarrierXDI) && ipErr == nil && !remote.Is4():
		return fmt.Errorf("tunnel: %s works over IPv4 only, so %s cannot be reached with it", s.Carrier, s.RemoteAddr)
	case !validHost(s.RemoteAddr):
		return fmt.Errorf("tunnel: the side that dials needs the other server's address, not %q", s.RemoteAddr)
	}
	if err := normalizeLocalAddr(s, c.kernel() || s.Carrier == CarrierSNI); err != nil {
		return err
	}
	if s.Carrier == CarrierPCK {
		s.LocalIP, s.PeerIP, s.MTU = "", "", 0
	} else {
		if err := normalizeInner(KindL3, s); err != nil {
			return err
		}
		if s.MTU != 0 && (s.MTU < c.mtuRange[0] || s.MTU > c.mtuRange[1]) {
			return fmt.Errorf("tunnel: MTU %d must be 0 for the default or between %d and %d with %s", s.MTU, c.mtuRange[0], c.mtuRange[1], s.Carrier)
		}
		if (c.kernel() || s.Carrier == CarrierAWG) && !strings.Contains(s.LocalIP, ".") {
			return fmt.Errorf("tunnel: %s carries IPv4, so its tunnel addresses must be IPv4", s.Carrier)
		}
	}
	switch {
	case s.Carrier == CarrierXGRE:
	case s.Carrier == CarrierFOUGRE && s.Key > 0xffffff:
		return fmt.Errorf("tunnel: the key of fou-gre is at most %d", 0xffffff)
	case s.Carrier != CarrierFOUGRE:
		s.Key = 0
	}
	if !c.datagram {
		s.FECData, s.FECParity, s.FECAuth = 0, 0, false
	}
	if err := checkFEC(s); err != nil {
		return err
	}
	s.Transport = ""
	if err := normalizeSNI(s, role); err != nil {
		return err
	}
	if err := normalizeSpoof(s); err != nil {
		return err
	}
	s.TTL, s.NAT, s.ProxyProtocol, s.Encryption, s.Splash, s.Stripe, s.CoverPorts = 0, "", false, "", false, 0, nil
	return nil
}

func normalizeSpoof(s *TunnelSettings) error {
	if s.Carrier != CarrierSpoof {
		s.Spoof = nil
		return nil
	}
	sp := SpoofSettings{}
	if s.Spoof != nil {
		sp = *s.Spoof
	}
	if sp.Profile = strings.ToLower(strings.TrimSpace(sp.Profile)); sp.Profile == "" {
		sp.Profile = "udp"
	}
	if !slices.Contains(spoofProfiles, sp.Profile) {
		return fmt.Errorf("tunnel: a forged packet passes for one of %s, not %q", strings.Join(spoofProfiles, ", "), sp.Profile)
	}
	var err error
	if sp.Sources, err = ipv4List(sp.Sources); err != nil {
		return err
	}
	if sp.PeerSources, err = ipv4List(sp.PeerSources); err != nil {
		return err
	}
	s.Spoof = &sp
	return nil
}

func ipv4List(in []string) ([]string, error) {
	var out []string
	for _, raw := range in {
		if raw = strings.TrimSpace(raw); raw == "" {
			continue
		}
		a, err := netip.ParseAddr(raw)
		if err != nil || !a.Is4() || a.IsUnspecified() || a.IsMulticast() {
			return nil, fmt.Errorf("tunnel: the forged source %q must be an IPv4 address", raw)
		}
		if !slices.Contains(out, a.String()) {
			out = append(out, a.String())
		}
	}
	if len(out) > 32 {
		return nil, errors.New("tunnel: at most 32 forged sources are used in turn")
	}
	return out, nil
}

// TCPOnly reports whether a tunnel has no way for the relay's UDP: v2's HTTPS transports have none.
func (t Tunnel) TCPOnly() bool {
	tr, _ := transportOfV2(t.Settings.Transport)
	return t.onV2() && t.Kind == KindReverse && tr.managed()
}

// checkV2Ports refuses ports a v2 tunnel cannot carry, once the forwards are read.
func checkV2Ports(t Tunnel) error {
	s := t.Settings
	if t.TCPOnly() && acceptsUDP(s.Forwards) {
		return fmt.Errorf("tunnel: %s carries TCP only; forward UDP through another tunnel, or choose another transport", s.Transport)
	}
	if hasReturn(t) {
		if a, err := netip.ParseAddr(s.RemoteAddr); err == nil && !a.Is4() {
			return errors.New("tunnel: the client end's ports travel through a second tunnel of BackPack's pck, which works over IPv4 only")
		}
	}
	return nil
}

// tunnelPortsV2 are the ports BackPack v2 listens on at this end: the tunnel's, chameleon's own ones
// and the return tunnel's. A link between two addresses takes its port on both ends.
func (t Tunnel) tunnelPortsV2() []tunnelPort {
	s := t.Settings
	c := carrierV2(s.Carrier)
	if !t.namesBothEnds() && dialerOf(t) == t.Role {
		return nil
	}
	proto := c.listens
	if t.Kind == KindReverse {
		tr, _ := transportOfV2(s.Transport)
		proto = tr.listens
	}
	if proto == "" {
		return nil
	}
	ports := []tunnelPort{{s.Port, proto}}
	for _, p := range s.CoverPorts {
		ports = append(ports, tunnelPort{p, ProtoTCP})
	}
	if hasReturn(t) {
		ports = append(ports, tunnelPort{ReturnPort(s.Port), ProtoTCP})
	}
	return ports
}
