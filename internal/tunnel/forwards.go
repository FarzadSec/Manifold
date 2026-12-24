package tunnel

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"unicode/utf8"
)

// shiftedRangeMax is the longest range a kernel link sends to other ports: each port of it is an
// entry of a map in the relay's rules.
const shiftedRangeMax = 4096

// noteMax bounds a forward's note, in characters.
const noteMax = 80

func switchedOn(forwards []PortForward) []PortForward {
	if !slices.ContainsFunc(forwards, func(f PortForward) bool { return f.Off }) {
		return forwards
	}
	on, _ := splitForwards(forwards)
	return on
}

func splitForwards(forwards []PortForward) (on, off []PortForward) {
	for _, f := range forwards {
		if f.Off {
			off = append(off, f)
		} else {
			on = append(on, f)
		}
	}
	return on, off
}

func namesHosts(s TunnelSettings) bool {
	return reachesMachines(s.Forwards) || reachesMachines(s.ReverseForwards)
}

// reachesMachines reports whether a port that is on goes to a machine behind the far end.
func reachesMachines(forwards []PortForward) bool {
	return slices.ContainsFunc(switchedOn(forwards), func(f PortForward) bool { return f.Host != "" })
}

func hostPort(host, port string) string {
	return net.JoinHostPort(host, port)
}

// forwardsUDPAlone reports whether BackPack can open a tunnel's ports for UDP without TCP: v2 can,
// but for the tables of AmneziaWG and the kernel links, which have no such key.
func forwardsUDPAlone(s TunnelSettings) bool {
	return s.Engine == EngineV2 && s.Carrier != CarrierAWG && !carrierV2(s.Carrier).kernel()
}

// normalizeHost checks the machine a forward names behind the far end. Loopback there is the far
// end itself, and link-local holds the clouds' metadata services, which no port should publish.
func normalizeHost(kind string, s TunnelSettings, raw string) (string, error) {
	raw = strings.Trim(strings.TrimSpace(raw), "[]")
	if raw == "" {
		return "", nil
	}
	host, err := netip.ParseAddr(raw)
	if err != nil || host.Zone() != "" {
		return "", fmt.Errorf("tunnel: the machine %q behind the far end must be an IP address", raw)
	}
	host = host.Unmap()
	withInterface := Tunnel{Kind: kind, Settings: s}.HasInterface()
	switch {
	case host.IsLoopback() && !withInterface:
		return "", nil
	case host.IsLoopback(), host.IsUnspecified(), host.IsMulticast(), host.IsLinkLocalUnicast():
		return "", fmt.Errorf("tunnel: %s cannot be reached behind the far end; leave the address out for the far end itself", host)
	}
	if peer, err := netip.ParseAddr(s.PeerIP); withInterface && err == nil && peer.Is4() != host.Is4() {
		return "", fmt.Errorf("tunnel: %s is of another address family than the tunnel's own addresses", host)
	}
	return host.String(), nil
}

// TargetIn reports whether a forward arrives at any port of these ranges at the far end.
func (f PortForward) TargetIn(ranges ...[2]int) bool {
	at, err := parsePorts(cmp.Or(strings.TrimSpace(f.Target), f.Listen))
	return err == nil && slices.ContainsFunc(ranges, func(r [2]int) bool { return at.low <= r[1] && r[0] <= at.high })
}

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
		note := strings.Join(strings.Fields(f.Note), " ")
		if utf8.RuneCountInString(note) > noteMax {
			return nil, fmt.Errorf("tunnel: a note holds at most %d characters", noteMax)
		}
		if strings.EqualFold(strings.TrimSpace(f.Proto), ProtoESP) {
			if isBackPack(kind) {
				return nil, errors.New("tunnel: ESP needs a kernel link (GRE, IPIP, SIT…); BackPack carries TCP and UDP only")
			}
			if strings.TrimSpace(f.Host) != "" {
				return nil, errors.New("tunnel: ESP goes to the far end itself, not to a machine behind it")
			}
			if esp && !f.Off {
				return nil, errors.New("tunnel: ESP is forwarded twice")
			}
			esp = esp || !f.Off
			out = append(out, PortForward{Proto: ProtoESP, Note: note, Off: f.Off})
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
		host, err := normalizeHost(kind, s, f.Host)
		if err != nil {
			return nil, err
		}
		count := listen.high - listen.low + 1
		if byRules := IsKernel(kind) || (host != "" && !(Tunnel{Kind: kind, Settings: s}).MapsPorts()); byRules && target != listen && count > shiftedRangeMax {
			return nil, fmt.Errorf("tunnel: a range sent to other ports holds at most %d ports, not %d (%s)", shiftedRangeMax, count, listen)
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
		if isBackPack(kind) && count > backPackRangeMax {
			return nil, fmt.Errorf("tunnel: BackPack forwards at most %d ports in one range, not %d (%s)", backPackRangeMax, count, listen)
		}
		if !f.Off {
			if total += count; isBackPack(kind) && total > backPackPortsMax {
				return nil, fmt.Errorf("tunnel: BackPack forwards at most %d ports in all, not %d", backPackPortsMax, total)
			}
			for _, s := range seen {
				if s.r.overlaps(listen) && protosMeet(s.proto, proto) {
					return nil, fmt.Errorf("tunnel: port %s is forwarded twice", listen)
				}
			}
			seen = append(seen, taken{listen, proto})
		}
		fw := PortForward{Listen: listen.String(), Proto: proto, Host: host, Note: note, Off: f.Off}
		if target != listen {
			fw.Target = target.String()
		}
		out = append(out, fw)
	}
	if err := checkCrossings(kind, s, out); err != nil {
		return nil, err
	}
	return out, nil
}

func protosMeet(a, b string) bool {
	return a == b || a == ProtoBoth || b == ProtoBoth
}

// checkCrossings refuses two forwards that reach the far end's tunnel address on one port when one
// of them goes on to another machine from there: the far end could not tell them apart.
func checkCrossings(kind string, s TunnelSettings, forwards []PortForward) error {
	if !(Tunnel{Kind: kind, Settings: s}).HasInterface() {
		return nil
	}
	for _, f := range switchedOn(forwards) {
		if f.Host == "" {
			continue
		}
		through, _ := parsePorts(f.Listen)
		for _, o := range switchedOn(forwards) {
			if o.Host != "" || o.Proto == ProtoESP || !protosMeet(f.Proto, o.Proto) {
				continue
			}
			target := o.Target
			if target == "" {
				target = o.Listen
			}
			if at, err := parsePorts(target); err == nil && at.overlaps(through) {
				return fmt.Errorf("tunnel: port %s goes to port %s of the far end, where port %s crosses on its way to %s; give one of them another port", o.Listen, at, f.Listen, f.Host)
			}
		}
	}
	return nil
}

// PortHold is a port, or range, an end or group takes on its server.
type PortHold struct {
	Low, High int
	// Proto is tcp, udp or both.
	Proto string
}

// Meets reports whether two holds want the same port over the same protocol.
func (h PortHold) Meets(o PortHold) bool {
	return h.Low <= o.High && o.Low <= h.High && protosMeet(h.Proto, o.Proto)
}

// Holds are the ports an end listens on, each with the protocols it takes there. BackPack opens
// every port of a tunnel for what any one of them needs.
func (t Tunnel) Holds() []PortHold {
	var out []PortHold
	for _, p := range t.tunnelPorts() {
		out = append(out, PortHold{p.port, p.port, p.proto})
	}
	exposed := t.Exposed()
	all := ""
	if isBackPack(t.Kind) {
		all = opensFor(t, exposed)
	}
	for _, f := range exposed {
		r, err := parsePorts(f.Listen)
		if err != nil || f.Proto == ProtoESP {
			continue
		}
		proto := f.Proto
		if all != "" {
			proto = all
		}
		out = append(out, PortHold{r.low, r.high, proto})
	}
	return out
}

// opensFor is what BackPack opens every one of a tunnel's ports for: v1 always takes TCP, but for
// its udp transport, and UDP once any port wants it; v2 takes what the ports need between them.
func opensFor(t Tunnel, forwards []PortForward) string {
	udp := acceptsUDP(forwards)
	tcp := slices.ContainsFunc(forwards, func(f PortForward) bool { return f.Proto != ProtoUDP })
	switch {
	case t.Kind == KindReverse && t.Settings.Transport == "udp":
		return ProtoUDP
	case udp && !tcp && forwardsUDPAlone(t.Settings):
		return ProtoUDP
	case udp:
		return ProtoBoth
	}
	return ProtoTCP
}

// NeedsNewPorts reports whether a tunnel's forwards name machines behind the far end, which a panel
// before 0.28 does not know.
func NeedsNewPorts(t Tunnel) bool { return namesHosts(t.Settings) }

// RestartsBackPack reports whether going from one set of settings to another restarts the BackPack
// of this end, which reads its ports only when it starts.
func RestartsBackPack(from, to Tunnel) bool {
	if !isBackPack(from.Kind) {
		return false
	}
	runsOn := func(t Tunnel) string {
		beside, _ := certificateFiles(t)
		return renderBackPack(t) + renderReturn(t) + beside.fingerprint()
	}
	return runsOn(from) != runsOn(to)
}
