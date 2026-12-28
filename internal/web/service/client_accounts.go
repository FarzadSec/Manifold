package service

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
)

// maxServiceAccounts matches what a sales bot sells per purchase.
const maxServiceAccounts = 20

// ClientAccountsRequest sets how many accounts one sold service has: one per person, each with
// its own WireGuard key and logins. Accounts names the service's accounts after the first, in order.
type ClientAccountsRequest struct {
	Count      int      `json:"count" example:"2"`
	Accounts   []string `json:"accounts,omitempty" example:"[\"ali_2\"]"`
	UserLimit  *int     `json:"userLimit,omitempty" example:"1"`
	LimitIP    *int     `json:"limitIp,omitempty" example:"0"`
	LimitHwid  *int     `json:"limitHwid,omitempty" example:"2"`
	SpeedLimit *int     `json:"speedLimit,omitempty" example:"0"`
}

// ClientAccount is one account of a service after the change.
type ClientAccount struct {
	Email   string `json:"email" example:"ali_2"`
	SubID   string `json:"subId" example:"3f6c2a9e8b7d4c1f"`
	Created bool   `json:"created" example:"true"`
}

// ClientAccountsResult lists the service's accounts in order and those taken away.
type ClientAccountsResult struct {
	Accounts []ClientAccount `json:"accounts"`
	Removed  []string        `json:"removed" example:"[]"`
}

// accountsMu keeps two requests from both making the same next account of a service.
var accountsMu sync.Mutex

// SetAccounts makes the service of email have req.Count accounts, as a fresh purchase of that many
// would: new ones copy the first account's plan and inbounds with credentials of their own.
func (s *ClientService) SetAccounts(ca ClientAccess, inboundSvc *InboundService, email string, req ClientAccountsRequest) (ClientAccountsResult, bool, error) {
	accountsMu.Lock()
	defer accountsMu.Unlock()
	var result ClientAccountsResult
	base, members, err := s.checkAccountsRequest(ca, email, req)
	if err != nil {
		return result, false, err
	}
	keep, remove := members, []*model.ClientRecord(nil)
	if len(members) > req.Count-1 {
		keep, remove = members[:req.Count-1], members[req.Count-1:]
	}
	baseInbounds, err := s.GetInboundIdsForEmail(nil, base.Email)
	if err != nil {
		return result, false, err
	}
	if len(baseInbounds) == 0 && req.Count > 1+len(keep) {
		return result, false, common.NewError("the user is on no inbound to copy:", base.Email)
	}
	adding := req.Count - 1 - len(keep)
	var payloads []*ClientCreatePayload
	owner := base.OwnerId
	if adding > 0 {
		for position := 2 + len(keep); position <= req.Count; position++ {
			name, nameErr := freeAccountName(base.Email, position)
			if nameErr != nil {
				return result, false, nameErr
			}
			payloads = append(payloads, &ClientCreatePayload{Client: accountCopy(base, name), InboundIds: baseInbounds, LimitHwid: base.LimitHwid})
		}
		if owner, err = s.checkAccountRoom(ca, base, payloads); err != nil {
			return result, false, err
		}
	}

	// A removal cannot be undone, so a downgrade removes before the limits change: one that fails
	// leaves the plan's limits as they were. A downgrade adds nothing.
	removedRestart := false
	for _, rec := range remove {
		restart, delErr := s.DeleteByEmail(inboundSvc, rec.Email, false)
		removedRestart = removedRestart || restart
		if delErr != nil {
			if len(result.Removed) > 0 {
				delErr = fmt.Errorf("%w (already removed: %s)", delErr, strings.Join(result.Removed, ", "))
			}
			return ClientAccountsResult{}, removedRestart, fmt.Errorf("removing %s: %w", rec.Email, delErr)
		}
		result.Removed = append(result.Removed, rec.Email)
	}
	restore, needRestart, err := s.applyAccountLimits(ca, inboundSvc, append([]*model.ClientRecord{base}, keep...), req)
	needRestart = needRestart || removedRestart
	if err != nil {
		restored := restore()
		return result, needRestart || restored, err
	}
	created := make([]string, 0, adding)
	undo := func() bool {
		r := false
		for _, e := range created {
			restart, _ := s.DeleteByEmail(inboundSvc, e, false)
			r = r || restart
		}
		return restore() || r
	}
	if adding > 0 {
		if base, err = s.GetRecordByEmail(nil, base.Email); err != nil {
			undone := undo()
			return result, needRestart || undone, err
		}
	}
	for i, payload := range payloads {
		payload.Client = accountCopy(base, payload.Client.Email)
		payload.LimitHwid = base.LimitHwid
		restart, createErr := s.CreateOwned(inboundSvc, payload, owner)
		needRestart = needRestart || restart
		if createErr != nil {
			if _, getErr := s.GetRecordByEmail(nil, payload.Client.Email); getErr == nil {
				created = append(created, payload.Client.Email)
			}
			undone := undo()
			return result, needRestart || undone, fmt.Errorf("account %d: %w", 2+len(keep)+i, createErr)
		}
		created = append(created, payload.Client.Email)
	}
	order := []string{base.Email}
	for _, rec := range keep {
		order = append(order, rec.Email)
	}
	order = append(order, created...)
	isNew := map[string]bool{}
	for _, e := range created {
		isNew[e] = true
	}
	for _, e := range order {
		rec, getErr := s.GetRecordByEmail(nil, e)
		if getErr != nil {
			return result, needRestart, getErr
		}
		result.Accounts = append(result.Accounts, ClientAccount{Email: rec.Email, SubID: rec.SubID, Created: isNew[e]})
	}
	if result.Removed == nil {
		result.Removed = []string{}
	}
	return result, needRestart, nil
}

// checkAccountsRequest refuses the whole request before anything is written.
func (s *ClientService) checkAccountsRequest(ca ClientAccess, email string, req ClientAccountsRequest) (*model.ClientRecord, []*model.ClientRecord, error) {
	if req.Count < 1 || req.Count > maxServiceAccounts {
		return nil, nil, common.NewErrorf("count must be 1 to %d", maxServiceAccounts)
	}
	for name, v := range map[string]*int{"userLimit": req.UserLimit, "limitIp": req.LimitIP, "limitHwid": req.LimitHwid, "speedLimit": req.SpeedLimit} {
		if v != nil && *v < 0 {
			return nil, nil, common.NewError(name, "cannot be negative")
		}
	}
	if req.SpeedLimit != nil {
		if err := validateClientSpeedLimit(*req.SpeedLimit); err != nil {
			return nil, nil, err
		}
	}
	base, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return nil, nil, common.NewError("user not found:", email)
	}
	db := database.GetDB()
	seen := map[int]bool{base.Id: true}
	members := make([]*model.ClientRecord, 0, len(req.Accounts))
	for _, name := range req.Accounts {
		rec, getErr := s.GetRecordByEmail(nil, name)
		if getErr != nil {
			return nil, nil, common.NewError("user not found:", name)
		}
		if seen[rec.Id] {
			return nil, nil, common.NewError("an account is listed twice or is the first one:", name)
		}
		if same, sameErr := SameUser(db, base.Email, rec.Email); sameErr != nil || same {
			return nil, nil, common.NewError("an account is listed twice or is the first one:", name)
		}
		seen[rec.Id] = true
		members = append(members, rec)
	}
	if len(members) >= maxServiceAccounts {
		return nil, nil, common.NewErrorf("a service has at most %d accounts", maxServiceAccounts)
	}
	if ca.Actor.WritesOwnOnly() {
		names := []string{base.Email}
		for _, rec := range members {
			names = append(names, rec.Email)
		}
		if err := ca.CheckOwned(names); err != nil {
			return nil, nil, err
		}
	}
	return base, members, nil
}

// checkAccountRoom runs the new accounts through the checks every new user passes. They belong
// to the first account's owner, so a reseller pays for each account of its customer.
func (s *ClientService) checkAccountRoom(ca ClientAccess, base *model.ClientRecord, payloads []*ClientCreatePayload) (int, error) {
	owner, err := ca.PrepareCreate(payloads, 0, base.OwnerId, nil, time.Now())
	if err != nil {
		return 0, err
	}
	if owner != base.OwnerId && base.OwnerId > 0 {
		var acc model.User
		if err := database.GetDB().First(&acc, base.OwnerId).Error; err != nil {
			return 0, err
		}
		if acc.Tier == access.TierReseller {
			if err := checkOwnerRoom(acc, roleOf(acc), len(payloads)); err != nil {
				return 0, err
			}
		}
	}
	return base.OwnerId, nil
}

// applyAccountLimits sets the requested limits on accounts that differ; restore puts back the old ones.
func (s *ClientService) applyAccountLimits(ca ClientAccess, inboundSvc *InboundService, recs []*model.ClientRecord, req ClientAccountsRequest) (func() bool, bool, error) {
	type change struct{ email, back string }
	var done []change
	restore := func() bool {
		needRestart := false
		for i := len(done) - 1; i >= 0; i-- {
			r, err := s.UpdateByEmailJSON(ca, inboundSvc, done[i].email, []byte(done[i].back))
			needRestart = needRestart || r
			if err != nil {
				return needRestart
			}
		}
		return needRestart
	}
	needRestart := false
	for _, rec := range recs {
		want, back := map[string]int{}, map[string]int{}
		set := func(key string, v *int, current int) {
			if v != nil && *v != current {
				want[key], back[key] = *v, current
			}
		}
		set("userLimit", req.UserLimit, rec.UserLimit)
		set("limitIp", req.LimitIP, rec.LimitIP)
		set("limitHwid", req.LimitHwid, rec.LimitHwid)
		set("speedLimit", req.SpeedLimit, rec.SpeedLimit)
		if len(want) == 0 {
			continue
		}
		body, _ := json.Marshal(want)
		undo, _ := json.Marshal(back)
		r, err := s.UpdateByEmailJSON(ca, inboundSvc, rec.Email, body)
		needRestart = needRestart || r
		if err != nil {
			return restore, needRestart, fmt.Errorf("%s: %w", rec.Email, err)
		}
		done = append(done, change{rec.Email, string(undo)})
	}
	return restore, needRestart, nil
}

// accountCopy is the first account's plan under a new name; what identifies a person
// (keys, address, logins, subscription, port forwards) is left for the panel to make anew.
func accountCopy(base *model.ClientRecord, email string) model.Client {
	c := *base.ToClient()
	c.Email = email
	c.ID, c.Password, c.Auth, c.Secret, c.SubID = "", "", "", "", ""
	c.PrivateKey, c.PublicKey, c.PreSharedKey = "", "", ""
	c.AllowedIPs, c.AllowedIPsByInbound = nil, nil
	c.ForwardedPorts, c.Reverse = nil, nil
	c.CreatedAt, c.UpdatedAt = 0, 0
	return c
}

// freeAccountName is <first>_<position>, or that with a random tail when another user has it.
func freeAccountName(first string, position int) (string, error) {
	// A name stored before the rule may hold what a new one may not; the next account's is new.
	first = cleanClientName(first, "account")
	name := first + "_" + strconv.Itoa(position)
	db := database.GetDB()
	for range 8 {
		taken, err := emailTaken(db, name, 0)
		if err != nil {
			return "", err
		}
		if !taken {
			return name, nil
		}
		tail := make([]byte, 2)
		if _, err := rand.Read(tail); err != nil {
			return "", err
		}
		name = first + "_" + strconv.Itoa(position) + hex.EncodeToString(tail)[:3]
	}
	return "", errors.New("no free name for account " + strconv.Itoa(position) + " of " + strings.TrimSpace(first))
}
