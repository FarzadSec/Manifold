package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"

	"gorm.io/gorm"
)

// TunnelGroupView is a group with the forwards it shares.
type TunnelGroupView struct {
	model.TunnelGroup
	Forwards []tunnel.PortForward `json:"forwards"`
}

// TunnelGroupRequest saves a group.
type TunnelGroupRequest struct {
	Name    string `json:"name" example:"origins"`
	Mode    string `json:"mode" example:"failover"`
	Members []int  `json:"members" example:"[1,2]"`
	Backups []int  `json:"backups" example:"[3]"`
	Sticky  bool   `json:"sticky" example:"false"`
	// Weights are the members' in weighted mode, 1 to 100 in their order; none has them measured.
	Weights []int `json:"weights" example:"[80,20]"`
	// Draining members and backups take no new connection and keep those they have.
	Draining []int                `json:"draining" example:"[]"`
	Forwards []tunnel.PortForward `json:"forwards"`
	Enable   bool                 `json:"enable" example:"true"`
	// RelayId places the group on that managed relay; its members are this panel's ends of that relay's tunnels.
	RelayId int `json:"relayId" example:"0"`
}

// PlacedTunnelGroup is a group as the managing panel places it on a relay: tunnels by pair id.
type PlacedTunnelGroup struct {
	PairID   string               `json:"pairId" example:"9f3c2a7b1d4e5f6071829304"`
	Name     string               `json:"name" example:"uk paths"`
	Mode     string               `json:"mode" example:"balance"`
	Members  []string             `json:"members" example:"[\"abcdef0123456789abcdef01\"]"`
	Backups  []string             `json:"backups" example:"[]"`
	Sticky   bool                 `json:"sticky" example:"true"`
	Weights  []int                `json:"weights,omitempty" example:"[80,20]"`
	Draining []string             `json:"draining,omitempty" example:"[]"`
	Forwards []tunnel.PortForward `json:"forwards"`
	Enable   bool                 `json:"enable" example:"true"`
}

func groupFromRow(row *model.TunnelGroup) tunnel.Group {
	var forwards []tunnel.PortForward
	_ = json.Unmarshal([]byte(row.Forwards), &forwards)
	return tunnel.Group{ID: row.Id, Name: row.Name, Mode: row.Mode, Members: row.Members, Backups: row.Backups, Sticky: row.Sticky, Weights: row.Weights, Draining: row.Draining, Forwards: forwards, Enabled: row.Enable}
}

func groupView(row model.TunnelGroup) TunnelGroupView {
	g := groupFromRow(&row)
	if row.Members == nil {
		row.Members = []int{}
	}
	if row.Backups == nil {
		row.Backups = []int{}
	}
	if row.Weights == nil {
		row.Weights = []int{}
	}
	if row.Draining == nil {
		row.Draining = []int{}
	}
	if g.Forwards == nil {
		g.Forwards = []tunnel.PortForward{}
	}
	return TunnelGroupView{TunnelGroup: row, Forwards: g.Forwards}
}

func (s *TunnelService) ListGroups() ([]TunnelGroupView, error) {
	var rows []model.TunnelGroup
	if err := database.GetDB().Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]TunnelGroupView, 0, len(rows))
	for _, r := range rows {
		out = append(out, groupView(r))
	}
	return out, nil
}

// desiredGroups are the groups this server forwards; one placed on a relay runs there.
func (s *TunnelService) desiredGroups() ([]tunnel.Group, error) {
	var rows []model.TunnelGroup
	if err := database.GetDB().Where("relay_id = 0").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]tunnel.Group, 0, len(rows))
	for i := range rows {
		out = append(out, groupFromRow(&rows[i]))
	}
	return out, nil
}

// checkGroup checks a group's tunnels and, for a group of this server's own, its ports;
// a group placed on a relay forwards the relay's ports, which the relay checks.
func (s *TunnelService) checkGroup(id, relayID int, g tunnel.Group) error {
	if err := groupFits(relayID, g, nil); err != nil {
		return err
	}
	if relayID > 0 {
		return s.relayTakes(relayID, g)
	}
	claim := portClaim{holds: g.Holds(), groupID: id}
	var row model.TunnelGroup
	if id > 0 && database.GetDB().First(&row, id).Error == nil {
		claim.had = groupFromRow(&row).Holds()
	}
	conflict, err := s.portConflict(claim)
	if conflict != nil {
		return conflict
	}
	return err
}

// groupFits checks that every tunnel of a group can carry its ports; changed stands in for the stored
// tunnel of its id, to ask before it is saved.
func groupFits(relayID int, g tunnel.Group, changed *tunnel.Tunnel) error {
	family := -1
	for _, member := range slices.Concat(g.Members, g.Backups) {
		var row model.TunnelEnd
		if err := database.GetDB().First(&row, member).Error; err != nil {
			return common.NewErrorf("tunnel %d does not exist", member)
		}
		t, err := tunnelFromRow(&row)
		if err != nil {
			return err
		}
		if changed != nil && changed.ID == member {
			t = *changed
		}
		switch {
		case relayID > 0 && row.RelayId != relayID:
			return common.NewErrorf("tunnel %q goes to another relay, or to none this panel manages", t.Name)
		case relayID > 0 && !tunnel.CanCarryRelayGroup(t):
			return common.NewErrorf("tunnel %q has no tunnel address on this side and is not a BackPack reverse tunnel, so the relay cannot balance over it", t.Name)
		case relayID == 0 && !tunnel.CanJoinGroup(t):
			return common.NewErrorf("tunnel %q is not a relay end with a tunnel address or a BackPack reverse relay end, so it cannot carry a group's ports", t.Name)
		}
		v4 := 1
		if t.MapsPorts() {
			if err := t.CanServeGroup(g.Forwards); err != nil {
				return common.NewError(err.Error())
			}
		} else {
			peer, err := netip.ParseAddr(t.Settings.PeerIP)
			if err != nil {
				return common.NewErrorf("tunnel %q has no address on the far side", t.Name)
			}
			if !peer.Is4() {
				v4 = 0
			}
		}
		if family >= 0 && family != v4 {
			return common.NewError("the tunnels of one group must carry the same address family")
		}
		family = v4
	}
	return nil
}

// checkItsGroups refuses a change of a tunnel that would leave a group it is in without it: the group
// would go on over the others and nobody would know why.
func checkItsGroups(t tunnel.Tunnel) error {
	if t.ID == 0 {
		return nil
	}
	var rows []model.TunnelGroup
	if err := database.GetDB().Find(&rows).Error; err != nil {
		return err
	}
	for i := range rows {
		g := groupFromRow(&rows[i])
		if !slices.Contains(slices.Concat(g.Members, g.Backups), t.ID) || groupFits(rows[i].RelayId, g, nil) != nil {
			continue
		}
		if err := groupFits(rows[i].RelayId, g, &t); err != nil {
			return common.NewErrorf("the tunnel is in group %q, which it could not serve any more: %v", g.Name, err)
		}
	}
	return nil
}

// relayTakes refuses, before anything is saved, a group an older relay would run as something else:
// it ignores the weights and the draining it does not know, and would open ports that are off.
func (s *TunnelService) relayTakes(relayID int, g tunnel.Group) error {
	shifted := slices.ContainsFunc(g.Forwards, func(f tunnel.PortForward) bool { return strings.Contains(f.Listen, "-") && f.Target != "" })
	if g.Mode != tunnel.ModeWeighted && len(g.Draining) == 0 && !shifted {
		return nil
	}
	able, err := s.relayHas(relayID, featureGroups)
	if err != nil {
		return common.NewErrorf("the relay has to say first whether it can weigh and drain tunnels, and it did not answer: %v", err)
	}
	if !able {
		return common.NewError("this relay is older than 0.28.0, which brought weights, draining and ranges sent to other ports; update the relay first")
	}
	return nil
}

// SaveGroup creates (id 0) or replaces a group and applies it here, or places it on its relay.
func (s *TunnelService) SaveGroup(id int, req TunnelGroupRequest) (*TunnelGroupView, error) {
	g, err := tunnel.NormalizeGroup(tunnel.Group{ID: id, Name: req.Name, Mode: req.Mode, Members: req.Members, Backups: req.Backups, Sticky: req.Sticky, Weights: req.Weights, Draining: req.Draining, Forwards: req.Forwards, Enabled: req.Enable})
	if err != nil {
		return nil, common.NewError(err.Error())
	}
	if req.RelayId > 0 {
		if err := database.GetDB().First(&model.TunnelRelay{}, req.RelayId).Error; err != nil {
			return nil, common.NewError("no such relay")
		}
	}
	if err := s.checkGroup(id, req.RelayId, g); err != nil {
		return nil, err
	}
	row := model.TunnelGroup{Id: id}
	if id > 0 {
		if err := database.GetDB().First(&row, id).Error; err != nil {
			return nil, common.NewError("no such group")
		}
	}
	previousRelay := row.RelayId
	if req.RelayId > 0 && row.PairId == "" {
		row.PairId = tunnel.NewPairID()
	}
	forwards, _ := json.Marshal(g.Forwards)
	row.Name, row.Mode, row.Members, row.Backups, row.Sticky, row.Forwards, row.Enable = g.Name, g.Mode, g.Members, g.Backups, g.Sticky, string(forwards), g.Enabled
	row.Weights, row.Draining, row.RelayId = g.Weights, g.Draining, req.RelayId
	if err := database.GetDB().Save(&row).Error; err != nil {
		return nil, err
	}
	s.RequestReconcile()
	v := groupView(row)
	if previousRelay > 0 && previousRelay != row.RelayId {
		if err := s.withdrawGroupFrom(previousRelay, row.PairId); err != nil {
			return &v, common.NewErrorf("saved here, but the old relay still has the group: %v", err)
		}
	}
	if row.RelayId > 0 {
		if err := s.pushGroup(&row); err != nil {
			return &v, common.NewErrorf("saved here, but the relay was not updated: %v", err)
		}
	}
	return &v, nil
}

// DeleteGroup removes a group; its ports stop being forwarded here at the next reconcile, or on its relay.
func (s *TunnelService) DeleteGroup(id int) error {
	var row model.TunnelGroup
	if err := database.GetDB().First(&row, id).Error; err != nil {
		return common.NewError("no such group")
	}
	if err := database.GetDB().Delete(&row).Error; err != nil {
		return err
	}
	s.RequestReconcile()
	if row.RelayId > 0 {
		if err := s.withdrawGroupFrom(row.RelayId, row.PairId); err != nil {
			return common.NewErrorf("deleted here, but the relay still has the group: %v", err)
		}
	}
	return nil
}

// placedGroup names a relay group's tunnels by pair id, as the relay knows them.
func placedGroup(row *model.TunnelGroup) (PlacedTunnelGroup, error) {
	g := groupFromRow(row)
	pairIDs := func(ids []int) ([]string, error) {
		out := make([]string, 0, len(ids))
		for _, id := range ids {
			var end model.TunnelEnd
			if err := database.GetDB().First(&end, id).Error; err != nil {
				return nil, fmt.Errorf("tunnel %d of group %q is gone", id, row.Name)
			}
			out = append(out, end.PairId)
		}
		return out, nil
	}
	members, err := pairIDs(g.Members)
	if err != nil {
		return PlacedTunnelGroup{}, err
	}
	backups, err := pairIDs(g.Backups)
	if err != nil {
		return PlacedTunnelGroup{}, err
	}
	draining, err := pairIDs(g.Draining)
	if err != nil {
		return PlacedTunnelGroup{}, err
	}
	// A relay before 0.28 does not know the switch and would open a port that is off, so it is not told of it.
	open := slices.DeleteFunc(slices.Clone(g.Forwards), func(f tunnel.PortForward) bool { return f.Off })
	return PlacedTunnelGroup{
		PairID: row.PairId, Name: g.Name, Mode: g.Mode, Members: members, Backups: backups,
		Sticky: g.Sticky, Weights: g.Weights, Draining: draining, Forwards: open, Enable: g.Enabled && len(open) > 0,
	}, nil
}

func (s *TunnelService) pushGroup(row *model.TunnelGroup) error {
	placed, err := placedGroup(row)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(placed)
	if err != nil {
		return err
	}
	return relayGroupCallError(s.relayCall(row.RelayId, http.MethodPost, "groups/import", url.Values{"group": {string(raw)}}, nil))
}

func (s *TunnelService) withdrawGroupFrom(relayID int, pairID string) error {
	return relayGroupCallError(s.relayCall(relayID, http.MethodPost, "groups/withdraw", url.Values{"pairId": {pairID}}, nil))
}

// A relay older than 0.24.0 has no group routes; it answers like any unknown page.
func relayGroupCallError(err error) error {
	if err != nil && strings.Contains(err.Error(), "404") {
		return fmt.Errorf("%w; update the relay to 0.24.0 or later, which takes groups from this panel", err)
	}
	return err
}

// ImportGroup stores a group the managing panel places on this relay, over this relay's ends
// of its tunnels, replacing the group of the same pair id.
func (s *TunnelService) ImportGroup(p PlacedTunnelGroup) (*TunnelGroupView, error) {
	if p.PairID = strings.TrimSpace(p.PairID); p.PairID == "" {
		return nil, common.NewError("a placed group needs its pair id")
	}
	localIDs := func(pairIDs []string) ([]int, error) {
		out := make([]int, 0, len(pairIDs))
		for _, pairID := range pairIDs {
			var end model.TunnelEnd
			if err := database.GetDB().Where("pair_id = ?", pairID).First(&end).Error; err != nil {
				return nil, common.NewErrorf("this relay has no end of tunnel %s; resend the tunnels first", pairID)
			}
			out = append(out, end.Id)
		}
		return out, nil
	}
	members, err := localIDs(p.Members)
	if err != nil {
		return nil, err
	}
	backups, err := localIDs(p.Backups)
	if err != nil {
		return nil, err
	}
	draining, err := localIDs(p.Draining)
	if err != nil {
		return nil, err
	}
	row := model.TunnelGroup{}
	err = database.GetDB().Where("pair_id = ? AND relay_id = 0", p.PairID).First(&row).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	v, err := s.SaveGroup(row.Id, TunnelGroupRequest{
		Name: p.Name, Mode: p.Mode, Members: members, Backups: backups, Sticky: p.Sticky,
		Weights: p.Weights, Draining: draining, Forwards: p.Forwards, Enable: p.Enable,
	})
	if err != nil {
		return nil, err
	}
	if err := database.GetDB().Model(&model.TunnelGroup{}).Where("id = ?", v.Id).Update("pair_id", p.PairID).Error; err != nil {
		return nil, err
	}
	v.PairId = p.PairID
	return v, nil
}

// WithdrawGroup removes the placed group of this pair id, for the panel that placed it.
func (s *TunnelService) WithdrawGroup(pairID string) error {
	res := database.GetDB().Where("pair_id = ? AND relay_id = 0", strings.TrimSpace(pairID)).Delete(&model.TunnelGroup{})
	if res.Error != nil {
		return res.Error
	}
	s.RequestReconcile()
	return nil
}

// groupsUsing names the groups that list a tunnel, so it is not deleted from under them.
func groupsUsing(tunnelID int) []string {
	var rows []model.TunnelGroup
	database.GetDB().Find(&rows)
	var out []string
	for _, r := range rows {
		if slices.Contains(r.Members, tunnelID) || slices.Contains(r.Backups, tunnelID) {
			out = append(out, r.Name)
		}
	}
	return out
}

// groupWatcher is what the running manager says of its groups; an engine of a test need not.
type groupWatcher interface {
	GroupStatuses() []tunnel.GroupStatus
	CutGroupMember(groupID, tunnelID int) int
}

// TunnelGroupLive is how a group runs now; PairId names it to the panel that placed it.
type TunnelGroupLive struct {
	tunnel.GroupStatus
	PairId string `json:"pairId" example:"9f3c2a7b1d4e5f6071829304"`
}

// GroupsLive reports how every group that runs on this server is doing.
func (s *TunnelService) GroupsLive() ([]TunnelGroupLive, error) {
	out := []TunnelGroupLive{}
	w, ok := tunnelManager().(groupWatcher)
	if !ok {
		return out, nil
	}
	var rows []model.TunnelGroup
	if err := database.GetDB().Where("relay_id = 0").Find(&rows).Error; err != nil {
		return nil, err
	}
	pairs := map[int]string{}
	for _, r := range rows {
		pairs[r.Id] = r.PairId
	}
	for _, st := range w.GroupStatuses() {
		out = append(out, TunnelGroupLive{GroupStatus: st, PairId: pairs[st.ID]})
	}
	return out, nil
}

// RelayGroupsLive reads, from one relay, how the groups that run there are doing.
func (s *TunnelService) RelayGroupsLive(relayID int) ([]TunnelGroupLive, error) {
	out := []TunnelGroupLive{}
	return out, s.relayCall(relayID, http.MethodGet, "groups/status", nil, &out)
}

// TunnelGroupDrain takes one tunnel of a group out for new connections, or back in.
type TunnelGroupDrain struct {
	TunnelId int  `json:"tunnelId" example:"1"`
	Drain    bool `json:"drain" example:"true"`
	// Cut also ends the connections it still has.
	Cut bool `json:"cut" example:"false"`
}

// DrainGroupMember changes which tunnels of a group are being emptied, here or on its relay.
func (s *TunnelService) DrainGroupMember(id int, req TunnelGroupDrain) (*TunnelGroupView, error) {
	var row model.TunnelGroup
	if err := database.GetDB().First(&row, id).Error; err != nil {
		return nil, common.NewError("no such group")
	}
	g := groupFromRow(&row)
	if !slices.Contains(g.Members, req.TunnelId) && !slices.Contains(g.Backups, req.TunnelId) {
		return nil, common.NewErrorf("tunnel %d is not in group %q", req.TunnelId, g.Name)
	}
	draining := slices.DeleteFunc(slices.Clone(g.Draining), func(m int) bool { return m == req.TunnelId })
	if req.Drain {
		draining = append(draining, req.TunnelId)
	}
	v, err := s.SaveGroup(id, TunnelGroupRequest{
		Name: g.Name, Mode: g.Mode, Members: g.Members, Backups: g.Backups, Sticky: g.Sticky, Weights: g.Weights,
		Draining: draining, Forwards: g.Forwards, Enable: g.Enabled, RelayId: row.RelayId,
	})
	if err != nil || !req.Cut {
		return v, err
	}
	var end model.TunnelEnd
	if err := database.GetDB().First(&end, req.TunnelId).Error; err != nil {
		return v, err
	}
	if row.RelayId > 0 {
		return v, relayGroupCallError(s.relayCall(row.RelayId, http.MethodPost, "groups/cut", url.Values{"pairId": {row.PairId}, "tunnel": {end.PairId}}, nil))
	}
	// The rules must send new connections elsewhere first, or what is cut comes straight back.
	s.Reconcile()
	if w, ok := tunnelManager().(groupWatcher); ok {
		w.CutGroupMember(id, req.TunnelId)
	}
	return v, nil
}

// CutPlacedMember ends the connections a placed group still has on one tunnel of this relay, for
// the panel that placed it.
func (s *TunnelService) CutPlacedMember(pairID, tunnelPairID string) error {
	var row model.TunnelGroup
	if err := database.GetDB().Where("pair_id = ? AND relay_id = 0", strings.TrimSpace(pairID)).First(&row).Error; err != nil {
		return common.NewError("no such group")
	}
	var end model.TunnelEnd
	if err := database.GetDB().Where("pair_id = ?", strings.TrimSpace(tunnelPairID)).First(&end).Error; err != nil {
		return common.NewErrorf("this relay has no end of tunnel %s", tunnelPairID)
	}
	s.Reconcile()
	if w, ok := tunnelManager().(groupWatcher); ok {
		w.CutGroupMember(row.Id, end.Id)
	}
	return nil
}
