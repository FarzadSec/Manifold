package service

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
)

// Reseller reset cycles.
const (
	CycleNone    = "none"
	CycleWeekly  = "weekly"
	CycleMonthly = "monthly"
	CycleYearly  = "yearly"
)

// chargeOwnerUsage adds traffic to each owning account in the transaction that adds it to the
// users themselves, so a reseller pays exactly what was used while it owned the user.
func chargeOwnerUsage(tx *gorm.DB, usage map[string]int64) error {
	emails := make([]string, 0, len(usage))
	for email, bytes := range usage {
		if bytes > 0 {
			emails = append(emails, email)
		}
	}
	if len(emails) == 0 {
		return nil
	}
	var rows []struct {
		Email   string
		OwnerId int
	}
	if err := tx.Model(&model.ClientRecord{}).Select("email", "owner_id").
		Where("owner_id > 0 AND email IN ?", emails).Scan(&rows).Error; err != nil {
		return err
	}
	byOwner := map[int]int64{}
	for _, r := range rows {
		byOwner[r.OwnerId] += usage[r.Email]
	}
	for _, owner := range slices.Sorted(maps.Keys(byOwner)) {
		bytes := byOwner[owner]
		if err := tx.Exec(`UPDATE users SET cycle_used = cycle_used + ?, total_used = total_used + ? WHERE id = ?`,
			bytes, bytes, owner).Error; err != nil {
			return err
		}
	}
	return nil
}

// CycleStartAt is when the reseller's current cycle began: the last reset day at midnight.
func CycleStartAt(now time.Time, cycle string, day, month int) time.Time {
	midnight := func(t time.Time) time.Time {
		y, m, d := t.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
	}
	clampDay := func(y int, m time.Month, d int) int {
		last := time.Date(y, m+1, 0, 0, 0, 0, 0, now.Location()).Day()
		return min(max(d, 1), last)
	}
	switch cycle {
	case CycleWeekly:
		want := time.Weekday(day % 7)
		if day < 1 || day > 7 {
			want = time.Monday
		}
		back := (int(now.Weekday()) - int(want) + 7) % 7
		return midnight(now.AddDate(0, 0, -back))
	case CycleMonthly:
		y, m, _ := now.Date()
		start := time.Date(y, m, clampDay(y, m, day), 0, 0, 0, 0, now.Location())
		if start.After(now) {
			py, pm, _ := start.AddDate(0, 0, -start.Day()).Date()
			start = time.Date(py, pm, clampDay(py, pm, day), 0, 0, 0, 0, now.Location())
		}
		return start
	case CycleYearly:
		mon := time.Month(min(max(month, 1), 12))
		y := now.Year()
		start := time.Date(y, mon, clampDay(y, mon, day), 0, 0, 0, 0, now.Location())
		if start.After(now) {
			start = time.Date(y-1, mon, clampDay(y-1, mon, day), 0, 0, 0, 0, now.Location())
		}
		return start
	default:
		return time.Time{}
	}
}

// resellerSuspension is the reason a reseller's users must be off now, or "".
func resellerSuspension(r *model.User, nowMs int64) string {
	if r.ExpiresAt > 0 && nowMs >= r.ExpiresAt {
		return access.SuspendedExpired
	}
	if r.VolumeBytes > 0 && r.CycleUsed >= r.VolumeBytes {
		return access.SuspendedVolume
	}
	return ""
}

// ResellerService keeps every reseller inside its allowance.
type ResellerService struct{}

// Enforce starts new cycles, then switches an account's users off when its allowance runs out
// or it is switched off, as its role says, and back on after; users off by hand stay off.
func (s *ResellerService) Enforce(inboundSvc *InboundService, now time.Time) error {
	db := database.GetDB()
	var accounts []model.User
	if err := db.Where("tier = ? OR disabled = ? OR users_off = ?", access.TierReseller, true, true).
		Find(&accounts).Error; err != nil {
		return err
	}
	var errs []error
	for i := range accounts {
		if err := s.enforceOne(db, inboundSvc, &accounts[i], now); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// EnforceAccount applies Enforce to one account at once, after an admin changes it.
func (s *ResellerService) EnforceAccount(inboundSvc *InboundService, id int, now time.Time) error {
	db := database.GetDB()
	var acc model.User
	if err := db.First(&acc, id).Error; err != nil {
		return err
	}
	return s.enforceOne(db, inboundSvc, &acc, now)
}

// usersOffFor reports whether an account's users must be off: a used-up allowance switches
// them off unless the role keeps them, a switched-off account only when the role says so.
func usersOffFor(acc *model.User, suspended string) bool {
	if suspended == "" && !acc.Disabled {
		return false
	}
	role := roleOf(*acc)
	if suspended != "" && (role == nil || !role.KeepUsersWhenLimited) {
		return true
	}
	return acc.Disabled && role != nil && role.UsersOffWhenDisabled
}

func (s *ResellerService) enforceOne(db *gorm.DB, inboundSvc *InboundService, r *model.User, now time.Time) error {
	want := ""
	if r.Tier == access.TierReseller {
		if err := startCycle(db, r, now); err != nil {
			return err
		}
		want = resellerSuspension(r, now.UnixMilli())
	}
	// Off on every run: a renewal or a reset cycle may have switched a user back on since the last.
	if off := usersOffFor(r, want); off || r.UsersOff {
		if err := s.switchUsers(db, inboundSvc, r, off); err != nil {
			return err
		}
	}
	if want == r.Suspended {
		return nil
	}
	if want == access.SuspendedExpired {
		if err := db.Exec(`UPDATE users SET login_epoch = login_epoch + 1 WHERE id = ?`, r.Id).Error; err != nil {
			return err
		}
	}
	return db.Model(&model.User{}).Where("id = ?", r.Id).Update("suspended", want).Error
}

// switchUsers turns an account's enabled users off, marking them, or turns the marked ones back on.
func (s *ResellerService) switchUsers(db *gorm.DB, inboundSvc *InboundService, r *model.User, off bool) error {
	if !off {
		if err := s.restoreUsers(db, inboundSvc, r.Id); err != nil {
			return err
		}
		return db.Model(&model.User{}).Where("id = ?", r.Id).Update("users_off", false).Error
	}
	var emails []string
	if err := db.Model(&model.ClientRecord{}).Where("owner_id = ? AND enable = ?", r.Id, true).
		Pluck("email", &emails).Error; err != nil {
		return err
	}
	if len(emails) > 0 {
		if err := setOwnedEnable(inboundSvc, emails, false); err != nil {
			return err
		}
		if err := db.Model(&model.ClientRecord{}).Where("owner_id = ? AND email IN ?", r.Id, emails).
			Update("owner_suspended", true).Error; err != nil {
			return err
		}
		logger.Infof("account %q: %d users switched off", r.Username, len(emails))
	}
	if r.UsersOff {
		return nil
	}
	return db.Model(&model.User{}).Where("id = ?", r.Id).Update("users_off", true).Error
}

// setOwnedEnable switches users on or off, and Xray with them where that takes a restart.
func setOwnedEnable(inboundSvc *InboundService, emails []string, enable bool) error {
	_, needRestart, err := (&ClientService{}).BulkSetEnable(inboundSvc, emails, enable)
	if needRestart {
		(&XrayService{}).SetToNeedRestart()
	}
	return err
}

func startCycle(db *gorm.DB, r *model.User, now time.Time) error {
	if r.ResetCycle != "" && r.ResetCycle != CycleNone {
		start := CycleStartAt(now, r.ResetCycle, r.ResetDay, r.ResetMonth).UnixMilli()
		if start > r.CycleStart {
			if err := db.Model(&model.User{}).Where("id = ?", r.Id).
				Updates(map[string]any{"cycle_start": start, "cycle_used": 0}).Error; err != nil {
				return err
			}
			r.CycleStart, r.CycleUsed = start, 0
		}
	}
	return nil
}

// restoreUsers switches back on the users a reseller's suspension switched off.
func (s *ResellerService) restoreUsers(db *gorm.DB, inboundSvc *InboundService, ownerID int) error {
	var emails []string
	if err := db.Model(&model.ClientRecord{}).Where("owner_id = ? AND owner_suspended = ?", ownerID, true).
		Pluck("email", &emails).Error; err != nil {
		return err
	}
	if len(emails) == 0 {
		return nil
	}
	if err := setOwnedEnable(inboundSvc, emails, true); err != nil {
		return err
	}
	return db.Model(&model.ClientRecord{}).Where("email IN ?", emails).Update("owner_suspended", false).Error
}

// ReleaseUsers hands every user of an account to the panel, switching back on those its
// suspension switched off, when the account is deleted.
func (s *ResellerService) ReleaseUsers(inboundSvc *InboundService, ownerID int) error {
	db := database.GetDB()
	if err := s.restoreUsers(db, inboundSvc, ownerID); err != nil {
		return err
	}
	return db.Model(&model.ClientRecord{}).Where("owner_id = ?", ownerID).Update("owner_id", 0).Error
}

// NotOwned returns the names of the list that are not users of the account. A name means the
// record stored under it, letter case included, whether its handler trims the name or not.
func NotOwned(ownerID int, emails []string) ([]string, error) {
	spelled := make([]string, 0, 2*len(emails))
	for _, e := range emails {
		spelled = append(spelled, e, strings.TrimSpace(e))
	}
	owners := make(map[string]int, len(emails))
	for _, batch := range chunkStrings(uniqueNonEmptyStrings(spelled), sqlInChunk) {
		var rows []model.ClientRecord
		if err := database.GetDB().Select("email", "owner_id").Where("email IN ?", batch).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			owners[r.Email] = r.OwnerId
		}
	}
	var out []string
	for _, e := range uniqueNonEmptyStrings(emails) {
		trimmed := strings.TrimSpace(e)
		asIs, found := owners[e]
		clean, foundClean := owners[trimmed]
		if !found && !foundClean || found && asIs != ownerID || foundClean && clean != ownerID {
			out = append(out, trimmed)
		}
	}
	slices.Sort(out)
	return out, nil
}

// OwnedEmailSet is every email the account owns, as it is stored, for filtering lists.
func OwnedEmailSet(ownerID int) (map[string]bool, error) {
	var emails []string
	if err := database.GetDB().Model(&model.ClientRecord{}).Where("owner_id = ?", ownerID).
		Pluck("email", &emails).Error; err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(emails))
	for _, e := range emails {
		set[e] = true
	}
	return set, nil
}

// CountOwned is how many users the account owns.
func CountOwned(ownerID int) (int64, error) {
	var n int64
	err := database.GetDB().Model(&model.ClientRecord{}).Where("owner_id = ?", ownerID).Count(&n).Error
	return n, err
}

// SetOwner hands users to an account (0 is the panel).
func SetOwner(emails []string, ownerID int) error {
	for _, batch := range chunkStrings(trimmedUniqueEmails(emails), sqlInChunk) {
		if err := database.GetDB().Model(&model.ClientRecord{}).Where("email IN ?", batch).
			Updates(map[string]any{"owner_id": ownerID, "owner_suspended": false}).Error; err != nil {
			return err
		}
	}
	return nil
}

// ChangeOwner hands users to another account (0 is the panel); a reseller's user limit is
// checked once for the whole selection, and a suspended reseller takes no users.
func (s *ClientService) ChangeOwner(inboundSvc *InboundService, emails []string, ownerID int) error {
	clean := trimmedUniqueEmails(emails)
	if len(clean) == 0 {
		return common.NewError("no users selected")
	}
	if ownerID > 0 {
		var acc model.User
		if err := database.GetDB().First(&acc, ownerID).Error; err != nil {
			return common.NewError("the chosen owner does not exist")
		}
		if acc.Tier == access.TierReseller {
			already, err := NotOwned(ownerID, clean)
			if err != nil {
				return err
			}
			if err := checkOwnerRoom(acc, roleOf(acc), len(already)); err != nil {
				return err
			}
			if acc.Suspended != "" {
				return common.NewError("that reseller's allowance is used up")
			}
		}
	}
	var suspended []string
	if err := database.GetDB().Model(&model.ClientRecord{}).Where("email IN ? AND owner_suspended = ?", clean, true).
		Pluck("email", &suspended).Error; err != nil {
		return err
	}
	if len(suspended) > 0 {
		if err := setOwnedEnable(inboundSvc, suspended, true); err != nil {
			return err
		}
	}
	return SetOwner(clean, ownerID)
}
