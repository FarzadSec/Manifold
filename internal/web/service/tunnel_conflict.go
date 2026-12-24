package service

import (
	"fmt"
	"slices"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
)

// Who holds a port, as TunnelPortConflict names it.
const (
	heldByTunnel       = "tunnel"
	heldByGroup        = "group"
	heldByInbound      = "inbound"
	heldByPanel        = "panel"
	heldBySubscription = "subscription"
	heldBySSH          = "ssh"
	heldByHealth       = "health"
	heldByIPsec        = "ipsec"
	heldByProgram      = "program"
)

// TunnelPortConflict is a port a tunnel or group asked for that something of its server has.
type TunnelPortConflict struct {
	Port  int    `json:"port" example:"443"`
	Proto string `json:"proto" example:"tcp"`
	// Holder is tunnel, group, inbound, panel, subscription, ssh, health, ipsec or program.
	Holder string `json:"holder" example:"program"`
	Name   string `json:"name,omitempty" example:"nginx"`
	// Free is a port near it that nothing has, 0 when none was found.
	Free int `json:"free" example:"8443"`
	// OnRelay is the relay whose port it is, empty for this server's own.
	OnRelay string `json:"onRelay,omitempty" example:"uk-relay"`
}

func (c *TunnelPortConflict) Error() string {
	var text string
	switch c.Holder {
	case heldByTunnel:
		text = fmt.Sprintf("port %d is already used by tunnel %q", c.Port, c.Name)
	case heldByGroup:
		text = fmt.Sprintf("port %d is already used by group %q", c.Port, c.Name)
	case heldByInbound:
		text = fmt.Sprintf("port %d is used by an inbound on this server", c.Port)
		if c.Name != "" {
			text += fmt.Sprintf(" (%s)", c.Name)
		}
	case heldByProgram:
		text = fmt.Sprintf("port %d is in use by another program on this server", c.Port)
		if c.Name != "" {
			text += fmt.Sprintf(" (%s)", c.Name)
		}
	default:
		owner := map[string]string{
			heldByPanel: "the panel", heldBySubscription: "the subscription server", heldBySSH: "SSH",
			heldByHealth: "the tunnels' health checks", heldByIPsec: "this server's L2TP inbound (IPsec)",
		}[c.Holder]
		text = fmt.Sprintf("port %d belongs to %s and cannot be forwarded or listened on", c.Port, owner)
	}
	if c.OnRelay != "" {
		text = c.OnRelay + ": " + text
	}
	if c.Free > 0 {
		text += fmt.Sprintf("; port %d is free", c.Free)
	}
	return text
}

// heldPort is a port of this server with who has it.
type heldPort struct {
	tunnel.PortHold
	holder string
	name   string
}

// tunnelListeners are the ports programs of this server wait on, programOf who one of them is; tests
// replace both.
var (
	tunnelListeners = tunnel.Listeners
	programOf       = tunnel.Listener.Program
)

// portClaim is what a tunnel or group wants to listen on.
type portClaim struct {
	holds []tunnel.PortHold
	// tunnelID and groupID name the one asking, whose own ports are no conflict.
	tunnelID, groupID int
	// had are the ports it holds now, where its own program may be the one listening.
	had []tunnel.PortHold
	// binds says a program will listen on them, which a listener on loopback stops as well; the
	// relay's own rules take only what comes from outside.
	binds bool
}

// heldPorts lists what this server's own configuration has on its ports, but for the one asking.
func (s *TunnelService) heldPorts(claim portClaim) ([]heldPort, error) {
	var out []heldPort
	add := func(holder, name string, holds ...tunnel.PortHold) {
		for _, h := range holds {
			out = append(out, heldPort{h, holder, name})
		}
	}
	db := database.GetDB()
	var tunnels []model.TunnelEnd
	if err := db.Where("id <> ?", claim.tunnelID).Find(&tunnels).Error; err != nil {
		return nil, err
	}
	for i := range tunnels {
		if t, err := tunnelFromRow(&tunnels[i]); err == nil {
			add(heldByTunnel, t.Name, t.Holds()...)
		}
	}
	var groups []model.TunnelGroup
	if err := db.Where("id <> ? AND relay_id = 0", claim.groupID).Find(&groups).Error; err != nil {
		return nil, err
	}
	for i := range groups {
		add(heldByGroup, groups[i].Name, groupFromRow(&groups[i]).Holds()...)
	}
	one := func(port int, proto string) tunnel.PortHold {
		return tunnel.PortHold{Low: port, High: port, Proto: proto}
	}
	add(heldBySSH, "", one(22, tunnel.ProtoTCP))
	add(heldByHealth, "", one(tunnel.HealthPort, tunnel.ProtoBoth))
	if port, err := s.settingService.GetPort(); err == nil {
		add(heldByPanel, "", one(port, tunnel.ProtoTCP))
	}
	if port, err := s.settingService.GetSubPort(); err == nil {
		add(heldBySubscription, "", one(port, tunnel.ProtoTCP))
	}
	var inbounds []model.Inbound
	if err := db.Where("enable = ? AND node_id IS NULL", true).Find(&inbounds).Error; err != nil {
		return nil, err
	}
	for i := range inbounds {
		ib := &inbounds[i]
		if ib.Protocol == model.L2TP {
			// strongSwan takes IKE and NAT traversal for the inbound's IPsec.
			add(heldByIPsec, "", one(500, tunnel.ProtoUDP), one(4500, tunnel.ProtoUDP))
			add(heldByInbound, ib.Remark, one(ib.Port, tunnel.ProtoUDP))
			continue
		}
		for _, f := range inboundForwards(ib) {
			add(heldByInbound, ib.Remark, one(ib.Port, f.Proto))
		}
	}
	return out, nil
}

// listening are the ports programs of this server have that would get in the way of a claim.
func listening(claim portClaim) []tunnel.Listener {
	ephemeral := tunnel.EphemeralFrom()
	return slices.DeleteFunc(tunnelListeners(), func(l tunnel.Listener) bool {
		hold := tunnel.PortHold{Low: l.Port, High: l.Port, Proto: l.Proto}
		mine := slices.ContainsFunc(claim.had, func(h tunnel.PortHold) bool { return h.Meets(hold) })
		if !mine && slices.ContainsFunc(claim.had, func(h tunnel.PortHold) bool { return h.Low <= l.Port && l.Port <= h.High }) {
			// BackPack opens all its ports for UDP once a group it is in needs UDP on one.
			mine = strings.HasPrefix(programOf(l), "backpack")
		}
		// A socket this server opened to ask something, as a DNS query's, is gone before the save is.
		passing := l.Proto == tunnel.ProtoUDP && l.Port >= ephemeral
		return mine || passing || l.Own() || (l.Addr.IsLoopback() && !claim.binds)
	})
}

// portConflict finds the first port of a claim that something of this server has, by its
// configuration or by a program that waits on it now, and a free one to take instead.
func (s *TunnelService) portConflict(claim portClaim) (*TunnelPortConflict, error) {
	if len(claim.holds) == 0 {
		return nil, nil
	}
	held, err := s.heldPorts(claim)
	if err != nil {
		return nil, err
	}
	programs := listening(claim)
	taken := func(want tunnel.PortHold) *TunnelPortConflict {
		for _, h := range held {
			if h.Meets(want) {
				return &TunnelPortConflict{Port: max(h.Low, want.Low), Proto: h.Proto, Holder: h.holder, Name: h.name}
			}
		}
		for _, l := range programs {
			if want.Meets(tunnel.PortHold{Low: l.Port, High: l.Port, Proto: l.Proto}) {
				return &TunnelPortConflict{Port: l.Port, Proto: l.Proto, Holder: heldByProgram, Name: programOf(l)}
			}
		}
		return nil
	}
	for _, want := range claim.holds {
		c := taken(want)
		if c == nil {
			continue
		}
		for _, port := range portsNear(c.Port) {
			free := tunnel.PortHold{Low: port, High: port, Proto: want.Proto}
			if taken(free) == nil && !slices.ContainsFunc(claim.holds, free.Meets) {
				c.Free = port
				break
			}
		}
		return c, nil
	}
	return nil, nil
}

// portsNear are ports to offer instead of one that is taken, the ones people know for it first.
func portsNear(port int) []int {
	var out []int
	if port < 1000 {
		out = append(out, port+8000)
	}
	if port == 443 {
		out = append(out, 2053, 2083, 2087, 2096)
	}
	for p := port + 1; p <= min(port+200, 65535); p++ {
		if p > 1023 {
			out = append(out, p)
		}
	}
	return out
}
