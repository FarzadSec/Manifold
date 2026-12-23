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
// 51820/udp, 443:2096 (listen:target), 443:192.168.10.5:80 (a machine behind the far end) or esp,
// apart by commas, spaces or lines. A leading ! keeps an item on the list, switched off.
func ParsePortList(kind string, s TunnelSettings, text string) ([]PortForward, error) {
	var rows []PortForward
	for _, item := range portListSeparators.Split(text, -1) {
		if item == "" {
			continue
		}
		body, off := strings.CutPrefix(item, "!")
		ports, proto, hasProto := strings.Cut(body, "/")
		proto = strings.ToLower(proto)
		if strings.EqualFold(ports, ProtoESP) && !hasProto {
			rows = append(rows, PortForward{Proto: ProtoESP, Off: off})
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
		host := ""
		if mapped {
			host, target, mapped = splitTarget(target)
		}
		if mapped {
			if _, err := parsePorts(target); err != nil {
				return nil, err
			}
		}
		rows = append(rows, PortForward{Listen: listen, Target: target, Proto: proto, Host: host, Off: off})
	}
	return normalizeForwards(kind, s, rows)
}

// splitTarget reads what follows the listen port: a port, a machine, or a machine and its port.
func splitTarget(text string) (host, port string, hasPort bool) {
	if rest, ok := strings.CutPrefix(text, "["); ok {
		host, port, _ = strings.Cut(rest, "]")
		port, hasPort = strings.CutPrefix(port, ":")
		return host, port, hasPort
	}
	if strings.Contains(text, ".") {
		return strings.Cut(text, ":")
	}
	return "", text, true
}

// FormatPortList writes forwards back as ParsePortList reads them; notes are not part of a list.
func FormatPortList(forwards []PortForward) string {
	items := make([]string, 0, len(forwards))
	for _, f := range forwards {
		item := f.Listen
		switch {
		case f.Proto == ProtoESP:
			item = ProtoESP
		case f.Host != "":
			host := f.Host
			if strings.Contains(host, ":") {
				host = "[" + host + "]"
			}
			item += ":" + host
		}
		if f.Proto != ProtoESP {
			if f.Target != "" && f.Target != f.Listen {
				item += ":" + f.Target
			}
			if f.Proto != "" && f.Proto != ProtoTCP {
				item += "/" + f.Proto
			}
		}
		if f.Off {
			item = "!" + item
		}
		items = append(items, item)
	}
	return strings.Join(items, ", ")
}
