package service

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// UnservedAccount returns the password of an account no engine serves and why it is not
// served, so that its user can be told; reason is "" for an account that is served or unknown.
func UnservedAccount(name string) (password, reason string) {
	db := database.GetDB()
	if db == nil || name == "" {
		return "", ""
	}
	var records []model.ClientRecord
	if err := db.Where("LOWER(email) = ?", strings.ToLower(name)).Limit(1).Find(&records).Error; err != nil || len(records) == 0 {
		return "", ""
	}
	var traffic []xray.ClientTraffic
	if err := db.Where("email = ?", records[0].Email).Limit(1).Find(&traffic).Error; err != nil {
		return "", ""
	}
	return records[0].Password, unservedReason(records[0], traffic, time.Now().UnixMilli())
}

func unservedReason(r model.ClientRecord, traffic []xray.ClientTraffic, nowMs int64) string {
	served := r.Enable
	total, used, expiry := r.TotalGB, int64(0), r.ExpiryTime
	if len(traffic) > 0 {
		t := traffic[0]
		served = served && t.Enable
		total, used, expiry = t.Total, t.Up+t.Down, t.ExpiryTime
	}
	switch {
	case served:
		return ""
	case expiry > 0 && expiry <= nowMs:
		return seats.ReasonExpired
	case total > 0 && used >= total:
		return seats.ReasonQuota
	}
	return seats.ReasonDisabled
}

// QuotaLeft returns what is left of each account's quota once unbilled is added to it, zero or
// less when it is spent; accounts without a quota or switched off are left out.
func (s *InboundService) QuotaLeft(unbilled map[string]int64) (map[string]int64, error) {
	left := map[string]int64{}
	for _, batch := range chunkStrings(slices.Sorted(maps.Keys(unbilled)), sqlInChunk) {
		var rows []xray.ClientTraffic
		if err := database.GetDB().Select("email", "up", "down", "total").
			Where("email IN ? AND enable = ? AND total > 0", batch, true).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			left[r.Email] = r.Total - r.Up - r.Down - unbilled[r.Email]
		}
	}
	return left, nil
}
