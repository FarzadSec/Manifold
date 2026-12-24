package service

import (
	"errors"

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
