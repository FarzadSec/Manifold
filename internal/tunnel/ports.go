package tunnel

import (
	"fmt"
	"regexp"
	"strings"
)

// BackPack refuses a configuration past these (internal/tunnel/portmap in v1.8.5).
const (
	backPackRangeMax = 1024
	backPackPortsMax = 4096
)

var portListSeparators = regexp.MustCompile(`[,;\s]+`)

// ParsePortList reads the ports field of the tunnel form: items such as 443, 2053-2096/both,
// 51820/udp, 443:2096 (listen:target) or esp, apart by commas, spaces or lines.
func ParsePortList(kind, transport, text string) ([]PortForward, error) {
	var rows []PortForward
	for _, item := range portListSeparators.Split(text, -1) {
		if item == "" {
			continue
		}
		ports, proto, hasProto := strings.Cut(item, "/")
		proto = strings.ToLower(proto)
		if strings.EqualFold(ports, ProtoESP) && !hasProto {
			rows = append(rows, PortForward{Proto: ProtoESP})
			continue
		}
		if proto == ProtoESP {
			return nil, fmt.Errorf("tunnel: %q: ESP has no port; write esp on its own", item)
		}
		if hasProto && proto != ProtoTCP && proto != ProtoUDP && proto != ProtoBoth {
			return nil, fmt.Errorf("tunnel: protocol %q must be tcp, udp or both", proto)
		}
		listen, target, mapped := strings.Cut(strings.Replace(ports, "=", ":", 1), ":")
		if _, err := parsePorts(listen); err != nil {
			return nil, err
		}
		if mapped {
			if _, err := parsePorts(target); err != nil {
				return nil, err
			}
		}
		rows = append(rows, PortForward{Listen: listen, Target: target, Proto: proto})
	}
	return normalizeForwards(kind, TunnelSettings{Transport: transport}, rows)
}

// FormatPortList writes forwards back as ParsePortList reads them.
func FormatPortList(forwards []PortForward) string {
	items := make([]string, 0, len(forwards))
	for _, f := range forwards {
		if f.Proto == ProtoESP {
			items = append(items, ProtoESP)
			continue
		}
		item := f.Listen
		if f.Target != "" && f.Target != f.Listen {
			item += ":" + f.Target
		}
		if f.Proto != "" && f.Proto != ProtoTCP {
			item += "/" + f.Proto
		}
		items = append(items, item)
	}
	return strings.Join(items, ", ")
}
