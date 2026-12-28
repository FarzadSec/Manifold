package service

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/browserproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/l2tp"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/openvpn"
	"github.com/mhsanaei/3x-ui/v3/internal/upkeep"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/wgquick"

	"gorm.io/gorm"
)

// isNativeProtocol reports whether a panel-managed daemon, not Xray, serves the protocol.
func isNativeProtocol(p model.Protocol) bool { return runtime.IsNativeProtocol(p) }

// applyLocalNative pushes a local native inbound's current clients to its
// engine right away, instead of waiting for the engine's next reconcile.
func (s *InboundService) applyLocalNative(inboundId int) {
	inbound, err := s.GetInbound(inboundId)
	if err != nil || inbound == nil || !isNativeProtocol(inbound.Protocol) || inbound.NodeID != nil {
		return
	}
	rt, err := s.runtimeFor(inbound)
	if err != nil {
		return
	}
	payload := inbound
	if inbound.Enable {
		if built, bErr := s.buildInboundForLocalRuntime(database.GetDB(), inbound); bErr == nil {
			payload = built
		}
	}
	if err := rt.UpdateInbound(context.Background(), inbound, payload); err != nil {
		logger.Warningf("%s: applying inbound %d: %v", inbound.Protocol, inboundId, err)
	}
}

// DesiredOpenVPNInstances returns the servers this panel should be running:
// its own enabled OpenVPN inbounds, without the accounts a limit switched off.
func (s *InboundService) DesiredOpenVPNInstances() ([]openvpn.Instance, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).
		Where("protocol = ? AND enable = ? AND node_id IS NULL", model.OpenVPN, true).
		Find(&inbounds).Error
	if err != nil || len(inbounds) == 0 {
		return nil, err
	}
	instances := make([]openvpn.Instance, 0, len(inbounds))
	var emails []string
	for _, ib := range inbounds {
		inst, ok := openvpn.InstanceFromInbound(ib)
		if !ok {
			continue
		}
		instances = append(instances, inst)
		for _, user := range inst.Users {
			emails = append(emails, user.Name)
		}
	}
	disabled, err := trafficDisabledEmails(db, emails)
	if err != nil {
		return nil, err
	}
	for i := range instances {
		kept := make([]openvpn.User, 0, len(instances[i].Users))
		for _, user := range instances[i].Users {
			if _, off := disabled[user.Name]; !off {
				kept = append(kept, user)
			}
		}
		instances[i].Users = kept
	}
	return instances, nil
}

// prepareOpenVPNInbound completes and validates an OpenVPN inbound before it
// is stored; oldSettings is the stored row's settings on an update.
func prepareOpenVPNInbound(inbound *model.Inbound, oldSettings string) error {
	if inbound.Protocol != model.OpenVPN {
		return nil
	}
	settings, err := openvpn.NormalizeSettings(inbound.Settings, oldSettings)
	if err != nil {
		return common.NewError(err.Error())
	}
	inbound.Settings = settings
	if inbound.NodeID == nil && inbound.Enable {
		if _, err := openvpn.FindBinary(); err != nil {
			return common.NewError("OpenVPN is not installed on this server. Install the openvpn package, then save again.")
		}
	}
	return nil
}

// openvpnTransport is the one transport an OpenVPN inbound listens on.
func openvpnTransport(settings string) transportBits {
	if server := openvpn.ServerForProfiles(settings); server != nil && server.Proto == openvpn.ProtoTCP {
		return transportTCP
	}
	return transportUDP
}

// DesiredBrowserInstances returns the proxies this panel should be running: its
// own enabled browser inbounds, without the accounts a limit switched off.
func (s *InboundService) DesiredBrowserInstances() ([]browserproxy.Instance, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).
		Where("protocol = ? AND enable = ? AND node_id IS NULL", model.Browser, true).
		Order("id").
		Find(&inbounds).Error
	if err != nil || len(inbounds) == 0 {
		return nil, err
	}
	instances := make([]browserproxy.Instance, 0, len(inbounds))
	var emails []string
	for _, ib := range inbounds {
		inst, ok := browserproxy.InstanceFromInbound(ib)
		if !ok {
			continue
		}
		instances = append(instances, inst)
		for _, user := range inst.Users {
			emails = append(emails, user.Name)
		}
	}
	disabled, err := trafficDisabledEmails(db, emails)
	if err != nil {
		return nil, err
	}
	for i := range instances {
		instances[i].Users = slices.DeleteFunc(instances[i].Users, func(user browserproxy.User) bool {
			_, off := disabled[user.Name]
			return off
		})
	}
	return instances, nil
}

// prepareBrowserInbound completes and validates a browser inbound before it is stored. A node has
// its certificate files itself, so only this server's are looked into.
func prepareBrowserInbound(inbound *model.Inbound) error {
	if inbound.Protocol != model.Browser {
		return nil
	}
	settings, server, err := browserproxy.NormalizeSettings(inbound.Settings)
	if err != nil {
		return common.NewError(err.Error())
	}
	inbound.Settings = settings
	if inbound.NodeID == nil && inbound.Enable {
		if err := server.CheckCertificate(); err != nil {
			return common.NewError(err.Error())
		}
	}
	return nil
}

// DesiredL2TPInstances returns the server this panel should be running: its
// own enabled L2TP inbound, without the accounts a limit switched off.
func (s *InboundService) DesiredL2TPInstances() ([]l2tp.Instance, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).
		Where("protocol = ? AND enable = ? AND node_id IS NULL", model.L2TP, true).
		Order("id").
		Find(&inbounds).Error
	if err != nil || len(inbounds) == 0 {
		return nil, err
	}
	instances := make([]l2tp.Instance, 0, len(inbounds))
	var emails []string
	for _, ib := range inbounds {
		inst, ok := l2tp.InstanceFromInbound(ib)
		if !ok {
			continue
		}
		instances = append(instances, inst)
		for _, user := range inst.Users {
			emails = append(emails, user.Name)
		}
	}
	disabled, err := trafficDisabledEmails(db, emails)
	if err != nil {
		return nil, err
	}
	for i := range instances {
		kept := make([]l2tp.User, 0, len(instances[i].Users))
		for _, user := range instances[i].Users {
			if _, off := disabled[user.Name]; !off {
				kept = append(kept, user)
			}
		}
		instances[i].Users = kept
	}
	return instances, nil
}

// prepareL2TPInbound completes and validates an L2TP inbound before it is
// stored; oldSettings is the stored row's settings on an update.
func prepareL2TPInbound(db *gorm.DB, inbound *model.Inbound, oldSettings string) error {
	if inbound.Protocol != model.L2TP {
		return nil
	}
	if inbound.Port != l2tp.Port {
		return common.NewErrorf("L2TP clients always dial UDP port %d; an inbound on another port could not be reached", l2tp.Port)
	}
	settings, err := l2tp.NormalizeSettings(inbound.Settings, oldSettings)
	if err != nil {
		return common.NewError(err.Error())
	}
	inbound.Settings = settings
	// With one port for everyone, a second inbound on the same server would never see a client.
	query := db.Model(model.Inbound{}).Where("protocol = ? AND id <> ?", model.L2TP, inbound.Id)
	if inbound.NodeID == nil {
		query = query.Where("node_id IS NULL")
	} else {
		query = query.Where("node_id = ?", *inbound.NodeID)
	}
	var other model.Inbound
	if err := query.Limit(1).Find(&other).Error; err != nil {
		return err
	}
	if other.Id != 0 {
		return common.NewErrorf("inbound %q already serves L2TP on this server; a server has one L2TP port", other.Remark)
	}
	if inbound.NodeID == nil && inbound.Enable {
		server := l2tp.ServerOf(settings)
		if missing := l2tp.MissingPrograms(server != nil && server.RequiresIPsec()); len(missing) > 0 {
			return common.NewErrorf("L2TP cannot run on this server: %s are not installed. Install the xl2tpd, ppp and strongswan packages, then save again.", strings.Join(missing, ", "))
		}
	}
	return nil
}

// DesiredWireGuardInstances returns the interfaces this panel should be
// running: its own enabled WireGuard inbounds, without the peers of accounts a
// limit switched off.
func (s *InboundService) DesiredWireGuardInstances() ([]wgquick.Instance, error) {
	db := database.GetDB()
	var inbounds []*model.Inbound
	err := db.Model(model.Inbound{}).
		Where("protocol = ? AND enable = ? AND node_id IS NULL", model.WireGuard, true).
		Find(&inbounds).Error
	if err != nil || len(inbounds) == 0 {
		return nil, err
	}
	instances := make([]wgquick.Instance, 0, len(inbounds))
	var emails []string
	for _, ib := range inbounds {
		inst, ok := wgquick.InstanceFromInbound(ib)
		if !ok {
			continue
		}
		instances = append(instances, inst)
		for _, peer := range inst.Peers {
			emails = append(emails, peer.Name)
		}
	}
	disabled, err := trafficDisabledEmails(db, emails)
	if err != nil {
		return nil, err
	}
	for i := range instances {
		kept := make([]wgquick.Peer, 0, len(instances[i].Peers))
		for _, peer := range instances[i].Peers {
			if _, off := disabled[peer.Name]; !off {
				kept = append(kept, peer)
			}
		}
		instances[i].Peers = kept
	}
	return instances, nil
}

// wireguardInterfaceOf returns the interface an inbound's settings name, or "".
func wireguardInterfaceOf(settings string) string {
	var parsed struct {
		Interface string `json:"interface"`
	}
	_ = json.Unmarshal([]byte(settings), &parsed)
	return strings.TrimSpace(parsed.Interface)
}

// prepareWireGuardInbound refuses settings that could not become the interface they describe, and an
// interface another inbound on the same server runs; without maySetCommands the stored hooks stay.
func prepareWireGuardInbound(db *gorm.DB, inbound *model.Inbound, oldSettings string, maySetCommands bool) error {
	if inbound.Protocol != model.WireGuard {
		return nil
	}
	if err := wgquick.ValidateSettings(inbound.Settings); err != nil {
		return common.NewError(err.Error())
	}
	if !maySetCommands {
		kept, err := wgquick.KeepStoredHooks(inbound.Settings, oldSettings)
		if err != nil {
			return common.NewError(err.Error())
		}
		inbound.Settings = kept
	}
	name := wireguardInterfaceOf(inbound.Settings)
	if name == "" {
		return nil
	}
	var others []*model.Inbound
	query := db.Model(model.Inbound{}).Where("protocol = ? AND id <> ?", model.WireGuard, inbound.Id)
	if inbound.NodeID == nil {
		query = query.Where("node_id IS NULL")
	} else {
		query = query.Where("node_id = ?", *inbound.NodeID)
	}
	if err := query.Find(&others).Error; err != nil {
		return err
	}
	for _, other := range others {
		taken := wireguardInterfaceOf(other.Settings)
		if taken == "" {
			taken = wgquick.DefaultInterface(other.Id)
		}
		if taken == name {
			return common.NewErrorf("inbound %q already uses the interface %s", other.Remark, name)
		}
	}
	return nil
}

// EngineStatus says whether this server can run the inbounds of a protocol
// that is served outside Xray.
type EngineStatus struct {
	Protocol  model.Protocol `json:"protocol" example:"wireguard"`
	Installed bool           `json:"installed" example:"true"`
	// Package is the system package that brings the engine.
	Package string `json:"package" example:"wireguard-tools"`
	// Failures are the inbounds of this engine that are not running, or stopped by themselves
	// within the last minute.
	Failures []EngineFailure `json:"failures"`
}

// EngineFailure says why an inbound served outside Xray is down and when it is tried again.
type EngineFailure struct {
	InboundID int `json:"inboundId" example:"4"`
	// Reason is the engine's own, in English.
	Reason   string `json:"reason" example:"wireguard: starting mfwg4: exit status 1: RTNETLINK answers: Address already in use"`
	Attempts int    `json:"attempts" example:"3"`
	Since    int64  `json:"since" example:"1735000000000"`
	NextTry  int64  `json:"nextTry" example:"1735000040000"`
}

func engineFailures(failures []upkeep.Failure) []EngineFailure {
	out := make([]EngineFailure, 0, len(failures))
	for _, f := range failures {
		out = append(out, EngineFailure{
			InboundID: f.InboundID, Reason: f.Reason, Attempts: f.Attempts, Since: f.Since.UnixMilli(), NextTry: f.NextTry.UnixMilli(),
		})
	}
	return out
}

// NativeEngines reports, for every protocol served outside Xray, whether the program it
// needs is installed on this server and which of its inbounds do not run.
func (s *InboundService) NativeEngines() []EngineStatus {
	_, openvpnErr := openvpn.FindBinary()
	return []EngineStatus{
		{Protocol: model.OpenVPN, Installed: openvpnErr == nil, Package: "openvpn", Failures: engineFailures(openvpn.GetManager().Failures())},
		{Protocol: model.WireGuard, Installed: wgquick.GetManager().Available(), Package: "wireguard-tools", Failures: engineFailures(wgquick.GetManager().Failures())},
		{Protocol: model.Browser, Installed: true, Failures: engineFailures(browserproxy.GetManager().Failures())},
		{Protocol: model.L2TP, Installed: len(l2tp.MissingPrograms(true)) == 0, Package: "xl2tpd, ppp, strongswan", Failures: engineFailures(l2tp.GetManager().Failures())},
	}
}
