package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type HwidRequest struct {
	Hwid        string
	UserAgent   string
	DeviceOS    string
	OsVersion   string
	DeviceModel string
}

type HwidGateResult struct {
	Allowed           bool
	Active            bool
	NotSupported      bool
	MaxDevicesReached bool
	LimitReached      bool
	Limit             int
	Registered        int
}

// HwidSlotStatus is the aggregate device-slot view exposed to subscribers:
// counters only, no hwid value or hash, no email, no device metadata.
type HwidSlotStatus struct {
	Active     bool `json:"active" example:"true"`
	Limit      int  `json:"limit" example:"2"`
	Registered int  `json:"registered" example:"1"`
	Remaining  int  `json:"remaining" example:"1"`
	Full       bool `json:"full" example:"false"`
}

const (
	minHwidLength         = 6
	hwidFingerprintLength = 12
	// hwidMetaLength is what is kept of each thing a device says of itself.
	hwidMetaLength = 128
	// devicesWithoutLimit is how many devices, and sessions of the app, a subscription without a
	// device limit keeps: a new one takes the place of the one longest unseen.
	devicesWithoutLimit = 200
)

var errClientHwidWriteNotSerialized = errors.New("client HWID write requires the serialized transaction")

type ClientHwidInfo struct {
	Id          int    `json:"id"`
	FirstSeen   int64  `json:"firstSeen"`
	LastSeen    int64  `json:"lastSeen"`
	UserAgent   string `json:"userAgent"`
	DeviceOS    string `json:"deviceOs"`
	OsVersion   string `json:"osVersion"`
	DeviceModel string `json:"deviceModel"`
	Fingerprint string `json:"fingerprint"`
}

func hashHwid(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func shortHwidFingerprint(hash string) string {
	if len(hash) <= hwidFingerprintLength {
		return hash
	}
	return hash[:hwidFingerprintLength]
}

func trimHwidMeta(s string) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > hwidMetaLength {
		return string(r[:hwidMetaLength])
	}
	return s
}

func normalizeHwidRequest(req HwidRequest) HwidRequest {
	return HwidRequest{
		Hwid:        strings.TrimSpace(req.Hwid),
		UserAgent:   trimHwidMeta(req.UserAgent),
		DeviceOS:    trimHwidMeta(req.DeviceOS),
		OsVersion:   trimHwidMeta(req.OsVersion),
		DeviceModel: trimHwidMeta(req.DeviceModel),
	}
}

// The subscription body is built for disabled clients too, so an expired,
// depleted or suspended client must keep holding the limit of its subId.
func effectiveHwidLimitForSubID(tx *gorm.DB, subID string) (int, error) {
	var limit int
	err := tx.Model(&model.ClientRecord{}).
		Where("sub_id = ?", subID).
		Select("COALESCE(MAX(limit_hwid), 0)").
		Scan(&limit).Error
	return limit, err
}

// subIDHasEnabledClient separates "no device limit" from "no such subscription":
// effectiveHwidLimitForSubID yields 0 for both.
func subIDHasEnabledClient(tx *gorm.DB, subID string) (bool, error) {
	var enabled int64
	err := tx.Model(&model.ClientRecord{}).
		Where("sub_id = ? AND enable = ?", subID, true).
		Count(&enabled).Error
	return enabled > 0, err
}

func (s *ClientService) EnforceHwidForSubID(subID string, req HwidRequest) (HwidGateResult, error) {
	var res HwidGateResult
	subID = strings.TrimSpace(subID)
	if subID == "" {
		res.Allowed = true
		return res, nil
	}

	db := database.GetDB()
	limit, err := effectiveHwidLimitForSubID(db, subID)
	if err != nil {
		return res, err
	}
	req = normalizeHwidRequest(req)
	if limit <= 0 {
		if len(req.Hwid) < minHwidLength {
			return HwidGateResult{Allowed: true}, nil
		}
		// The gate runs before the sub lookup; a subId no client owns gets no row.
		known, err := subIDHasEnabledClient(db, subID)
		if err != nil {
			return res, err
		}
		// A limit set since the read above sends the request through the gate below.
		if !known || trackUnlimitedHwid(db, subID, req) {
			return HwidGateResult{Allowed: true}, nil
		}
	}

	res.Active = true
	res.Limit = limit
	if len(req.Hwid) < minHwidLength {
		res.NotSupported = true
		return res, nil
	}
	hwidHash := hashHwid(req.Hwid)

	touch := func(tx *gorm.DB) (known bool, err error) {
		if known, err := touchHwid(tx, subID, hwidHash, req); err != nil || !known {
			return false, err
		}
		var count int64
		if err := tx.Model(&model.ClientHwid{}).Where("sub_id = ?", subID).Count(&count).Error; err != nil {
			return false, err
		}
		res.Allowed, res.Registered = true, int(count)
		res.LimitReached = res.Registered >= res.Limit
		return true, nil
	}
	if known, err := touch(db); err != nil || known {
		return res, err
	}
	// A new device goes through the serial writer: two at once both found the last slot free, on
	// PostgreSQL, and a limit lowered beside them was trimmed before they were in.
	err = runSerializedTx(func(tx *gorm.DB) error {
		limit, err := effectiveHwidLimitForSubID(tx, subID)
		if err != nil {
			return err
		}
		if limit <= 0 {
			res = HwidGateResult{Allowed: true}
			return nil
		}
		res.Active, res.Limit = true, limit
		if known, err := touch(tx); err != nil || known {
			return err
		}
		var devices []model.ClientHwid
		if err := tx.Where("sub_id = ?", subID).Order("last_seen").Find(&devices).Error; err != nil {
			return err
		}
		now := time.Now()
		if len(devices) == limit {
			if gone := abandonedDevice(devices, req, now); gone != nil {
				if err := tx.Delete(gone).Error; err != nil {
					return err
				}
				if err := endAppSessionsTx(tx, gone.HwidHash, subID); err != nil {
					return err
				}
				freed := gone.Id
				devices = slices.DeleteFunc(devices, func(d model.ClientHwid) bool { return d.Id == freed })
			}
		}
		res.Registered = len(devices)
		if len(devices) >= limit {
			res.MaxDevicesReached = true
			res.LimitReached = true
			return nil
		}
		at := now.UnixMilli()
		if err := tx.Create(&model.ClientHwid{SubID: subID, HwidHash: hwidHash, FirstSeen: at, LastSeen: at, UserAgent: req.UserAgent, DeviceOS: req.DeviceOS, OsVersion: req.OsVersion, DeviceModel: req.DeviceModel}).Error; err != nil {
			return err
		}
		res.Allowed = true
		res.Registered++
		res.LimitReached = res.Registered >= limit
		return nil
	})
	if err == nil && res.MaxDevicesReached {
		logRefusedDevice(db, subID, req)
	}
	return res, err
}

// touchHwid notes that a device was seen; false when the subscription does not know it.
func touchHwid(tx *gorm.DB, subID, hwidHash string, req HwidRequest) (known bool, err error) {
	seen := tx.Model(&model.ClientHwid{}).Where("sub_id = ? AND hwid_hash = ?", subID, hwidHash).Updates(map[string]any{
		"last_seen": time.Now().UnixMilli(), "user_agent": req.UserAgent, "device_os": req.DeviceOS, "os_version": req.OsVersion, "device_model": req.DeviceModel,
	})
	return seen.Error == nil && seen.RowsAffected > 0, seen.Error
}

const (
	// An app updates its subscription at least once a day; a device unseen this long is not in use.
	deviceAbandoned = 30 * 24 * time.Hour
	// Installed again, an app has a new ID: the same model with nothing heard of the old one.
	deviceReinstalled = 48 * time.Hour
)

// abandonedDevice picks the device of a full subscription whose slot a new one may take; whoever
// reinstalled an app or changed phones was locked out until an admin cleared the list.
func abandonedDevice(devices []model.ClientHwid, req HwidRequest, now time.Time) *model.ClientHwid {
	for i := range devices {
		d := &devices[i]
		unseen := now.Sub(time.UnixMilli(d.LastSeen))
		sameModel := req.DeviceModel != "" && d.DeviceModel == req.DeviceModel && d.DeviceOS == req.DeviceOS
		if unseen >= deviceAbandoned || sameModel && unseen >= deviceReinstalled {
			return d
		}
	}
	return nil
}

// logRefusedDevice keeps a device turned away where the admin looks for the account's refusals.
func logRefusedDevice(db *gorm.DB, subID string, req HwidRequest) {
	var emails []string
	if err := db.Model(&model.ClientRecord{}).Where("sub_id = ?", subID).Limit(20).Pluck("email", &emails).Error; err != nil {
		return
	}
	for _, email := range emails {
		seats.Local().Refuse(seats.Refusal{Account: email, Protocol: "subscription", Reason: seats.ReasonDevices, Remote: req.DeviceModel})
	}
}

// trackUnlimitedHwid lists devices of a sub with no HWID limit in the panel. It is
// best-effort: a failed write must not deny a subscription nothing restricts.
// False means the sub has a limit by now and no row was written.
func trackUnlimitedHwid(db *gorm.DB, subID string, req HwidRequest) bool {
	limited := false
	now := time.Now().UnixMilli()
	err := db.Transaction(func(tx *gorm.DB) error {
		// A row landing behind setClientLimitHwidByEmailTx's trim would stay registered
		// above the limit, so the caller's read does not count here.
		limit, err := effectiveHwidLimitForSubID(tx, subID)
		if err != nil {
			return err
		}
		if limited = limit > 0; limited {
			return nil
		}
		hwidHash := hashHwid(req.Hwid)
		if known, err := touchHwid(tx, subID, hwidHash, req); err != nil || known {
			return err
		}
		err = tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "sub_id"}, {Name: "hwid_hash"}},
			DoUpdates: clause.AssignmentColumns([]string{"last_seen", "user_agent", "device_os", "os_version", "device_model"}),
		}).Create(&model.ClientHwid{SubID: subID, HwidHash: hwidHash, FirstSeen: now, LastSeen: now, UserAgent: req.UserAgent, DeviceOS: req.DeviceOS, OsVersion: req.OsVersion, DeviceModel: req.DeviceModel}).Error
		if err != nil {
			return err
		}
		return trimClientHwidsForSubID(tx, subID, devicesWithoutLimit)
	})
	if err != nil {
		logger.Warning("track HWID for unlimited subscription failed:", err)
	}
	return !limited
}

// HwidSlotStatusForSubID is SELECT-only: it must never write client_hwids or
// last_seen. It shares the gate's limit query, so limit == limit enforced.
func (s *ClientService) HwidSlotStatusForSubID(subID string) (status HwidSlotStatus, found bool, err error) {
	subID = strings.TrimSpace(subID)
	if subID == "" {
		return status, false, nil
	}

	db := database.GetDB()
	known, err := subIDHasEnabledClient(db, subID)
	if err != nil || !known {
		return status, false, err
	}

	limit, err := effectiveHwidLimitForSubID(db, subID)
	if err != nil {
		return status, false, err
	}
	if limit <= 0 {
		return status, true, nil
	}

	var registered int64
	if err := db.Model(&model.ClientHwid{}).Where("sub_id = ?", subID).Count(&registered).Error; err != nil {
		return status, false, err
	}
	status.Active = true
	status.Limit = limit
	status.Registered = int(registered)
	status.Remaining = max(limit-status.Registered, 0)
	status.Full = status.Registered >= limit
	return status, true, nil
}

func (s *ClientService) ListClientHwids(email string) ([]ClientHwidInfo, error) {
	rec, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return nil, err
	}
	subID := strings.TrimSpace(rec.SubID)
	if subID == "" {
		return nil, nil
	}
	var rows []model.ClientHwid
	if err := database.GetDB().
		Where("sub_id = ?", subID).
		Order("last_seen DESC").
		Order("id DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]ClientHwidInfo, 0, len(rows))
	for _, r := range rows {
		out = append(out, ClientHwidInfo{
			Id:          r.Id,
			FirstSeen:   r.FirstSeen,
			LastSeen:    r.LastSeen,
			UserAgent:   r.UserAgent,
			DeviceOS:    r.DeviceOS,
			OsVersion:   r.OsVersion,
			DeviceModel: r.DeviceModel,
			Fingerprint: shortHwidFingerprint(r.HwidHash),
		})
	}
	return out, nil
}

func (s *ClientService) ClearClientHwids(email string) error {
	rec, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return err
	}
	subID := strings.TrimSpace(rec.SubID)
	if subID == "" {
		return nil
	}
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("sub_id = ?", subID).Delete(&model.ClientHwid{}).Error; err != nil {
			return err
		}
		return endAppSessionsTx(tx, "", subID)
	})
}

// DeleteClientHwid removes one device, scoped to the client's sub_id: ids
// are a global auto-increment, so an id outside this subscription won't match.
func (s *ClientService) DeleteClientHwid(email string, id int) error {
	rec, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return err
	}
	subID := strings.TrimSpace(rec.SubID)
	if subID == "" {
		return errors.New("client has no subscription id")
	}
	return database.GetDB().Transaction(func(tx *gorm.DB) error {
		var row model.ClientHwid
		err := tx.Where("sub_id = ? AND id = ?", subID, id).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errors.New("device not found")
		}
		if err != nil {
			return err
		}
		if err := tx.Delete(&row).Error; err != nil {
			return err
		}
		return endAppSessionsTx(tx, row.HwidHash, subID)
	})
}

// Serialize the limit write and trim with SyncInbound and client deletion.
func (s *ClientService) setClientLimitHwidByEmail(email string, limit int) error {
	return runSerializedTx(func(tx *gorm.DB) error {
		return s.setClientLimitHwidByEmailTx(tx, email, limit)
	})
}

func (s *ClientService) setClientLimitHwidByEmailTx(tx *gorm.DB, email string, limit int) error {
	if !isSerializedTx(tx) {
		return errClientHwidWriteNotSerialized
	}
	if limit < 0 {
		limit = 0
	}
	var rec model.ClientRecord
	if err := tx.Where("email = ?", email).First(&rec).Error; err != nil {
		return err
	}
	if err := tx.Model(&model.ClientRecord{}).Where("id = ?", rec.Id).UpdateColumn("limit_hwid", limit).Error; err != nil {
		return err
	}
	subID := strings.TrimSpace(rec.SubID)
	if subID == "" {
		return nil
	}
	effective, err := effectiveHwidLimitForSubID(tx, subID)
	if err != nil {
		return err
	}
	return trimClientHwidsForSubID(tx, subID, effective)
}

func trimClientHwidsForSubID(tx *gorm.DB, subID string, limit int) error {
	subID = strings.TrimSpace(subID)
	if subID == "" || limit <= 0 {
		return nil
	}
	var keep []int
	if err := tx.Model(&model.ClientHwid{}).
		Where("sub_id = ?", subID).
		Order("last_seen DESC").
		Order("id DESC").
		Limit(limit).
		Pluck("id", &keep).Error; err != nil {
		return err
	}
	if len(keep) == 0 {
		return tx.Where("sub_id = ?", subID).Delete(&model.ClientHwid{}).Error
	}
	return tx.Where("sub_id = ? AND id NOT IN ?", subID, keep).Delete(&model.ClientHwid{}).Error
}

func clearClientHwidsBySubIDTx(tx *gorm.DB, subIDs ...string) error {
	if !isSerializedTx(tx) {
		return errClientHwidWriteNotSerialized
	}
	clean := make([]string, 0, len(subIDs))
	seen := map[string]struct{}{}
	for _, subID := range subIDs {
		subID = strings.TrimSpace(subID)
		if subID == "" {
			continue
		}
		if _, ok := seen[subID]; ok {
			continue
		}
		seen[subID] = struct{}{}
		clean = append(clean, subID)
	}
	for _, batch := range chunkStrings(clean, sqlInChunk) {
		if err := tx.Where("sub_id IN ?", batch).Delete(&model.ClientHwid{}).Error; err != nil {
			return err
		}
		if err := endAppSessionsTx(tx, "", batch...); err != nil {
			return err
		}
	}
	return nil
}
