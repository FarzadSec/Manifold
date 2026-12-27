package service

import (
	"reflect"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// plansOnlyMay says, for every field of a client, whether an account that sells from plans only
// may set it. A field is refused until it is decided here.
var plansOnlyMay = map[string]bool{
	// The customer: names, notes, contacts and the switch.
	"Email": true, "SubID": true, "Group": true, "Comment": true, "Contacts": true, "TgID": true, "Enable": true,
	// Credentials, and how the customer's app connects.
	"ID": true, "Password": true, "Auth": true, "Secret": true, "Security": true, "Flow": true,
	"PrivateKey": true, "PublicKey": true, "PreSharedKey": true, "AllowedIPs": true, "AllowedIPsByInbound": true,
	"KeepAlive": true, "ClientHostRuleIds": true, "AdTag": true,
	// What the plan sold: limits, and everything that renews them.
	"LimitIP": false, "UserLimit": false, "SpeedLimit": false, "LimitHwid": false, "TotalGB": false, "ExpiryTime": false,
	"Reset": false, "ResetDay": false, "ResetWeekday": false, "ResetMax": false,
	"TrafficReset": false, "TrafficResetDay": false, "TrafficResetMonth": false, "TrafficResetEvery": false, "TrafficResetCalendar": false,
	// The server's side: routes and listeners of its own, and the dates a reset cycle counts from.
	"Reverse": false, "ForwardedPorts": false, "CreatedAt": false, "UpdatedAt": false,
}

// changesFixedField reports whether now differs from was in a field a plans-only account may not set.
func changesFixedField(was, now clientPayloadWithHwid) bool {
	a, b := reflect.ValueOf(was), reflect.ValueOf(now)
	for _, f := range reflect.VisibleFields(a.Type()) {
		if f.Anonymous || plansOnlyMay[f.Name] {
			continue
		}
		if !reflect.DeepEqual(a.FieldByIndex(f.Index).Interface(), b.FieldByIndex(f.Index).Interface()) {
			return true
		}
	}
	return false
}

// dropFixedFields empties what a plans-only account may not set, so a new user holds its plan's alone.
func dropFixedFields(p *ClientCreatePayload) {
	sent := clientPayloadWithHwid{Client: p.Client, LimitHwid: p.LimitHwid}
	v := reflect.ValueOf(&sent).Elem()
	for _, f := range reflect.VisibleFields(v.Type()) {
		if !f.Anonymous && !plansOnlyMay[f.Name] {
			v.FieldByIndex(f.Index).SetZero()
		}
	}
	p.Client, p.LimitHwid = sent.Client, sent.LimitHwid
}

// settledClient writes a client's defaults out, so an edit that spells one is no change.
func settledClient(c model.Client) model.Client {
	normalizeClientTrafficReset(&c)
	if c.TrafficResetCalendar == "" {
		c.TrafficResetCalendar = "gregorian"
	}
	if c.Reverse != nil && strings.TrimSpace(c.Reverse.Tag) == "" {
		c.Reverse = nil
	}
	return c
}
