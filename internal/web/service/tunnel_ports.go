package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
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
	// Conflict says which port is taken, by what and which one is free, when that is the error.
	Conflict *TunnelPortConflict `json:"conflict,omitempty"`
	// Restarts says the save restarts the tunnel's BackPack, which cuts everyone on it for a moment;
	// a kernel link takes a new port list without touching the ports that stay.
	Restarts bool `json:"restarts" example:"false"`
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
	kind := strings.ToLower(strings.TrimSpace(req.Tunnel.Kind))
	if out.Forwards, err = tunnel.ParsePortList(kind, req.Tunnel.Settings, req.ForwardsText); err != nil {
		out.Error = err.Error()
		return out
	}
	if out.ReverseForwards, err = tunnel.ParsePortList(kind, req.Tunnel.Settings, req.ReverseForwardsText); err != nil {
		out.Error = err.Error()
		return out
	}
	req.Tunnel.Settings.Forwards, req.Tunnel.Settings.ReverseForwards = out.Forwards, out.ReverseForwards
	pairID := ""
	var before *tunnel.Tunnel
	if req.Id > 0 {
		row := &model.TunnelEnd{}
		if err := database.GetDB().First(row, req.Id).Error; err != nil {
			out.Error = err.Error()
			return out
		}
		pairID = row.PairId
		if was, err := tunnelFromRow(row); err == nil {
			before = &was
		}
	}
	t, err := s.normalizeRequest(req.Id, pairID, req.Tunnel)
	if err == nil {
		err = s.askRelay(req.Tunnel.RelayId, t)
	}
	if err != nil {
		out.Error = err.Error()
		_ = errors.As(err, &out.Conflict)
		return out
	}
	if t.Kind == tunnel.KindReverse && len(t.Settings.ReverseForwards) > 0 {
		out.ReturnPort = tunnel.ReturnPort(t.Settings.Port)
	}
	out.Restarts = before != nil && before.Enabled && t.Enabled && tunnel.RestartsBackPack(*before, t)
	return out
}

// TunnelFeaturesHeader carries what a panel's tunnels can do beyond the ones before it, so a panel
// that manages it finds out before it saves something that relay would run wrongly or not at all.
const TunnelFeaturesHeader = "X-Manifold-Tunnel-Features"

const (
	// featureGroups is weighted groups, draining and ranges sent to other ports in a group.
	featureGroups = "groups-2"
	// featurePorts is a port for a machine behind the far end, and asking before an import.
	featurePorts = "ports-2"
)

// TunnelFeatures is this panel's own.
const TunnelFeatures = featureGroups + " " + featurePorts

// relayFeatures is what each relay's last answer said of itself, by relay id.
var relayFeatures sync.Map

// relayHas says whether a relay has a feature, asking again one that lacked it: it may have been
// updated since. A relay that does not answer has said nothing, which is an error of its own.
func (s *TunnelService) relayHas(relayID int, feature string) (bool, error) {
	has := func() bool {
		said, _ := relayFeatures.Load(relayID)
		text, _ := said.(string)
		return slices.Contains(strings.Fields(text), feature)
	}
	if has() {
		return true, nil
	}
	if err := s.relayCall(relayID, http.MethodGet, "status", nil, nil); err != nil {
		return false, err
	}
	return has(), nil
}

// askRelay has the relay check its end of t before anything is saved here: its ports are its own, and
// only it knows what listens on them. A relay that cannot be reached or asked is left to the save.
func (s *TunnelService) askRelay(relayID int, t tunnel.Tunnel) error {
	if relayID == 0 {
		return nil
	}
	able, err := s.relayHas(relayID, featurePorts)
	if err != nil {
		return nil
	}
	if !able {
		if tunnel.NeedsNewPorts(t) {
			return common.NewError("this relay is older than 0.28.0 and would send a port meant for another machine to the far end itself; update the relay first")
		}
		return nil
	}
	addr, err := s.addressFor(t, "")
	if err != nil {
		return nil
	}
	code, err := tunnel.PairingCode(t, addr)
	if err != nil {
		return common.NewError(err.Error())
	}
	var answer TunnelCheck
	if err := s.relayCall(relayID, http.MethodPost, "import/check", url.Values{"code": {code}}, &answer); err != nil || answer.Error == "" {
		return nil
	}
	row := &model.TunnelRelay{}
	_ = database.GetDB().First(row, relayID).Error
	if answer.Conflict != nil {
		answer.Conflict.OnRelay = row.Name
		return answer.Conflict
	}
	return common.NewErrorf("%s: %s", row.Name, answer.Error)
}

// CheckImport says whether a pairing code could be imported here, and changes nothing.
func (s *TunnelService) CheckImport(code string) TunnelCheck {
	t, _, err := s.readCode(code)
	out := TunnelCheck{Forwards: t.Settings.Forwards, ReverseForwards: t.Settings.ReverseForwards}
	if err != nil {
		out.Error = err.Error()
		_ = errors.As(err, &out.Conflict)
	}
	return out
}

// TunnelPort is one forward of a tunnel with what it carries now and, once asked, whether what it
// leads to answers.
type TunnelPort struct {
	tunnel.PortForward
	// Side is the end that listens on the port: server for the relay, client for the other.
	Side string `json:"side" example:"server"`
	// Known is false when the end that listens could not be asked.
	Known bool            `json:"known" example:"true"`
	Use   *tunnel.PortUse `json:"use,omitempty"`
	// Through is what the listening end met at the far end, Served what waits there on the target.
	Through []tunnel.PortCheck `json:"through,omitempty"`
	Served  []tunnel.PortCheck `json:"served,omitempty"`
}

// Ports lists a tunnel's forwards in both directions with what each carries, and with test set tries
// each of them. The other end's part is read from the relay when this panel manages it.
func (s *TunnelService) Ports(id int, test bool) ([]TunnelPort, error) {
	row := &model.TunnelEnd{}
	if err := database.GetDB().First(row, id).Error; err != nil {
		return nil, err
	}
	t, err := tunnelFromRow(row)
	if err != nil {
		return nil, err
	}
	other := tunnel.Opposite(t.Role)
	out := portRows(t.Settings.Forwards, tunnel.RoleServer)
	out = append(out, portRows(t.Settings.ReverseForwards, tunnel.RoleClient)...)
	if !t.Enabled {
		return out, nil
	}
	fill(out, t.Role, tunnel.PortsInUse(t), nil, nil)
	if test {
		var wg sync.WaitGroup
		var through, served []tunnel.PortCheck
		wg.Go(func() { through = tunnel.CheckExposed(t) })
		wg.Go(func() { served = tunnel.CheckServed(t) })
		wg.Wait()
		fill(out, t.Role, nil, through, nil)
		fill(out, other, nil, nil, served)
	}
	if row.RelayId > 0 {
		s.portsOfRelay(out, row, other, test)
	}
	return out, nil
}

func portRows(forwards []tunnel.PortForward, side string) []TunnelPort {
	out := make([]TunnelPort, 0, len(forwards))
	for _, f := range forwards {
		out = append(out, TunnelPort{PortForward: f, Side: side})
	}
	return out
}

func fill(rows []TunnelPort, side string, use []tunnel.PortUse, through, served []tunnel.PortCheck) {
	of := func(checks []tunnel.PortCheck, f tunnel.PortForward) (found []tunnel.PortCheck) {
		for _, c := range checks {
			if c.Listen == f.Listen && (f.Proto == c.Proto || f.Proto == tunnel.ProtoBoth) {
				found = append(found, c)
			}
		}
		return found
	}
	for i := range rows {
		r := &rows[i]
		if r.Side != side || r.Off {
			continue
		}
		for _, u := range use {
			if u.Listen == r.Listen && u.Proto == r.Proto {
				r.Known, r.Use = true, &u
			}
		}
		if c := of(through, r.PortForward); len(c) > 0 {
			r.Through = c
		}
		if c := of(served, r.PortForward); len(c) > 0 {
			r.Served = c
		}
	}
}

// portsOfRelay adds what the relay's own end of the tunnel says; an older or silent relay adds nothing.
func (s *TunnelService) portsOfRelay(rows []TunnelPort, row *model.TunnelEnd, other string, test bool) {
	var ends []TunnelView
	if err := s.relayCall(row.RelayId, http.MethodGet, "list", nil, &ends); err != nil {
		return
	}
	i := slices.IndexFunc(ends, func(e TunnelView) bool { return e.PairId == row.PairId })
	if i < 0 {
		return
	}
	path, method := fmt.Sprintf("ports/%d", ends[i].Id), http.MethodGet
	if test {
		path, method = path+"/check", http.MethodPost
	}
	var there []TunnelPort
	if err := s.relayCall(row.RelayId, method, path, nil, &there); err != nil {
		return
	}
	for i := range rows {
		r := &rows[i]
		for _, o := range there {
			if o.Side != r.Side || o.Listen != r.Listen || o.Proto != r.Proto || o.Off != r.Off {
				continue
			}
			if r.Side == other {
				r.Known, r.Use, r.Through = o.Known, o.Use, o.Through
			} else {
				r.Served = o.Served
			}
		}
	}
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
