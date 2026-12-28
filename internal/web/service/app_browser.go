package service

import (
	"errors"
	"maps"
	"slices"

	"github.com/mhsanaei/3x-ui/v3/internal/browserproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// browserAccessBatch keeps one attach, which rewrites the inbound's settings once, a small write.
const browserAccessBatch = 500

// GiveBrowserAccess attaches the users who lack one to the enabled browser inbounds, so customers
// can use the browser extension whatever plan they bought. Nothing happens while app access is off,
// which also leaves it to the master on a node.
func (s *AppService) GiveBrowserAccess() (needRestart bool, err error) {
	for _, on := range []func() (bool, error){s.settingService.GetAppEnable, s.settingService.GetAppBrowser} {
		if wanted, err := on(); err != nil || !wanted {
			return false, err
		}
	}
	db := database.GetDB()
	var inboundIDs []int
	if err := db.Model(&model.Inbound{}).Where("protocol = ? AND enable = ?", model.Browser, true).Order("id").Pluck("id", &inboundIDs).Error; err != nil {
		return false, err
	}
	for _, id := range inboundIDs {
		var emails []string
		attached := db.Table("client_inbounds").Select("client_id").Where("inbound_id = ?", id)
		if err := db.Model(&model.ClientRecord{}).Where("id NOT IN (?)", attached).Order("id").Pluck("email", &emails).Error; err != nil {
			return needRestart, err
		}
		for _, batch := range chunkStrings(emails, browserAccessBatch) {
			result, restart, attachErr := s.clientService.BulkAttach(&s.inboundService, batch, []int{id})
			needRestart = needRestart || restart
			if attachErr != nil {
				return needRestart, attachErr
			}
			if len(result.Errors) > 0 {
				err = errors.New(result.Errors[0])
			}
		}
	}
	return needRestart, err
}

// SignedOutBrowsers returns those of the given browsers that this panel signed in and that no longer
// are: signed out, removed from the account's devices, or without a slot of its device limit. It says
// nothing of accounts another panel leads: their devices signed in there.
func (s *AppService) SignedOutBrowsers(browsers browserproxy.Browsers) (browserproxy.Browsers, error) {
	if on, err := s.settingService.GetAppEnable(); err != nil || !on || len(browsers) == 0 {
		return nil, err
	}
	type signedIn struct {
		Email    string
		HwidHash *string
	}
	current := map[string][]string{}
	for _, batch := range chunkStrings(slices.Collect(maps.Keys(browsers)), sqlInChunk) {
		var rows []signedIn
		err := database.GetDB().Table("clients").
			Select("clients.email, app_sessions.hwid_hash").
			Joins(`LEFT JOIN app_sessions ON app_sessions.sub_id = clients.sub_id AND app_sessions.email = clients.email
				AND (NOT EXISTS (SELECT 1 FROM clients limited WHERE limited.sub_id = clients.sub_id AND limited.limit_hwid > 0)
					OR EXISTS (SELECT 1 FROM client_hwids WHERE client_hwids.sub_id = app_sessions.sub_id AND client_hwids.hwid_hash = app_sessions.hwid_hash))`).
			Where("clients.email IN ?", batch).
			Where("NOT EXISTS (SELECT 1 FROM client_global_traffics WHERE client_global_traffics.email = clients.email)").
			Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if current[row.Email] == nil {
				current[row.Email] = []string{}
			}
			if row.HwidHash != nil {
				current[row.Email] = append(current[row.Email], browserproxy.DeviceTag(*row.HwidHash))
			}
		}
	}
	out := browserproxy.Browsers{}
	for account, tags := range browsers {
		held, ours := current[account]
		for _, tag := range tags {
			if ours && !slices.Contains(held, tag) {
				out[account] = append(out[account], tag)
			}
		}
	}
	return out, nil
}
