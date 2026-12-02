package service

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

// TunnelCheckRequest is the tunnel form as it stands, with its port lists as typed.
type TunnelCheckRequest struct {
	// Id is the tunnel being edited, 0 for a new one.
	Id                  int           `json:"id" example:"0"`
	Tunnel              TunnelRequest `json:"tunnel"`
	ForwardsText        string        `json:"forwardsText" example:"443, 2053-2096/both, 51820/udp"`
	ReverseForwardsText string        `json:"reverseForwardsText" example:"9090:19090"`
}

// TunnelCheck is what saving the form would do: the ports each list reads as, and why the
// save would be refused, empty when it would not.
type TunnelCheck struct {
	Forwards        []tunnel.PortForward `json:"forwards"`
	ReverseForwards []tunnel.PortForward `json:"reverseForwards"`
	// ReturnPort is the second tunnel's port that carries a reverse tunnel's client end ports; 0 for none.
	ReturnPort int    `json:"returnPort" example:"8444"`
	Error      string `json:"error,omitempty" example:"port 443 is used by an inbound on this server"`
}

// TunnelInboundPorts is one inbound of this server with the ports a tunnel forwards for it.
type TunnelInboundPorts struct {
	Id       int                  `json:"id" example:"3"`
	Remark   string               `json:"remark" example:"OpenVPN"`
	Protocol string               `json:"protocol" example:"openvpn"`
	Tag      string               `json:"tag" example:"inbound-1194"`
	Port     int                  `json:"port" example:"1194"`
	Forwards []tunnel.PortForward `json:"forwards"`
}

// Check reads the form's port lists and runs every check a save of the form makes.
func (s *TunnelService) Check(req TunnelCheckRequest) TunnelCheck {
	var out TunnelCheck
	var err error
	kind, transport := strings.ToLower(strings.TrimSpace(req.Tunnel.Kind)), req.Tunnel.Settings.Transport
	if out.Forwards, err = tunnel.ParsePortList(kind, transport, req.ForwardsText); err != nil {
		out.Error = err.Error()
		return out
	}
	if out.ReverseForwards, err = tunnel.ParsePortList(kind, transport, req.ReverseForwardsText); err != nil {
		out.Error = err.Error()
		return out
	}
	req.Tunnel.Settings.Forwards, req.Tunnel.Settings.ReverseForwards = out.Forwards, out.ReverseForwards
	pairID := ""
	if req.Id > 0 {
		row := &model.TunnelEnd{}
		if err := database.GetDB().First(row, req.Id).Error; err != nil {
			out.Error = err.Error()
			return out
		}
		pairID = row.PairId
	}
	t, err := s.normalizeRequest(req.Id, pairID, req.Tunnel)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	if t.Kind == tunnel.KindReverse && len(t.Settings.ReverseForwards) > 0 {
		out.ReturnPort = tunnel.ReturnPort(t.Settings.Port)
	}
	return out
}

// InboundPorts lists this server's own enabled inbounds with what a tunnel forwards for each.
func (s *TunnelService) InboundPorts() ([]TunnelInboundPorts, error) {
	var rows []model.Inbound
	if err := database.GetDB().Where("enable = ? AND node_id IS NULL", true).Order("port").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]TunnelInboundPorts, 0, len(rows))
	for i := range rows {
		ib := &rows[i]
		out = append(out, TunnelInboundPorts{
			Id: ib.Id, Remark: ib.Remark, Protocol: string(ib.Protocol), Tag: ib.Tag, Port: ib.Port, Forwards: inboundForwards(ib),
		})
	}
	return out, nil
}

// inboundForwards is what reaches an inbound through a tunnel: its port over the transport
// it listens on, and for L2TP/IPsec the IKE, NAT traversal and ESP that carry it.
func inboundForwards(ib *model.Inbound) []tunnel.PortForward {
	one := func(proto string) []tunnel.PortForward {
		return []tunnel.PortForward{{Listen: strconv.Itoa(ib.Port), Proto: proto}}
	}
	var settings struct {
		Network string `json:"network"`
		UDP     bool   `json:"udp"`
		Server  struct {
			Proto string `json:"proto"`
		} `json:"server"`
	}
	_ = json.Unmarshal([]byte(ib.Settings), &settings)
	switch ib.Protocol {
	case model.L2TP:
		return []tunnel.PortForward{{Listen: "500", Proto: tunnel.ProtoUDP}, {Listen: "4500", Proto: tunnel.ProtoUDP}, {Proto: tunnel.ProtoESP}}
	case model.WireGuard, model.AmneziaWG, model.Hysteria, model.TUIC:
		return one(tunnel.ProtoUDP)
	case model.MASQUE:
		return one(tunnel.ProtoBoth)
	case model.OpenVPN:
		if settings.Server.Proto == tunnel.ProtoTCP {
			return one(tunnel.ProtoTCP)
		}
		return one(tunnel.ProtoUDP)
	case model.Shadowsocks, model.Tunnel:
		hasTCP, hasUDP := strings.Contains(settings.Network, "tcp"), strings.Contains(settings.Network, "udp")
		switch {
		case hasTCP && hasUDP:
			return one(tunnel.ProtoBoth)
		case hasUDP:
			return one(tunnel.ProtoUDP)
		}
	case model.Mixed:
		if settings.UDP {
			return one(tunnel.ProtoBoth)
		}
	}
	var stream struct {
		Network string `json:"network"`
	}
	_ = json.Unmarshal([]byte(ib.StreamSettings), &stream)
	if stream.Network == "kcp" || stream.Network == "quic" {
		return one(tunnel.ProtoUDP)
	}
	return one(tunnel.ProtoTCP)
}
