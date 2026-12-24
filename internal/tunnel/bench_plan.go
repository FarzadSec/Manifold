package tunnel

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
)

// BenchCandidate is one way the tunnel test links the two servers.
type BenchCandidate struct {
	Key       string `json:"key" example:"reverse:tcpmux"`
	Kind      string `json:"kind" example:"reverse"`
	Transport string `json:"transport,omitempty" example:"tcpmux"`
	Carrier   string `json:"carrier,omitempty" example:""`
	Dialer    string `json:"dialer,omitempty" example:""`
	// Engine is the BackPack release both ends run it on, 0 for a kernel link.
	Engine int `json:"engine,omitempty" example:"2"`
	BenchTuning
}

// BenchCatalogue is every candidate a test can try, in the order it tries them: the kernel links,
// BackPack v2's reverse transports, then its direct carriers dialled each way they allow. Its spoof
// carrier needs addresses to forge, which only the admin can name.
func BenchCatalogue() []BenchCandidate {
	var out []BenchCandidate
	for _, k := range kernelKinds {
		out = append(out, BenchCandidate{Key: k, Kind: k})
	}
	for _, tr := range transportsV2 {
		out = append(out, BenchCandidate{Key: KindReverse + ":" + tr.name, Kind: KindReverse, Transport: tr.name, Engine: EngineV2})
	}
	for _, c := range carriersV2 {
		dialers := []string{RoleServer, RoleClient}
		if c.dialer != "" || c.bothAddrs {
			dialers = []string{c.dialer + c.usual}
		}
		for _, dialer := range dialers {
			if c.name != CarrierSpoof {
				out = append(out, BenchCandidate{Key: KindL3 + ":" + c.name + ":" + dialer, Kind: KindL3, Carrier: c.name, Dialer: dialer, Engine: EngineV2})
			}
		}
	}
	return out
}

// BenchCandidateByKey finds a candidate of the catalogue.
func BenchCandidateByKey(key string) (BenchCandidate, bool) {
	i := slices.IndexFunc(BenchCatalogue(), func(c BenchCandidate) bool { return c.Key == key })
	if i < 0 {
		return BenchCandidate{}, false
	}
	return BenchCatalogue()[i], true
}

// NeedsIPv6 reports whether the candidate's outer packets are IPv6.
func (c BenchCandidate) NeedsIPv6() bool { return ipv6Outer(c.Kind) }

// end is the candidate as an end of no server yet, for what depends on its kind alone.
func (c BenchCandidate) end(role string) Tunnel {
	return Tunnel{Kind: c.Kind, Role: role, Settings: TunnelSettings{Engine: c.Engine, Transport: c.Transport, Carrier: c.Carrier, Dialer: c.Dialer}}
}

// HasInterface reports whether the candidate's ends get a tunnel address, and so an MTU.
func (c BenchCandidate) HasInterface() bool { return c.end(RoleClient).HasInterface() }

// Helpers are the programs the end of role needs beside BackPack before the candidate can run there.
func (c BenchCandidate) Helpers(role string) []string { return HelpersFor(c.end(role)) }

// BenchPortSpan is how many ports a test reserves on each server, from its first port: as many as
// give each /30 of its /24 of tunnel addresses two, and one more to answer on.
const BenchPortSpan = 129

// BenchSlots is how many candidates fit a test's ports and its /24 of tunnel addresses.
const BenchSlots = (BenchPortSpan - 1) / 2

// BenchSlot is where one candidate lives: its interface, ports and tunnel addresses.
type BenchSlot struct {
	N           int
	BenchPort   int
	TunnelPort  int
	ForwardPort int
	Inner4      netip.Prefix
	Inner6      netip.Prefix
}

// BenchSlotAt places the n-th candidate of a test whose ports start at base and whose
// tunnel addresses come from net4 (a /24) and net6 (a /64).
func BenchSlotAt(n, base int, net4, net6 netip.Prefix) (BenchSlot, error) {
	if n < 0 || n >= BenchSlots {
		return BenchSlot{}, fmt.Errorf("tunnel: a test holds at most %d candidates", BenchSlots)
	}
	if !net4.Addr().Is4() || net4.Bits() != 24 || !net6.Addr().Is6() || net6.Bits() != 64 {
		return BenchSlot{}, errors.New("tunnel: a test's tunnel addresses are an IPv4 /24 and an IPv6 /64")
	}
	a4 := net4.Masked().Addr().As4()
	a4[3] = byte(n * 4)
	a6 := net6.Masked().Addr().As16()
	a6[15] = byte(n * 4)
	return BenchSlot{
		N: n, BenchPort: base, TunnelPort: base + 1 + 2*n, ForwardPort: base + 2 + 2*n,
		Inner4: netip.PrefixFrom(netip.AddrFrom4(a4), 30), Inner6: netip.PrefixFrom(netip.AddrFrom16(a6), 126),
	}, nil
}

// BenchSide is one server of a test: its role and how the other reaches it.
type BenchSide struct {
	Role  string
	Addr4 string
	Addr6 string
}

// ErrBenchNoIPv6 skips a candidate whose outer packets need IPv6 on both servers.
var ErrBenchNoIPv6 = errors.New("tunnel: both servers need a public IPv6 address for this kind")

// innerPair gives the origin the second address of a /30 or /126 and the relay the first.
func innerPair(inner netip.Prefix, role string) (local, peer string) {
	first := inner.Masked().Addr().Next()
	second := first.Next()
	if role == RoleServer {
		first, second = second, first
	}
	return netip.PrefixFrom(second, inner.Bits()).String(), first.String()
}

// BuildBenchPair makes this server's end of a candidate and the other's as its mirror;
// the other server builds the same end from the same arguments, so neither dictates one.
func BuildBenchPair(c BenchCandidate, slot BenchSlot, self, peer BenchSide, pairID, token string) (mine, theirs Tunnel, err error) {
	if self.Role != RoleClient && self.Role != RoleServer || peer.Role != Opposite(self.Role) {
		return Tunnel{}, Tunnel{}, errors.New("tunnel: a test needs one origin and one relay")
	}
	if !pairIDPattern.MatchString(pairID) {
		return Tunnel{}, Tunnel{}, errors.New("tunnel: a test end needs a pair id")
	}
	mine = Tunnel{PairID: pairID, Name: "test " + c.Key, Kind: c.Kind, Role: self.Role, Enabled: true, DevName: BenchDevice(slot.N)}
	s := &mine.Settings
	s.Engine = c.Engine
	selfAddr, peerAddr := self.Addr4, peer.Addr4
	if c.NeedsIPv6() {
		selfAddr, peerAddr = self.Addr6, peer.Addr6
		if selfAddr == "" || peerAddr == "" {
			return Tunnel{}, Tunnel{}, ErrBenchNoIPv6
		}
	}
	if selfAddr == "" || peerAddr == "" {
		return Tunnel{}, Tunnel{}, errors.New("tunnel: both servers need a public IPv4 address for this kind")
	}
	switch {
	case IsKernel(c.Kind):
		inner := slot.Inner4
		if c.Kind == KindSIT {
			inner = slot.Inner6
		}
		s.RemoteAddr = peerAddr
		s.LocalIP, s.PeerIP = innerPair(inner, self.Role)
		if c.Kind == KindGRE || c.Kind == KindGRETAP || c.Kind == KindIP6GRE || c.Kind == KindIP6GRETAP {
			// A key of its own keeps the test's link apart from a real GRE link between the same servers.
			s.Key = 0x4d540000 | uint32(slot.N)
		}
	case c.Kind == KindReverse || c.Kind == KindL3:
		s.Transport, s.Carrier, s.Dialer, s.Port, s.Token = c.Transport, c.Carrier, c.Dialer, slot.TunnelPort, token
		if c.HasInterface() {
			s.LocalIP, s.PeerIP = innerPair(slot.Inner4, self.Role)
		} else {
			proto := ProtoBoth
			if c.carriesTCPOnly() {
				proto = ProtoTCP
			}
			s.Forwards = []PortForward{{Listen: strconv.Itoa(slot.ForwardPort), Target: strconv.Itoa(slot.BenchPort), Proto: proto}}
		}
		if mine.namesPeer() {
			s.RemoteAddr = peerAddr
		}
		if c.Transport == TransportNative {
			s.SNI = map[string]string{RoleServer: selfAddr, RoleClient: peerAddr}[self.Role]
		}
	default:
		return Tunnel{}, Tunnel{}, fmt.Errorf("tunnel: %q is not a kind the test knows", c.Kind)
	}
	c.apply(s)
	if mine, err = Normalize(mine); err != nil {
		return Tunnel{}, Tunnel{}, err
	}
	theirs = Mirror(mine, selfAddr)
	theirs.DevName = mine.DevName
	if theirs, err = Normalize(theirs); err != nil {
		return Tunnel{}, Tunnel{}, err
	}
	return mine, theirs, nil
}

// CarriesIPv6Only reports whether the candidate's tunnel addresses are IPv6: the relay then
// forwards its ports only for users who connect to it over IPv6.
func (c BenchCandidate) CarriesIPv6Only() bool { return c.Kind == KindSIT }

// carriesTCPOnly reports whether the candidate has no way for UDP at all.
func (c BenchCandidate) carriesTCPOnly() bool {
	tr, _ := transportOfV2(c.Transport)
	return c.Engine == EngineV2 && tr.managed()
}

// BenchTarget is where the relay's end reaches the origin's test port: through the reverse
// tunnel's forwarded port, or at the origin's tunnel address, which is also pinged.
func BenchTarget(relayEnd Tunnel, benchPort int) (dial, echo string) {
	if relayEnd.MapsPorts() && len(relayEnd.Settings.Forwards) > 0 {
		return net.JoinHostPort("127.0.0.1", relayEnd.Settings.Forwards[0].Listen), ""
	}
	return net.JoinHostPort(relayEnd.Settings.PeerIP, strconv.Itoa(benchPort)), relayEnd.Settings.PeerIP
}
