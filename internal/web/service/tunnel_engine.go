package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
)

// TunnelEngines is what this server runs its BackPack tunnels with: a panel asks it of the relays it
// manages before it sends them a tunnel they could not run.
type TunnelEngines struct {
	Arch string `json:"arch" example:"amd64"`
	// V1 and V2 say whether each BackPack release is installed.
	V1 bool `json:"v1" example:"true"`
	V2 bool `json:"v2" example:"true"`
	// Folder is where an admin may put a helper's archive by hand.
	Folder  string                `json:"folder" example:"/usr/local/manifold/bin/helpers"`
	Helpers []tunnel.HelperStatus `json:"helpers"`
}

// TunnelUpgrade is a BackPack 1 tunnel with what it would become on BackPack 2.
type TunnelUpgrade struct {
	Id   int    `json:"id" example:"3"`
	Name string `json:"name" example:"uk-relay"`
	Role string `json:"role" example:"client"`
	From string `json:"from" example:"l3:udp"`
	To   string `json:"to" example:"l3:awg"`
	// Changes are the codes of what else changes: protocol, noInterface, sharedBuffers, newToken.
	Changes []string `json:"changes" example:"[\"protocol\"]"`
	RelayId int      `json:"relayId" example:"1"`
	// Error is why it cannot be moved, "" when it can.
	Error string `json:"error,omitempty" example:""`
}

// TunnelUpgradeResult is one tunnel's move: Code is the other end's new pairing code when no managed
// relay was there to take it.
type TunnelUpgradeResult struct {
	Id    int    `json:"id" example:"3"`
	Name  string `json:"name" example:"uk-relay"`
	Error string `json:"error,omitempty" example:""`
	Code  string `json:"code,omitempty" example:"manifold-tunnel://eyJ2Ijoz..."`
}

func fileIsThere(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// Engines reports the BackPack releases and helper programs of this server.
func (s *TunnelService) Engines() TunnelEngines {
	return TunnelEngines{
		Arch: runtime.GOARCH, V1: fileIsThere(tunnel.BackPackPath()), V2: fileIsThere(tunnel.BackPack2Path()),
		Folder: tunnel.HelperFolder(), Helpers: tunnel.Helpers(),
	}
}

// relayEngines asks a relay what it runs; one from before 0.28 has no such page.
func (s *TunnelService) relayEngines(relayID int) (TunnelEngines, error) {
	var e TunnelEngines
	err := s.relayCall(relayID, http.MethodGet, "engines", nil, &e)
	if err != nil && strings.Contains(err.Error(), "404") {
		var row model.TunnelRelay
		database.GetDB().First(&row, relayID)
		return e, common.NewErrorf("relay %q runs Manifold %s, which has no BackPack 2; update it to 0.28.0 or later first", row.Name, orUnknown(row.Version))
	}
	if err == nil && !e.V2 {
		return e, common.NewError("the relay has no BackPack 2 program; reinstall or update Manifold there")
	}
	return e, err
}

func orUnknown(version string) string {
	if version == "" {
		return "of an unknown version"
	}
	return version
}

// requireV2OnRelay refuses a BackPack 2 tunnel whose relay cannot run it before anything is saved: a
// relay that took one such tunnel already, stored, is not asked again.
func (s *TunnelService) requireV2OnRelay(t tunnel.Tunnel, relayID int, stored *tunnel.Tunnel) error {
	if !t.OnV2() || relayID == 0 || (stored != nil && stored.OnV2()) {
		return nil
	}
	_, err := s.relayEngines(relayID)
	return err
}

// nameForNative fills the address the certificate of a native tunnel names, on a relay that makes the
// tunnel itself: the one the client end will dial.
func (s *TunnelService) nameForNative(t *tunnel.TunnelSettings, role string) {
	if t.Engine != tunnel.EngineV2 || t.Transport != tunnel.TransportNative || role != tunnel.RoleServer || strings.TrimSpace(t.SNI) != "" {
		return
	}
	if t.SNI = strings.TrimSpace(t.PublicAddr); t.SNI == "" {
		t.SNI = s.PublicAddress()
	}
}

// upgradeOf works out what one stored tunnel becomes on BackPack 2. public finds this server's address,
// which takes a while where nothing answers, so it is asked once for all the tunnels that need it.
func (s *TunnelService) upgradeOf(row *model.TunnelEnd, public func() string) (tunnel.Tunnel, []string, error) {
	t, err := tunnelFromRow(row)
	if err != nil {
		return t, nil, err
	}
	addr := t.Settings.PublicAddr
	if addr == "" && t.ReachedByOther() {
		if addr = public(); addr == "" {
			return t, nil, errNoPublicAddress
		}
	}
	if addr == "" {
		addr = "192.0.2.1"
	}
	moved, changes, err := tunnel.UpgradeV2(t, addr)
	if err != nil {
		return t, nil, err
	}
	moved.ID = row.Id
	return moved, changes, s.checkConflicts(moved)
}

// Upgrades lists this server's BackPack 1 tunnels with what each would be on BackPack 2.
func (s *TunnelService) Upgrades() ([]TunnelUpgrade, error) {
	var rows []model.TunnelEnd
	if err := database.GetDB().Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := []TunnelUpgrade{}
	public := sync.OnceValue(s.PublicAddress)
	for i := range rows {
		t, err := tunnelFromRow(&rows[i])
		if err != nil || !t.OnV1() {
			continue
		}
		u := TunnelUpgrade{Id: t.ID, Name: t.Name, Role: t.Role, From: t.Protocol(), RelayId: rows[i].RelayId, Changes: []string{}}
		moved, changes, err := s.upgradeOf(&rows[i], public)
		if err != nil {
			u.Error = err.Error()
		} else {
			u.To, u.Changes = moved.Protocol(), append(u.Changes, changes...)
		}
		out = append(out, u)
	}
	return out, nil
}

// Upgrade moves the tunnels of ids, or every one when there are none, to BackPack 2. A managed relay
// gets its end first and this server's follows only when the relay says it took it; one that says
// nothing gets its old end back, since the two releases do not speak to each other.
func (s *TunnelService) Upgrade(ids []int) ([]TunnelUpgradeResult, error) {
	var rows []model.TunnelEnd
	if err := database.GetDB().Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := []TunnelUpgradeResult{}
	relays := map[int]error{}
	public := sync.OnceValue(s.PublicAddress)
	for i := range rows {
		row := &rows[i]
		if len(ids) > 0 && !slices.Contains(ids, row.Id) {
			continue
		}
		if t, err := tunnelFromRow(row); err != nil || !t.OnV1() {
			continue
		}
		if _, asked := relays[row.RelayId]; !asked && row.RelayId != 0 {
			_, relays[row.RelayId] = s.relayEngines(row.RelayId)
		}
		res := TunnelUpgradeResult{Id: row.Id, Name: row.Name}
		code, err := "", relays[row.RelayId]
		if err == nil {
			code, err = s.upgradeOne(row, public)
		}
		if res.Code = code; err != nil {
			res.Error = err.Error()
		}
		if errors.As(err, new(relayUnknown)) {
			relays[row.RelayId] = common.NewError("not moved, since the relay stopped answering while another tunnel was")
		}
		out = append(out, res)
	}
	s.RequestReconcile()
	return out, nil
}

// upgradeOne moves one tunnel, and returns the other end's code when an admin has to carry it.
func (s *TunnelService) upgradeOne(row *model.TunnelEnd, public func() string) (string, error) {
	moved, _, err := s.upgradeOf(row, public)
	if err != nil {
		return "", err
	}
	if row.RelayId != 0 {
		before, _ := tunnelFromRow(row)
		if err := s.pushTo(row.RelayId, moved); err != nil {
			if !errors.As(err, new(relaySilence)) {
				return "", fmt.Errorf("the relay did not take its new end, so nothing was changed: %w", err)
			}
			if back := s.pushBack(row.RelayId, before); back != nil {
				return "", back
			}
			return "", fmt.Errorf("the relay's answer was lost, so its old end was sent back and nothing was changed; move the tunnel again: %w", err)
		}
		if err := s.save(row, moved, row.RelayId); err != nil {
			return "", errors.Join(err, s.pushBack(row.RelayId, before))
		}
		return "", nil
	}
	addr, err := s.addressIfReached(moved)
	if err != nil {
		return "", err
	}
	code, err := tunnel.PairingCode(moved, addr)
	if err != nil {
		return "", common.NewError(err.Error())
	}
	return code, s.save(row, moved, 0)
}

// relayUnknown is a relay that may hold either end of a tunnel, since it answered neither.
type relayUnknown struct{ error }

func (e relayUnknown) Unwrap() error { return e.error }

// pushBack returns a relay to the end it had, trying twice since what lost one answer may lose the next.
func (s *TunnelService) pushBack(relayID int, before tunnel.Tunnel) error {
	err := s.pushTo(relayID, before)
	if err != nil {
		time.Sleep(relayRetryPause)
		err = s.pushTo(relayID, before)
	}
	if err == nil {
		return nil
	}
	var relay model.TunnelRelay
	_ = database.GetDB().First(&relay, relayID).Error
	return relayUnknown{fmt.Errorf("the relay was sent its new end and then its old one back and confirmed neither, so which of them it runs is not known and the tunnel may be down. Once relay %q can be reached, open and save this tunnel, which sends it the end that fits this server's: %w", relay.Name, err)}
}

// InstallHelper takes a helper's archive an admin or the managing panel sends to this server.
func (s *TunnelService) InstallHelper(tool string, archive io.Reader) error {
	if err := tunnel.InstallHelper(tool, archive); err != nil {
		return common.NewError(err.Error())
	}
	s.RequestReconcile()
	return nil
}

// relayRetryPause is how long a relay that did not answer is left before it is asked once more.
var relayRetryPause = 2 * time.Second

// supplyEvery is how often a relay that waits for a helper program is looked at again.
const supplyEvery = 30 * time.Second

// supplyRetry is how long a relay that could not be supplied is left alone.
const supplyRetry = 10 * time.Minute

// ServeRelayHelpers hands the relays this panel manages the helper programs their ends run, until ctx
// ends: a relay in Iran often cannot reach the site they are published on.
func (s *TunnelService) ServeRelayHelpers(ctx context.Context) {
	given := map[string]time.Time{}
	ticker := time.NewTicker(supplyEvery)
	defer ticker.Stop()
	for {
		s.supplyRelays(ctx, given)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// relayHelperNeeds lists, for each managed relay, the helper programs the ends it has from this panel run.
func relayHelperNeeds() (map[int][]string, error) {
	var rows []model.TunnelEnd
	if err := database.GetDB().Where("relay_id <> 0 AND enable = ?", true).Find(&rows).Error; err != nil {
		return nil, err
	}
	needs := map[int][]string{}
	for i := range rows {
		t, err := tunnelFromRow(&rows[i])
		if err != nil {
			continue
		}
		t.Role = tunnel.Opposite(t.Role)
		for _, tool := range tunnel.HelpersFor(t) {
			if !slices.Contains(needs[rows[i].RelayId], tool) {
				needs[rows[i].RelayId] = append(needs[rows[i].RelayId], tool)
			}
		}
	}
	return needs, nil
}

// supplyRelays sends what is missing; settled holds until when a relay's tool needs no more thought.
func (s *TunnelService) supplyRelays(ctx context.Context, settled map[string]time.Time) {
	needs, err := relayHelperNeeds()
	if err != nil {
		return
	}
	for relayID, tools := range needs {
		tools = slices.DeleteFunc(tools, func(tool string) bool {
			return time.Now().Before(settled[fmt.Sprint(relayID, tool)])
		})
		if len(tools) == 0 {
			continue
		}
		engines, err := s.relayEngines(relayID)
		if err != nil {
			continue
		}
		for _, tool := range tools {
			i := slices.IndexFunc(engines.Helpers, func(h tunnel.HelperStatus) bool { return h.Tool == tool })
			if i < 0 {
				continue
			}
			wait := 24 * time.Hour
			if !engines.Helpers[i].Installed {
				if err := s.sendHelper(ctx, relayID, tool, engines.Arch); err != nil {
					logger.Warning("tunnel: handing ", tool, " to relay ", relayID, ": ", err)
					wait = supplyRetry
				}
			}
			settled[fmt.Sprint(relayID, tool)] = time.Now().Add(wait)
		}
	}
}

// helperArchive opens a helper's archive for another server; tests serve their own.
var helperArchive = tunnel.HelperArchive

// sendHelper streams a helper's archive for the relay's architecture to it.
func (s *TunnelService) sendHelper(ctx context.Context, relayID int, tool, arch string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	archive, err := helperArchive(ctx, tool, arch)
	if err != nil {
		return err
	}
	defer archive.Close()
	body, w := io.Pipe()
	form := multipart.NewWriter(w)
	go func() {
		err := form.WriteField("tool", tool)
		if err == nil {
			var part io.Writer
			if part, err = form.CreateFormFile("archive", tool); err == nil {
				_, err = io.Copy(part, archive)
			}
		}
		_ = w.CloseWithError(errors.Join(err, form.Close()))
	}()
	defer body.Close()
	return s.relayDo(ctx, relayID, http.MethodPost, "helpers/install", form.FormDataContentType(), body, nil)
}

// relayCall sends one API request to a relay with its tunnel token.
func (s *TunnelService) relayCall(relayID int, method, path string, form url.Values, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if form == nil {
		return s.relayDo(ctx, relayID, method, path, "", nil, out)
	}
	return s.relayDo(ctx, relayID, method, path, "application/x-www-form-urlencoded", strings.NewReader(form.Encode()), out)
}
