package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// What a reseller route acts on, so the guard knows which users to check before the handler runs.
type resellerTarget int

const (
	targetNone resellerTarget = iota
	targetEmailRead
	targetEmailWrite
	targetBodyWrite
	// targetBodyRead checks the users a body names, or none when it asks for all of its own.
	targetBodyRead
	targetSubID
	targetRecordID
)

var resellerClientRoutes = map[string]resellerTarget{
	"GET /clients/list":                  targetNone,
	"GET /clients/list/paged":            targetNone,
	"POST /clients/onlines":              targetNone,
	"POST /clients/lastOnline":           targetNone,
	"POST /clients/renewalPreview":       targetNone,
	"POST /clients/add":                  targetNone,
	"POST /clients/bulkCreate":           targetNone,
	"GET /clients/get/tgId/:tgId":        targetNone,
	"GET /clients/get":                   targetEmailRead,
	"GET /clients/get/:email":            targetEmailRead,
	"GET /clients/traffic/:email":        targetEmailRead,
	"GET /clients/usage/:email":          targetEmailRead,
	"GET /clients/links/:email":          targetEmailRead,
	"POST /clients/ips/:email":           targetEmailRead,
	"GET /clients/limits/:email":         targetEmailRead,
	"POST /clients/hwids/:email":         targetEmailRead,
	"GET /clients/get/subId/:subId":      targetSubID,
	"GET /clients/subLinks/:subId":       targetSubID,
	"GET /clients/subEntries/:subId":     targetSubID,
	"POST /clients/happLink/:id":         targetRecordID,
	"POST /clients/update":               targetEmailWrite,
	"POST /clients/update/:email":        targetEmailWrite,
	"POST /clients/del":                  targetEmailWrite,
	"POST /clients/del/:email":           targetEmailWrite,
	"POST /clients/:email/attach":        targetEmailWrite,
	"POST /clients/:email/detach":        targetEmailWrite,
	"POST /clients/:email/externalLinks": targetEmailWrite,
	"POST /clients/:email/accounts":      targetEmailWrite,
	"POST /clients/resetTraffic/:email":  targetEmailWrite,
	"POST /clients/clearIps/:email":      targetEmailWrite,
	"POST /clients/disconnect/:email":    targetEmailWrite,
	"DELETE /clients/hwids/:email":       targetEmailWrite,
	"DELETE /clients/hwids/:email/:id":   targetEmailWrite,
	"POST /clients/bulkAdjust":           targetBodyWrite,
	"POST /clients/bulkAttach":           targetBodyWrite,
	"POST /clients/bulkDetach":           targetBodyWrite,
	"POST /clients/bulkDel":              targetBodyWrite,
	"POST /clients/bulkEnable":           targetBodyWrite,
	"POST /clients/bulkDisable":          targetBodyWrite,
	"POST /clients/bulkResetTraffic":     targetBodyWrite,
	"POST /clients/exportCsv":            targetBodyRead,
	"POST /clients/configPack":           targetBodyRead,
}

var errUserNotFound = errors.New("user not found")

func refuse(c *gin.Context, err error) {
	c.AbortWithStatusJSON(http.StatusOK, gin.H{"success": false, "msg": err.Error()})
}

// clientAccess is what the request's account may do to users.
func clientAccess(c *gin.Context) service.ClientAccess {
	return service.ClientAccess{Actor: access.ActorFrom(c)}
}

// guardClientAccess keeps an actor scoped to its own users to those users, and holds every
// actor's changes to what its account and role allow.
func guardClientAccess(c *gin.Context) {
	ca := clientAccess(c)
	actor := ca.Actor
	route := c.Request.Method + " " + relAPIPath(c.FullPath())
	if !actor.ReadsOwnOnly() && !actor.WritesOwnOnly() {
		if err := checkUserPolicy(ca, route); err != nil {
			refuse(c, err)
			return
		}
		c.Next()
		return
	}
	kind, ok := resellerClientRoutes[route]
	if !ok {
		if !actor.IsReseller() {
			c.Next()
			return
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "msg": "your account is not permitted to do this"})
		return
	}
	var emails []string
	switch kind {
	case targetEmailRead, targetEmailWrite:
		email := c.Param("email")
		if email == "" {
			email = c.Query("email")
		}
		emails = []string{email}
	case targetBodyWrite, targetBodyRead:
		raw, err := io.ReadAll(c.Request.Body)
		if err != nil {
			refuse(c, err)
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(raw))
		var body struct {
			Emails []string `json:"emails"`
			All    bool     `json:"all"`
		}
		_ = json.Unmarshal(raw, &body)
		emails = body.Emails
		if kind == targetBodyRead && body.All && len(emails) == 0 {
			kind = targetNone
		}
	case targetSubID:
		if err := database.GetDB().Model(&model.ClientRecord{}).Where("sub_id = ?", c.Param("subId")).
			Pluck("email", &emails).Error; err != nil {
			refuse(c, err)
			return
		}
	case targetRecordID:
		id, _ := strconv.Atoi(c.Param("id"))
		var rec model.ClientRecord
		if err := database.GetDB().Select("email").First(&rec, id).Error; err == nil {
			emails = []string{rec.Email}
		}
	}
	if kind != targetNone && len(emails) == 0 {
		refuse(c, errUserNotFound)
		return
	}
	write := kind == targetEmailWrite || kind == targetBodyWrite
	if kind != targetNone && (write && actor.WritesOwnOnly() || !write && actor.ReadsOwnOnly()) {
		if err := ca.CheckOwned(emails); err != nil {
			refuse(c, err)
			return
		}
	}
	if kind == targetEmailWrite || kind == targetBodyWrite {
		if err := ca.CheckMayEdit(); err != nil {
			refuse(c, err)
			return
		}
	}
	if err := checkUserPolicy(ca, route); err != nil {
		refuse(c, err)
		return
	}
	c.Next()
}

// checkUserPolicy refuses a route the actor's account or role closes as a whole; what a request
// may set is judged by the service, on the values it is about to write.
func checkUserPolicy(ca service.ClientAccess, route string) error {
	if ca.Actor.Bounds() == nil && !ca.Actor.IsReseller() {
		return nil
	}
	switch route {
	case "POST /clients/bulkEnable":
		return ca.CheckMayEnable()
	case "POST /clients/bulkAdjust":
		return ca.CheckMayChangeLimits()
	case "POST /clients/resetTraffic/:email", "POST /clients/bulkResetTraffic", "POST /clients/updateTraffic/:email",
		"POST /clients/resetAllTraffics", "POST /clients/groups/resetTraffic":
		return ca.CheckMayResetUsage()
	}
	return nil
}

// ownedOnly keeps the items whose email the reseller owns; others pass everything through.
func ownedOnly[T any](c *gin.Context, items []T, email func(T) string) ([]T, error) {
	actor := access.ActorFrom(c)
	if !actor.ReadsOwnOnly() {
		return items, nil
	}
	owned, err := service.OwnedEmailSet(actor.UserId)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(items, func(it T) bool { return !owned[email(it)] }), nil
}

// ownedMap keeps the map entries whose email the reseller owns.
func ownedMap[V any](c *gin.Context, m map[string]V) (map[string]V, error) {
	actor := access.ActorFrom(c)
	if !actor.ReadsOwnOnly() {
		return m, nil
	}
	owned, err := service.OwnedEmailSet(actor.UserId)
	if err != nil {
		return nil, err
	}
	out := make(map[string]V, len(owned))
	for k, v := range m {
		if owned[k] {
			out[k] = v
		}
	}
	return out, nil
}
