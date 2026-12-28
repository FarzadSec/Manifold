// Package model defines the database models and data structures used by the 3x-ui panel.
package model

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"github.com/mhsanaei/3x-ui/v3/internal/util/json_util"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// Protocol represents the protocol type for Xray inbounds.
type Protocol string

// Protocol constants for different Xray inbound protocols.
// Hysteria v2 is not a distinct protocol — it is plain "hysteria"
// with streamSettings.version = 2. The share-link URI scheme
// "hysteria2://" is independent of this and is still emitted by the
// link generator when the stream version is 2.
const (
	VMESS       Protocol = "vmess"
	VLESS       Protocol = "vless"
	Tunnel      Protocol = "tunnel"
	HTTP        Protocol = "http"
	Trojan      Protocol = "trojan"
	Shadowsocks Protocol = "shadowsocks"
	Mixed       Protocol = "mixed"
	WireGuard   Protocol = "wireguard"
	Hysteria    Protocol = "hysteria"
	MTProto     Protocol = "mtproto"
	AmneziaWG   Protocol = "amneziawg"
	TUIC        Protocol = "tuic"
	MASQUE      Protocol = "masque"
	OpenVPN     Protocol = "openvpn"
	L2TP        Protocol = "l2tp"
	// Browser is an HTTPS proxy a web browser dials by itself (internal/browserproxy).
	Browser Protocol = "browser"
)

// HoldsClients reports whether an inbound of this protocol serves panel users, so a plan
// on all inbounds can leave out tunnels and plain HTTP/SOCKS listeners.
func (p Protocol) HoldsClients() bool {
	return p != Tunnel && p != HTTP && p != Mixed
}

// User represents a user account in the 3x-ui panel.
type User struct {
	Id         int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	LoginEpoch int64  `json:"-" gorm:"default:0"`

	// Tier is admin (main admin), operator or reseller; RoleId 0 is the tier's built-in role.
	Tier    string `json:"tier" gorm:"default:admin"`
	RoleId  int    `json:"roleId" gorm:"default:0"`
	IsOwner bool   `json:"isOwner" gorm:"default:false"`
	Remark  string `json:"remark"`
	// Disabled is set by an admin: the account cannot sign in until it is switched back on.
	Disabled bool `json:"disabled" gorm:"default:false"`
	// Changes to what the role gives this one account, inside its tier's ceiling.
	GrantedPermissions []string `json:"grantedPermissions" gorm:"serializer:json;column:granted_permissions" example:"[\"plans:write\"]"`
	DeniedPermissions  []string `json:"deniedPermissions" gorm:"serializer:json;column:denied_permissions" example:"[\"users:write\"]"`

	// LdapLogin lets the directory open the owner's account; the other accounts it opens anyway.
	LdapLogin bool `json:"ldapLogin" gorm:"default:false" example:"false"`

	TwoFactorEnabled bool   `json:"twoFactorEnabled" gorm:"default:false"`
	TwoFactorSecret  string `json:"-" gorm:"column:two_factor_secret"`

	// A reseller's allowance: traffic per cycle, account expiry and the users it may own.
	VolumeBytes       int64  `json:"volumeBytes" gorm:"default:0"`
	ResetCycle        string `json:"resetCycle" gorm:"default:none"`
	ResetDay          int    `json:"resetDay" gorm:"default:0"`
	ResetMonth        int    `json:"resetMonth" gorm:"default:0"`
	ExpiresAt         int64  `json:"expiresAt" gorm:"default:0"`
	MaxUsers          int    `json:"maxUsers" gorm:"default:0"`
	MayEditUsers      bool   `json:"mayEditUsers" gorm:"default:false"`
	PlansOnly         bool   `json:"plansOnly" gorm:"default:false"`
	AllowedPlanIds    []int  `json:"allowedPlanIds" gorm:"serializer:json;column:allowed_plan_ids"`
	InboundsLimited   bool   `json:"inboundsLimited" gorm:"default:false"`
	AllowedInboundIds []int  `json:"allowedInboundIds" gorm:"serializer:json;column:allowed_inbound_ids"`
	SubDomain         string `json:"subDomain"`
	BrandTitle        string `json:"brandTitle"`
	BrandSupportUrl   string `json:"brandSupportUrl"`
	BrandAnnounce     string `json:"brandAnnounce"`

	CycleStart int64  `json:"cycleStart" gorm:"default:0"`
	CycleUsed  int64  `json:"cycleUsed" gorm:"default:0"`
	TotalUsed  int64  `json:"totalUsed" gorm:"default:0"`
	Suspended  string `json:"suspended" gorm:"default:''"`
	// UsersOff records that the panel switched this account's users off and owes them a restore.
	UsersOff    bool   `json:"usersOff" gorm:"default:false"`
	LastLoginAt int64  `json:"lastLoginAt" gorm:"default:0"`
	LastLoginIp string `json:"lastLoginIp"`
	CreatedAt   int64  `json:"createdAt" gorm:"autoCreateTime:milli"`
}

// Role narrows one tier: the permissions it keeps and the caps on what its accounts hand out.
type Role struct {
	Id          int      `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Name        string   `json:"name" gorm:"uniqueIndex;not null" example:"Support"`
	Description string   `json:"description"`
	Tier        string   `json:"tier" gorm:"not null" example:"operator"`
	Permissions []string `json:"permissions" gorm:"serializer:json" example:"[\"users:read\"]"`
	// Which users the role reads and changes: all (empty) or its own; a reseller is always own.
	UsersReadScope     string `json:"usersReadScope" gorm:"column:users_read_scope;default:''" example:"all"`
	UsersWriteScope    string `json:"usersWriteScope" gorm:"column:users_write_scope;default:''" example:"own"`
	MaxUsersPerAccount int    `json:"maxUsersPerAccount" gorm:"default:0"`
	// Bounds on what the role's accounts hand out per user; 0 is no bound on that side.
	MinUserBytes      int64 `json:"minUserBytes" gorm:"default:0" example:"1073741824"`
	MaxUserBytes      int64 `json:"maxUserBytes" gorm:"default:0" example:"107374182400"`
	MinPlanDays       int   `json:"minPlanDays" gorm:"default:0"`
	MaxPlanDays       int   `json:"maxPlanDays" gorm:"default:0"`
	MinDevicesPerUser int   `json:"minDevicesPerUser" gorm:"default:0"`
	MaxDevicesPerUser int   `json:"maxDevicesPerUser" gorm:"default:0"`
	// The plans and inbounds the role's accounts sell from; a reseller's own lists narrow them.
	PlansOnly         bool  `json:"plansOnly" gorm:"default:false"`
	AllowedPlanIds    []int `json:"allowedPlanIds" gorm:"serializer:json;column:allowed_plan_ids" example:"[1,2]"`
	InboundsLimited   bool  `json:"inboundsLimited" gorm:"default:false"`
	AllowedInboundIds []int `json:"allowedInboundIds" gorm:"serializer:json;column:allowed_inbound_ids" example:"[1]"`
	// What an account's switch-off or used-up allowance does to it and to its users.
	UsersOffWhenDisabled bool  `json:"usersOffWhenDisabled" gorm:"default:false"`
	KeepUsersWhenLimited bool  `json:"keepUsersWhenLimited" gorm:"default:false"`
	LockWhenLimited      bool  `json:"lockWhenLimited" gorm:"default:false"`
	CreatedAt            int64 `json:"createdAt" gorm:"autoCreateTime:milli"`
}

// Plan is a preset a new user is created from; nothing links the user to it afterwards.
type Plan struct {
	Id                   int    `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Name                 string `json:"name" gorm:"uniqueIndex;not null" example:"30 days 50 GB"`
	SortOrder            int    `json:"sortOrder" gorm:"default:0"`
	TotalBytes           int64  `json:"totalBytes" gorm:"default:0" example:"53687091200"`
	Days                 int    `json:"days" gorm:"default:0" example:"30"`
	StartOnFirstUse      bool   `json:"startOnFirstUse" gorm:"default:false"`
	LimitIp              int    `json:"limitIp" gorm:"default:0"`
	UserLimit            int    `json:"userLimit" gorm:"default:0"`
	LimitHwid            int    `json:"limitHwid" gorm:"default:0"`
	SpeedLimit           int    `json:"speedLimit" gorm:"default:0" example:"20"`
	Reset                int    `json:"reset" gorm:"default:0"`
	TrafficReset         string `json:"trafficReset" gorm:"default:never"`
	TrafficResetDay      int    `json:"trafficResetDay" gorm:"default:1"`
	TrafficResetMonth    int    `json:"trafficResetMonth" gorm:"default:0"`
	TrafficResetEvery    int    `json:"trafficResetEvery" gorm:"default:0"`
	TrafficResetCalendar string `json:"trafficResetCalendar" gorm:"default:''"`
	AllInbounds          bool   `json:"allInbounds" gorm:"default:false"`
	InboundIds           []int  `json:"inboundIds" gorm:"serializer:json"`
	Group                string `json:"group" gorm:"column:group_name"`
	NamePrefix           string `json:"namePrefix"`
	NameSuffix           string `json:"nameSuffix"`
	Description          string `json:"description"`
	CreatedAt            int64  `json:"createdAt" gorm:"autoCreateTime:milli"`
}

// ClientUsage is the traffic one user moved through one server in one slot: an
// hour (kept a month) or a day in the panel's time zone (kept 400 days).
type ClientUsage struct {
	Id     int    `json:"-" gorm:"primaryKey;autoIncrement"`
	Email  string `json:"email" gorm:"not null;uniqueIndex:idx_client_usage_slot,priority:1"`
	NodeId int    `json:"nodeId" gorm:"not null;default:0;uniqueIndex:idx_client_usage_slot,priority:2"`
	Daily  bool   `json:"daily" gorm:"not null;default:false;uniqueIndex:idx_client_usage_slot,priority:3"`
	Start  int64  `json:"start" gorm:"not null;uniqueIndex:idx_client_usage_slot,priority:4;index"`
	Up     int64  `json:"up" gorm:"not null;default:0"`
	Down   int64  `json:"down" gorm:"not null;default:0"`
}

// AdminSession is one admin's sign-in, kept until it is signed out or runs out; the cookie holds
// the ticket and the table only its hash.
type AdminSession struct {
	Id         int    `json:"id" gorm:"primaryKey;autoIncrement"`
	TicketHash string `json:"-" gorm:"uniqueIndex;not null"`
	UserId     int    `json:"userId" gorm:"index"`
	CreatedAt  int64  `json:"createdAt" gorm:"autoCreateTime:milli"`
	ExpiresAt  int64  `json:"expiresAt" gorm:"index"`
}

// AuditEntry records one admin action; secrets in Detail are redacted before it is stored.
type AuditEntry struct {
	Id       int    `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	At       int64  `json:"at" gorm:"index" example:"1700000000000"`
	UserId   int    `json:"userId" gorm:"index"`
	Username string `json:"username" example:"admin"`
	Entity   string `json:"entity" gorm:"index" example:"users"`
	Action   string `json:"action" gorm:"index" example:"update"`
	Target   string `json:"target" example:"alice"`
	Detail   string `json:"detail" gorm:"type:text"`
	Ip       string `json:"ip" example:"203.0.113.5"`
}

// Inbound represents an Xray inbound configuration with traffic statistics and settings.
type Inbound struct {
	Id                   int                  `json:"id" form:"id" gorm:"primaryKey;autoIncrement" example:"1"`                                                                                                     // Unique identifier
	UserId               int                  `json:"-"`                                                                                                                                                            // Associated user ID
	Up                   int64                `json:"up" form:"up"`                                                                                                                                                 // Upload traffic in bytes
	Down                 int64                `json:"down" form:"down"`                                                                                                                                             // Download traffic in bytes
	Total                int64                `json:"total" form:"total"`                                                                                                                                           // Total traffic limit in bytes
	Remark               string               `json:"remark" form:"remark" example:"VLESS-443"`                                                                                                                     // Human-readable remark
	SubSortIndex         int                  `json:"subSortIndex" form:"subSortIndex" gorm:"default:1" validate:"omitempty" example:"1"`                                                                           // Sort order of this inbound's links in subscription output only (lower first; negatives allowed; 0/omitted → 1; ties by id)
	ExcludeFromSub       bool                 `json:"excludeFromSub" form:"excludeFromSub" gorm:"column:exclude_from_sub;default:false" example:"false"`                                                            // Whether to omit this inbound from subscription output while keeping it operational
	Enable               bool                 `json:"enable" form:"enable" gorm:"index:idx_enable_traffic_reset,priority:1" example:"true"`                                                                         // Whether the inbound is enabled
	ExpiryTime           int64                `json:"expiryTime" form:"expiryTime"`                                                                                                                                 // Expiration timestamp
	TrafficReset         string               `json:"trafficReset" form:"trafficReset" gorm:"default:never;index:idx_enable_traffic_reset,priority:2" validate:"omitempty,oneof=never hourly daily weekly monthly"` // Traffic reset schedule
	TrafficResetDay      int                  `json:"trafficResetDay" form:"trafficResetDay" gorm:"default:1" validate:"omitempty,gte=1,lte=31" example:"1"`                                                        // Day of month for monthly traffic resets
	LastTrafficResetTime int64                `json:"lastTrafficResetTime" form:"lastTrafficResetTime" gorm:"default:0"`                                                                                            // Last traffic reset timestamp
	ClientStats          []xray.ClientTraffic `gorm:"foreignKey:InboundId;references:Id" json:"clientStats" form:"clientStats"`                                                                                     // Client traffic statistics

	// Xray configuration fields
	Listen            string   `json:"listen" form:"listen"`
	Port              int      `json:"port" form:"port" validate:"gte=0,lte=65535" example:"443"`
	Protocol          Protocol `json:"protocol" form:"protocol" validate:"required,oneof=vmess vless trojan shadowsocks wireguard hysteria http mixed tunnel tun mtproto amneziawg tuic masque openvpn l2tp browser" example:"vless"`
	Settings          string   `json:"settings" form:"settings"`
	StreamSettings    string   `json:"streamSettings" form:"streamSettings"`
	Tag               string   `json:"tag" form:"tag" gorm:"unique" example:"in-443-tcp"`
	Sniffing          string   `json:"sniffing" form:"sniffing"`
	NodeID            *int     `json:"nodeId,omitempty" form:"nodeId" gorm:"index"`
	ShareAddrStrategy string   `json:"shareAddrStrategy" form:"shareAddrStrategy" gorm:"column:share_addr_strategy;default:node" validate:"omitempty,oneof=node listen custom"`
	ShareAddr         string   `json:"shareAddr" form:"shareAddr" gorm:"column:share_addr"`

	DisableFlow bool `json:"disableFlow" form:"disableFlow" gorm:"column:disable_flow;default:false" example:"false"`

	// LinkGroup ties copies of one inbound on several hosts: an edit to one reaches all,
	// and a user put on one is put on all. Empty for an inbound on its own.
	LinkGroup string `json:"linkGroup,omitempty" form:"-" gorm:"column:link_group;index"`

	// OriginNodeGuid is the panelGuid of the node that physically hosts this
	// inbound, propagated up across hops (#4983). Empty for an inbound that
	// lives on this panel's own xray; set to the originating node's GUID when
	// the inbound was synced from a node (kept as-is across further hops). Lets
	// the master attribute a deeply nested inbound to the real node instead of
	// the intermediate one it was fetched through.
	OriginNodeGuid string `json:"originNodeGuid,omitempty" form:"originNodeGuid" gorm:"column:origin_node_guid;index"`

	// FallbackParent is populated by the API layer when this inbound is
	// attached as a fallback child of a VLESS/Trojan TCP-TLS master.
	// The frontend uses it to rewrite client-share links so they advertise
	// the master's externally reachable endpoint instead of the child's
	// loopback listen. Not persisted.
	FallbackParent *FallbackParentInfo `json:"fallbackParent,omitempty" gorm:"-"`
}

// FallbackParentInfo carries everything the frontend needs to rewrite a
// child inbound's client link: where to connect (the master's address
// and port) and which path matched on the master's fallbacks array.
// The frontend already has the master inbound in its dbInbounds list,
// so we only ship identifiers + the match path here.
type FallbackParentInfo struct {
	MasterId int    `json:"masterId"`
	Path     string `json:"path,omitempty"`
}

// OutboundTraffics tracks traffic statistics for Xray outbound connections.
type OutboundTraffics struct {
	Id    int    `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Tag   string `json:"tag" form:"tag" gorm:"unique"`
	Up    int64  `json:"up" form:"up" gorm:"default:0"`
	Down  int64  `json:"down" form:"down" gorm:"default:0"`
	Total int64  `json:"total" form:"total" gorm:"default:0"`
}

// InboundClientIps stores IP addresses associated with inbound clients for access control.
type InboundClientIps struct {
	Id          int    `json:"id" gorm:"primaryKey;autoIncrement"`
	ClientEmail string `json:"clientEmail" form:"clientEmail" gorm:"unique"`
	Ips         string `json:"ips" form:"ips"`
}

// MarshalJSON emits the Ips column as a real JSON array instead of an escaped
// JSON-text string. Empty or unparseable storage renders as null so API
// consumers don't have to special-case the legacy double-encoded shape.
func (ic InboundClientIps) MarshalJSON() ([]byte, error) {
	type alias InboundClientIps
	return json.Marshal(struct {
		alias
		Ips json.RawMessage `json:"ips"`
	}{
		alias: alias(ic),
		Ips:   jsonStringFieldToRaw(ic.Ips),
	})
}

// UnmarshalJSON accepts ips as either a JSON array (modern shape) or a
// JSON-encoded string (legacy shape), normalising back to the JSON-text the
// column stores.
func (ic *InboundClientIps) UnmarshalJSON(data []byte) error {
	type alias InboundClientIps
	aux := struct {
		*alias
		Ips json.RawMessage `json:"ips"`
	}{
		alias: (*alias)(ic),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	ic.Ips = jsonStringFieldFromRaw(aux.Ips)
	return nil
}

// HistoryOfSeeders tracks which database seeders have been executed to prevent re-running.
type HistoryOfSeeders struct {
	Id         int    `json:"id" gorm:"primaryKey;autoIncrement"`
	SeederName string `json:"seederName"`
}

// ApiTokenUnixMillisecondsThreshold separates legacy millisecond timestamps
// from the seconds-based API token timestamp contract.
const ApiTokenUnixMillisecondsThreshold int64 = 100_000_000_000

const (
	ApiScopeAdmin     = "admin"
	ApiScopeMonitor   = "monitor"
	ApiScopeNodeSync  = "node-sync"
	ApiScopeNodeAdmin = "node-admin"
	// ApiScopeTunnel lets the panel that owns a tunnel set up and read its relay end.
	ApiScopeTunnel = "tunnel"
	// ApiScopeTunnelBench is a tunnel test link's credential: held in memory, never a token row.
	ApiScopeTunnelBench = "tunnel-bench"
)

func IsKnownApiScope(s string) bool {
	return s == ApiScopeAdmin || s == ApiScopeMonitor || s == ApiScopeNodeSync || s == ApiScopeNodeAdmin || s == ApiScopeTunnel
}

func IsNodeSyncApiScope(s string) bool {
	return s == ApiScopeNodeSync || s == ApiScopeNodeAdmin
}

type ApiToken struct {
	Id        int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Name      string `json:"name" gorm:"uniqueIndex;not null"`
	Token     string `json:"token" gorm:"not null;index:idx_api_tokens_token"` // SHA-256 hash; the plaintext is shown only once at creation
	Enabled   bool   `json:"enabled" gorm:"default:true"`
	CreatedAt int64  `json:"createdAt" gorm:"autoCreateTime"`
	Scope     string `json:"scope" gorm:"not null;default:admin"`
	ExpiresAt int64  `json:"expiresAt" gorm:"not null;default:0"`
	// UserId is the account the token acts as (0 is the owner); Tier and Permissions narrow it further.
	UserId      int      `json:"userId" gorm:"default:0;index"`
	Tier        string   `json:"tier" gorm:"default:''"`
	Permissions []string `json:"permissions" gorm:"serializer:json"`
	RateLimit   int      `json:"rateLimit" gorm:"default:0"`
	// A cap on the requests a token makes in its life, 0 for none; only a capped token is counted.
	MaxRequests   int64 `json:"maxRequests" gorm:"default:0"`
	RequestCount  int64 `json:"requestCount" gorm:"default:0"`
	DeleteOnLimit bool  `json:"deleteOnLimit" gorm:"default:false"`
	LastUsedAt    int64 `json:"lastUsedAt" gorm:"default:0"`
}

// MarshalJSON emits settings, streamSettings, and sniffing as nested JSON
// objects rather than escaped strings, so API consumers don't need to JSON.parse
// a string inside a string. Empty fields render as null; fields whose stored
// text isn't valid JSON fall back to a JSON-encoded string so no data is lost.
func (i Inbound) MarshalJSON() ([]byte, error) {
	type alias Inbound
	return json.Marshal(struct {
		alias
		Settings       json.RawMessage `json:"settings"`
		StreamSettings json.RawMessage `json:"streamSettings"`
		Sniffing       json.RawMessage `json:"sniffing"`
	}{
		alias:          alias(i),
		Settings:       jsonStringFieldToRaw(i.Settings),
		StreamSettings: jsonStringFieldToRaw(i.StreamSettings),
		Sniffing:       jsonStringFieldToRaw(i.Sniffing),
	})
}

// UnmarshalJSON accepts settings, streamSettings, and sniffing as either a raw
// JSON object/array (the modern shape MarshalJSON emits) or a JSON-encoded
// string (the legacy shape). Either form is normalised back to the JSON-text
// string the DB column stores.
func (i *Inbound) UnmarshalJSON(data []byte) error {
	type alias Inbound
	aux := struct {
		*alias
		Settings       json.RawMessage `json:"settings"`
		StreamSettings json.RawMessage `json:"streamSettings"`
		Sniffing       json.RawMessage `json:"sniffing"`
	}{
		alias: (*alias)(i),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	i.Settings = jsonStringFieldFromRaw(aux.Settings)
	i.StreamSettings = jsonStringFieldFromRaw(aux.StreamSettings)
	i.Sniffing = jsonStringFieldFromRaw(aux.Sniffing)
	return nil
}

func jsonStringFieldToRaw(s string) json.RawMessage {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return json.RawMessage("null")
	}
	if json.Valid([]byte(trimmed)) {
		return json.RawMessage(trimmed)
	}
	b, _ := json.Marshal(s)
	return b
}

func jsonStringFieldFromRaw(r json.RawMessage) string {
	trimmed := bytes.TrimSpace(r)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return s
		}
	}
	return string(trimmed)
}

// hysteriaConfigVersion is the only hysteria version xray-core builds. Both
// the protocol settings and the transport settings answer anything else with
// "version != 2", and that error rejects the whole config — every other
// inbound on the server goes down with it, not just the hysteria one.
const hysteriaConfigVersion = 2

// HealHysteriaVersion pins a hysteria inbound's settings.version to the
// version xray-core accepts. Rows written before the panel settled on v2, or
// through the API and the raw JSON editor, can still carry the legacy 1 or no
// version at all, either of which stops the core from starting.
func HealHysteriaVersion(settings string) (string, bool) {
	return healVersionField(settings, nil)
}

// HealHysteriaStreamVersion does the same for the transport half,
// streamSettings.hysteriaSettings.version, which xray-core validates
// separately. An absent hysteriaSettings object is left alone.
func HealHysteriaStreamVersion(streamSettings string) (string, bool) {
	return healVersionField(streamSettings, []string{"hysteriaSettings"})
}

// healVersionField rewrites the "version" key of the object reached by path to
// hysteriaConfigVersion, reporting whether anything changed. A path that does
// not resolve to an object leaves the input untouched.
func healVersionField(raw string, path []string) (string, bool) {
	if raw == "" {
		return raw, false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return raw, false
	}
	target := parsed
	for _, key := range path {
		next, ok := target[key].(map[string]any)
		if !ok {
			return raw, false
		}
		target = next
	}
	if version, ok := target["version"].(float64); ok && version == hysteriaConfigVersion {
		return raw, false
	}
	target["version"] = hysteriaConfigVersion
	out, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return raw, false
	}
	return string(out), true
}

// StripInboundXhttpClientFields removes xHTTP knobs that belong on the
// client dialer and subscription share-link extras only. xray-core's XHTTP
// inbound listener does not consume them; the panel still stores them on
// the inbound row so buildXhttpExtra can push defaults to clients.
func StripInboundXhttpClientFields(streamSettings string) (string, bool) {
	if streamSettings == "" {
		return streamSettings, false
	}
	var stream map[string]any
	if err := json.Unmarshal([]byte(streamSettings), &stream); err != nil {
		return streamSettings, false
	}
	if stream["network"] != "xhttp" {
		return streamSettings, false
	}
	xhttp, ok := stream["xhttpSettings"].(map[string]any)
	if !ok || len(xhttp) == 0 {
		return streamSettings, false
	}
	clientOnly := []string{
		"xmux",
		"downloadSettings",
		"scMinPostsIntervalMs",
		"uplinkChunkSize",
		"noGRPCHeader",
	}
	changed := false
	for _, key := range clientOnly {
		if _, has := xhttp[key]; has {
			delete(xhttp, key)
			changed = true
		}
	}
	if !changed {
		return streamSettings, false
	}
	out, err := json.MarshalIndent(stream, "", "  ")
	if err != nil {
		return streamSettings, false
	}
	return string(out), true
}

// GenXrayInboundConfig generates an Xray inbound configuration from the Inbound model.
func (i *Inbound) GenXrayInboundConfig() *xray.InboundConfig {
	listen := i.Listen
	if listen == "" {
		listen = "0.0.0.0"
	}
	// Encoded, not quoted by hand: an escaped "env:" prefix must stay literal text.
	encodedListen, _ := json.Marshal(listen)
	listen = string(encodedListen)
	protocol := string(i.Protocol)
	settings := i.Settings
	switch i.Protocol {
	case Shadowsocks:
		if healed, ok := HealShadowsocksClientMethods(settings); ok {
			settings = healed
		}
	case VMESS:
		if stripped, ok := StripVmessClientSecurity(settings); ok {
			settings = stripped
		}
	case VLESS:
		if stripped, ok := StripVlessInboundEncryption(settings); ok {
			settings = stripped
		}
	case WireGuard:
		if converted, ok := WireguardClientsToPeers(settings); ok {
			settings = converted
		}
	case Hysteria:
		if healed, ok := HealHysteriaVersion(settings); ok {
			settings = healed
		}
	case MASQUE:
		if converted, ok := MasqueClientsToCore(settings); ok {
			settings = converted
		}
	}
	streamSettings := i.StreamSettings
	if stripped, ok := StripInboundXhttpClientFields(streamSettings); ok {
		streamSettings = stripped
	}
	if i.Protocol == Hysteria {
		if healed, ok := HealHysteriaStreamVersion(streamSettings); ok {
			streamSettings = healed
		}
	}
	return &xray.InboundConfig{
		Listen:         json_util.RawMessage(listen),
		Port:           i.Port,
		Protocol:       protocol,
		Settings:       json_util.RawMessage(settings),
		StreamSettings: json_util.RawMessage(streamSettings),
		Tag:            i.Tag,
		Sniffing:       json_util.RawMessage(i.Sniffing),
	}
}

func StripVmessClientSecurity(settings string) (string, bool) {
	if settings == "" {
		return settings, false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(settings), &parsed); err != nil {
		return settings, false
	}
	clients, ok := parsed["clients"].([]any)
	if !ok {
		return settings, false
	}
	changed := false
	for i := range clients {
		cm, ok := clients[i].(map[string]any)
		if !ok {
			continue
		}
		if _, has := cm["security"]; has {
			delete(cm, "security")
			clients[i] = cm
			changed = true
		}
	}
	if !changed {
		return settings, false
	}
	out, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return settings, false
	}
	return string(out), true
}

// MasqueClientsToCore renames each client's panel "password" to the "pass" key the
// MASQUE server reads; xray-core refuses the whole inbound when one user's pass is empty.
func MasqueClientsToCore(settings string) (string, bool) {
	if settings == "" {
		return settings, false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(settings), &parsed); err != nil {
		return settings, false
	}
	clients, ok := parsed["clients"].([]any)
	if !ok {
		return settings, false
	}
	changed := false
	for i := range clients {
		cm, ok := clients[i].(map[string]any)
		if !ok {
			continue
		}
		password, has := cm["password"]
		if !has {
			continue
		}
		if _, set := cm["pass"]; !set {
			cm["pass"] = password
		}
		delete(cm, "password")
		changed = true
	}
	if !changed {
		return settings, false
	}
	out, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return settings, false
	}
	return string(out), true
}

// WireguardPeerFromClient builds the xray wireguard inbound peer object for one
// WireGuard client. It is the single definition of the peer shape, shared by the
// full-config path (XrayService.GetXrayConfig) and the live AddInbound path
// (WireguardClientsToPeers), so both emit identical peers. The client's
// privateKey is intentionally omitted — it is the client's secret, not part of
// the server-side peer.
func WireguardPeerFromClient(c Client) map[string]any {
	peer := map[string]any{"email": c.Email, "level": 0}
	if c.PublicKey != "" {
		peer["publicKey"] = c.PublicKey
	}
	if len(c.AllowedIPs) > 0 {
		peer["allowedIPs"] = c.AllowedIPs
	}
	if c.PreSharedKey != "" {
		peer["preSharedKey"] = c.PreSharedKey
	}
	if ka := c.KeepAliveSeconds(); ka > 0 {
		peer["keepAlive"] = ka
	}
	return peer
}

// WireguardClientsToPeers rewrites a WireGuard inbound's settings JSON from the
// panel's client representation into the peers array xray-core's wireguard
// inbound expects. The panel stores WireGuard clients under "clients" (the shape
// every other protocol uses); xray is configured with "peers". GetXrayConfig
// already does this conversion when it builds the full config, but the live
// gRPC AddInbound paths (inbound create/edit and node reconcile) go through
// GenXrayInboundConfig directly — without the conversion they re-add the
// wireguard inbound with no peers, dropping every connected client until the
// next full restart. Clients are the source of truth and are always rebuilt
// into peers (matching GetXrayConfig), so the panel's empty "peers" placeholder
// never blocks the conversion. Idempotent: converting removes "clients", so a
// second call is a no-op, as is any inbound that carries no "clients".
func WireguardClientsToPeers(settings string) (string, bool) {
	if settings == "" {
		return settings, false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(settings), &parsed); err != nil {
		return settings, false
	}
	clients, ok := parsed["clients"].([]any)
	if !ok {
		return settings, false
	}
	peers := make([]any, 0, len(clients))
	for _, raw := range clients {
		cm, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if enable, ok := cm["enable"].(bool); ok && !enable {
			continue
		}
		encoded, err := json.Marshal(cm)
		if err != nil {
			continue
		}
		var c Client
		if err := json.Unmarshal(encoded, &c); err != nil {
			continue
		}
		peers = append(peers, WireguardPeerFromClient(c))
	}
	delete(parsed, "clients")
	parsed["peers"] = peers
	out, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return settings, false
	}
	return string(out), true
}

func StripVlessInboundEncryption(settings string) (string, bool) {
	if settings == "" {
		return settings, false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(settings), &parsed); err != nil {
		return settings, false
	}
	if _, has := parsed["encryption"]; !has {
		return settings, false
	}
	delete(parsed, "encryption")
	out, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return settings, false
	}
	return string(out), true
}

// ReplaceRemovedShadowsocksCipher maps ciphers that xray-core v26.7.11
// deleted ("none"/"plain" make the whole config fail with "unknown cipher
// method") to a still-supported replacement. Returns the replacement and
// true when the given method is one of the removed ciphers.
func ReplaceRemovedShadowsocksCipher(method string) (string, bool) {
	switch method {
	case "none", "plain":
		return "chacha20-ietf-poly1305", true
	}
	return method, false
}

// HealShadowsocksClientMethods normalises the `method` fields on a
// shadowsocks inbound's settings JSON before it leaves for xray-core:
//   - Ciphers removed upstream (none/plain): rewritten via
//     ReplaceRemovedShadowsocksCipher so one legacy row cannot prevent
//     xray from starting.
//   - Legacy ciphers (aes-*, chacha20-*): every client must carry a
//     per-user `method` matching the inbound's top-level method, otherwise
//     xray fails with "unsupported cipher method:".
//   - Shadowsocks 2022 (2022-blake3-*): xray's multi-user code rejects the
//     inbound with "users must have empty method" when a client carries
//     one — strip stale entries left over from a switch off a legacy
//     cipher.
//
// Returns the rewritten settings string and true when anything changed.
func HealShadowsocksClientMethods(settings string) (string, bool) {
	if settings == "" {
		return settings, false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(settings), &parsed); err != nil {
		return settings, false
	}
	method, _ := parsed["method"].(string)
	changed := false
	if replacement, removed := ReplaceRemovedShadowsocksCipher(method); removed {
		method = replacement
		parsed["method"] = method
		changed = true
	}
	clients, ok := parsed["clients"].([]any)
	if !ok {
		if !changed {
			return settings, false
		}
		out, err := json.MarshalIndent(parsed, "", "  ")
		if err != nil {
			return settings, false
		}
		return string(out), true
	}
	is2022 := strings.HasPrefix(method, "2022-blake3-")
	for i := range clients {
		cm, ok := clients[i].(map[string]any)
		if !ok {
			continue
		}
		if is2022 {
			if _, hasKey := cm["method"]; hasKey {
				delete(cm, "method")
				clients[i] = cm
				changed = true
			}
			continue
		}
		if method == "" {
			continue
		}
		existing, _ := cm["method"].(string)
		if existing == method {
			continue
		}
		cm["method"] = method
		clients[i] = cm
		changed = true
	}
	if !changed {
		return settings, false
	}
	out, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return settings, false
	}
	return string(out), true
}

// GenerateFakeTLSSecret builds an MTProto FakeTLS secret for the given domain:
// the "ee" FakeTLS marker, 16 random bytes, then the domain encoded as hex.
// MTProto is multi-client, so this value belongs to one client: mtg's [secrets]
// config and that client's tg:// link both read it per client.
func GenerateFakeTLSSecret(domain string) string {
	return "ee" + mtprotoRandomMiddle() + hex.EncodeToString([]byte(domain))
}

func mtprotoRandomMiddle() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Errorf("mtproto: crypto/rand read failed: %w", err))
	}
	return hex.EncodeToString(buf)
}

// mtprotoSecretMiddle returns the 16-byte random middle of an existing secret
// when it is well-formed, otherwise a freshly generated one. Reusing the middle
// keeps the secret stable when only the FakeTLS domain changes.
func mtprotoSecretMiddle(secret string) string {
	s := secret
	if strings.HasPrefix(s, "ee") || strings.HasPrefix(s, "dd") {
		s = s[2:]
	}
	if len(s) >= 32 {
		mid := s[:32]
		if _, err := hex.DecodeString(mid); err == nil {
			return mid
		}
	}
	return mtprotoRandomMiddle()
}

// ValidMtprotoAdTag reports whether a Telegram advertising tag from
// @MTProxybot is well-formed: exactly 16 bytes as 32 hex characters. mtg
// refuses to start (or rejects a live update) on a malformed tag, so every
// write path validates before the tag can reach a generated config.
func ValidMtprotoAdTag(tag string) bool {
	if len(tag) != 32 {
		return false
	}
	_, err := hex.DecodeString(tag)
	return err == nil
}

// ValidMtprotoSecret mirrors mtg's secret parser: hex, else unpadded URL-safe
// base64, of the 0xee FakeTLS marker, a 16-byte key and a non-empty host name.
func ValidMtprotoSecret(secret string) bool {
	decoded, err := hex.DecodeString(secret)
	if err != nil {
		decoded, err = base64.RawURLEncoding.DecodeString(secret)
	}
	return err == nil && len(decoded) > 17 && decoded[0] == 0xee
}

// StripMtprotoInboundSecret removes the vestigial inbound-level `secret` from an
// mtproto inbound's settings JSON. MTProto is multi-client: every secret lives on
// a client, and mtg's [secrets] config plus every share link read only the
// per-client secrets. A lingering inbound-level secret is dead data — it once
// leaked into stale links that mtg rejected as "incorrect client random". Returns
// the rewritten settings and true when a `secret` key was removed.
func StripMtprotoInboundSecret(settings string) (string, bool) {
	if settings == "" {
		return settings, false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(settings), &parsed); err != nil {
		return settings, false
	}
	if _, ok := parsed["secret"]; !ok {
		return settings, false
	}
	delete(parsed, "secret")
	out, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return settings, false
	}
	return string(out), true
}

// StripMtprotoInboundAdTag drops the dead inbound-level `adTag` — tags live on clients.
func StripMtprotoInboundAdTag(settings string) (string, bool) {
	if settings == "" {
		return settings, false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(settings), &parsed); err != nil {
		return settings, false
	}
	if _, ok := parsed["adTag"]; !ok {
		return settings, false
	}
	delete(parsed, "adTag")
	out, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return settings, false
	}
	return string(out), true
}

// mtprotoSecretDomain extracts the FakeTLS domain embedded in the tail of a
// secret, returning an empty string when the secret is malformed. Each mtproto
// client carries its own domain inside its secret, so healing preserves it
// instead of forcing every client onto the inbound-level default.
func mtprotoSecretDomain(secret string) string {
	s := secret
	if strings.HasPrefix(s, "ee") || strings.HasPrefix(s, "dd") {
		s = s[2:]
	}
	if len(s) <= 32 {
		return ""
	}
	decoded, err := hex.DecodeString(s[32:])
	if err != nil || len(decoded) == 0 {
		return ""
	}
	return string(decoded)
}

// HealMtprotoClientSecrets normalises every client's FakeTLS secret in an
// mtproto inbound's settings JSON: each secret is rebuilt so it stays a valid
// FakeTLS value, keeping the client's own embedded domain when present and
// falling back to the inbound-level fakeTlsDomain otherwise. Returns the
// rewritten settings and true when anything changed.
func HealMtprotoClientSecrets(settings string) (string, bool) {
	if settings == "" {
		return settings, false
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(settings), &parsed); err != nil {
		return settings, false
	}
	clients, ok := parsed["clients"].([]any)
	if !ok || len(clients) == 0 {
		return settings, false
	}
	defaultDomain, _ := parsed["fakeTlsDomain"].(string)
	defaultDomain = strings.TrimSpace(defaultDomain)
	changed := false
	for _, raw := range clients {
		client, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		secret, _ := client["secret"].(string)
		domain := mtprotoSecretDomain(secret)
		if domain == "" {
			domain = defaultDomain
		}
		if domain == "" {
			continue
		}
		expected := "ee" + mtprotoSecretMiddle(secret) + hex.EncodeToString([]byte(domain))
		if secret != expected {
			client["secret"] = expected
			changed = true
		}
	}
	if !changed {
		return settings, false
	}
	out, err := json.MarshalIndent(parsed, "", "  ")
	if err != nil {
		return settings, false
	}
	return string(out), true
}

// Setting stores key-value configuration settings for the 3x-ui panel.
type Setting struct {
	Id    int    `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Key   string `json:"key" form:"key" gorm:"index:idx_settings_key"`
	Value string `json:"value" form:"value"`
}

// Node represents a remote 3x-ui panel registered with the central panel.
// The central panel polls each node's existing /panel/api/server/status
// endpoint over HTTP using the per-node ApiToken to populate the runtime
// status fields below.
type Node struct {
	Id                  int      `json:"id" form:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Name                string   `json:"name" form:"name" gorm:"uniqueIndex" validate:"required" example:"de-fra-1"`
	Remark              string   `json:"remark" form:"remark"`
	Scheme              string   `json:"scheme" form:"scheme" validate:"omitempty,oneof=http https" example:"https"`
	Address             string   `json:"address" form:"address" validate:"required" example:"node1.example.com"`
	Port                int      `json:"port" form:"port" validate:"gte=1,lte=65535" example:"2053"`
	BasePath            string   `json:"basePath" form:"basePath" example:"/"`
	ApiToken            string   `json:"-" form:"-" gorm:"column:api_token" validate:"required_unless=TlsVerifyMode mtls" example:"abcdef0123456789"`
	Enable              bool     `json:"enable" form:"enable" gorm:"default:true" example:"true"`
	AllowPrivateAddress bool     `json:"allowPrivateAddress" form:"allowPrivateAddress" gorm:"default:false"`
	TlsVerifyMode       string   `json:"tlsVerifyMode" form:"tlsVerifyMode" gorm:"column:tls_verify_mode;default:verify" validate:"omitempty,oneof=verify skip pin mtls"`
	PinnedCertSha256    string   `json:"pinnedCertSha256" form:"pinnedCertSha256" gorm:"column:pinned_cert_sha256"`
	InboundSyncMode     string   `json:"inboundSyncMode" form:"inboundSyncMode" gorm:"column:inbound_sync_mode;default:all" validate:"omitempty,oneof=all selected"`
	InboundTags         []string `json:"inboundTags" form:"inboundTags" gorm:"serializer:json;column:inbound_tags"`
	OutboundTag         string   `json:"outboundTag" form:"outboundTag" gorm:"column:outbound_tag"`
	// ProxyURL reaches the node through an http, https or socks5 proxy instead of directly.
	ProxyURL string `json:"proxyUrl" form:"proxyUrl" gorm:"column:proxy_url" example:"socks5://127.0.0.1:1080"`
	// TrafficMultiplier scales what this node's traffic costs users' quotas; 0 is read as 1.
	TrafficMultiplier float64 `json:"trafficMultiplier" form:"trafficMultiplier" gorm:"column:traffic_multiplier;default:1" example:"1"`
	// A cap on the node's raw traffic per period (bytes; 0 none): reaching it stops the
	// node's inbounds until the period turns.
	UsageLimit         int64  `json:"usageLimit" form:"usageLimit" gorm:"column:usage_limit;default:0" example:"1099511627776"`
	UsagePeriod        string `json:"usagePeriod" form:"usagePeriod" gorm:"column:usage_period" example:"monthly"`
	UsageResetDay      int    `json:"usageResetDay" form:"usageResetDay" gorm:"column:usage_reset_day" example:"1"`
	UsageResetMonth    int    `json:"usageResetMonth" form:"usageResetMonth" gorm:"column:usage_reset_month" example:"0"`
	UsageResetCalendar string `json:"usageResetCalendar" form:"usageResetCalendar" gorm:"column:usage_reset_calendar" example:"gregorian"`
	UsageDisabled      bool   `json:"usageDisabled" form:"-" gorm:"column:usage_disabled;default:false"`
	// The inbounds the limit switched off, the only ones the next period switches back on.
	UsageStoppedInbounds []int `json:"-" form:"-" gorm:"serializer:json;column:usage_stopped_inbounds"`

	// Guid is the remote panel's stable self-identifier (its panelGuid),
	// learned from each heartbeat. It is the globally stable node identity used
	// to attribute online clients/inbounds to the physical node across a chain
	// of nodes (#4983); panel-local autoincrement ids don't survive a hop.
	// Observed-state only — never user-edited.
	Guid string `json:"guid" gorm:"column:guid;index"`

	// Heartbeat-updated fields. UpdatedAt advances on every probe even when
	// the row is otherwise unchanged so the UI's "last seen" tooltip is
	// truthful without us having to read LastHeartbeat separately.
	Status        string  `json:"status" gorm:"default:unknown" example:"online"` // online|offline|unknown
	LastHeartbeat int64   `json:"lastHeartbeat" example:"1700000000"`             // unix seconds, 0 = never
	LatencyMs     int     `json:"latencyMs" example:"42"`
	XrayVersion   string  `json:"xrayVersion" example:"25.10.31"`
	PanelVersion  string  `json:"panelVersion" gorm:"column:panel_version" example:"v3.x.x"`
	CpuPct        float64 `json:"cpuPct" example:"23.5"`
	MemPct        float64 `json:"memPct" example:"45.1"`
	UptimeSecs    uint64  `json:"uptimeSecs" example:"86400"`
	// Nil on legacy rows and responses: zero remains a valid measured value.
	UnavailableMetrics []string `json:"unavailableMetrics,omitempty" gorm:"serializer:json;column:unavailable_metrics"`
	NetUp              uint64   `json:"netUp" gorm:"column:net_up" example:"1048576"`
	NetDown            uint64   `json:"netDown" gorm:"column:net_down" example:"2097152"`
	LastError          string   `json:"lastError"`

	// XrayState and XrayError are captured from the remote node's /panel/api/server/status
	// during heartbeats. They let the central panel distinguish "panel API reachable"
	// (status=online) from "Xray core itself has failed on the node" for monitoring.
	XrayState string `json:"xrayState" gorm:"column:xray_state"`
	XrayError string `json:"xrayError" gorm:"column:xray_error"`

	ConfigDirty   bool  `json:"configDirty" gorm:"default:false"`
	ConfigDirtyAt int64 `json:"configDirtyAt"`

	// InboundsAdoptedAt is the clean sync that imported the node's inbounds; a
	// save that grows the selection zeroes it so reconcile waits before sweeping.
	InboundsAdoptedAt int64 `json:"-" gorm:"column:inbounds_adopted_at;default:0"`

	DownNotified bool `json:"-" gorm:"column:down_notified;default:false"`

	UsageUsed     int64 `json:"usageUsed" gorm:"-" example:"0"`
	InboundCount  int   `json:"inboundCount" gorm:"-" example:"5"`
	ClientCount   int   `json:"clientCount" gorm:"-" example:"27"`
	OnlineCount   int   `json:"onlineCount" gorm:"-" example:"3"`
	ActiveCount   int   `json:"activeCount" gorm:"-" example:"23"`
	DisabledCount int   `json:"disabledCount" gorm:"-" example:"3"`
	DepletedCount int   `json:"depletedCount" gorm:"-" example:"1"`

	// ParentGuid + Transitive are set only when a node is surfaced as part of a
	// node tree (#4983): direct nodes carry the master panel's own GUID, a
	// transitive sub-node carries its parent node's GUID. Transitive nodes are
	// read-only projections (Id == 0, not persisted) — never edited or deployed.
	ParentGuid string `json:"parentGuid,omitempty" gorm:"-"`
	Transitive bool   `json:"transitive,omitempty" gorm:"-"`

	CreatedAt int64 `json:"createdAt" gorm:"autoCreateTime:milli" example:"1700000000"`
	UpdatedAt int64 `json:"updatedAt" gorm:"autoUpdateTime:milli" example:"1700000000"`
}

// NodeSummary is the read-only identity of a node as published one hop up: the
// view a panel exposes about the nodes it directly manages, so a master can
// surface transitive sub-nodes in a chained topology (#4983). Counts are
// computed by the consuming master from its own per-GUID data, never trusted
// from the child, so this carries identity/health only.
type NodeSummary struct {
	Guid          string `json:"guid"`
	ParentGuid    string `json:"parentGuid"`
	Name          string `json:"name"`
	Address       string `json:"address"`
	Scheme        string `json:"scheme"`
	Port          int    `json:"port"`
	Status        string `json:"status"`
	LastHeartbeat int64  `json:"lastHeartbeat"`
	LatencyMs     int    `json:"latencyMs"`
	PanelVersion  string `json:"panelVersion"`
	XrayVersion   string `json:"xrayVersion"`
	// XrayState/XrayError forwarded so masters can surface xray failure on transitive sub-nodes too.
	XrayState string `json:"xrayState"`
	XrayError string `json:"xrayError,omitempty"`
}

type ClientReverse struct {
	Tag string `json:"tag"`
}

// Client represents a client configuration for Xray inbounds with traffic limits and settings.
type Client struct {
	ID         string         `json:"id,omitempty"`       // Unique client identifier
	Security   string         `json:"security"`           // Security method (e.g., "auto", "aes-128-gcm")
	Password   string         `json:"password,omitempty"` // Client password
	Flow       string         `json:"flow,omitempty"`     // Flow control (XTLS)
	Reverse    *ClientReverse `json:"reverse,omitempty"`  // VLESS simple reverse proxy settings
	Auth       string         `json:"auth,omitempty"`     // Auth password (Hysteria)
	PrivateKey string         `json:"privateKey,omitempty"`
	PublicKey  string         `json:"publicKey,omitempty"`
	AllowedIPs []string       `json:"allowedIPs,omitempty"`
	// ClientHostRuleIds binds the client to these host rules, one link each; nil preserves, empty
	// clears, and bindings with no usable host leave that inbound out of the subscription.
	ClientHostRuleIds []int `json:"clientHostRuleIds,omitempty" example:"[1,2]"`
	// AllowedIPsByInbound optionally overrides AllowedIPs on a per-inbound
	// basis, keyed by inbound id. Lets one identity attached to both
	// WireGuard and AmneziaWG carry two genuinely different addresses in a
	// single Create/Update call instead of the shared AllowedIPs field
	// being broadcast to every attached tunnel inbound. Absent/unset for a
	// given inbound id falls back to the shared AllowedIPs exactly as
	// before -- fully backward compatible for callers that never set this.
	AllowedIPsByInbound map[int][]string `json:"allowedIPsByInbound,omitempty"`
	PreSharedKey        string           `json:"preSharedKey,omitempty"`
	KeepAlive           *KeepAliveValue  `json:"keepAlive,omitempty"`      // Numeric values or AmneziaWG ranges; 0 disables, omission preserves.
	ForwardedPorts      *string          `json:"forwardedPorts,omitempty"` // AmneziaWG port-forwarding spec, e.g. "80,443,8000-8100"; "" withdraws the forwards, omit to keep them
	Secret              string           `json:"secret,omitempty" example:"ee1234567890abcdef1234567890abcd7777772e636c6f7564666c6172652e636f6d"`
	AdTag               string           `json:"adTag,omitempty" example:"0123456789abcdef0123456789abcdef"`
	Email               string           `json:"email"`                             // Client email identifier
	LimitIP             int              `json:"limitIp"`                           // Simultaneous IPs on Xray inbounds
	UserLimit           int              `json:"userLimit,omitempty"`               // Simultaneous OpenVPN and L2TP connections
	SpeedLimit          int              `json:"speedLimit,omitempty" example:"20"` // Mbps in each direction on each host; 0 is unlimited
	TotalGB             int64            `json:"totalGB" form:"totalGB"`            // Total traffic limit in GB
	ExpiryTime          int64            `json:"expiryTime" form:"expiryTime"`      // Expiration timestamp
	Enable              bool             `json:"enable" form:"enable"`              // Whether the client is enabled
	TgID                int64            `json:"tgId" form:"tgId"`                  // Telegram user ID for notifications
	SubID               string           `json:"subId" form:"subId"`                // Subscription identifier
	Group               string           `json:"group,omitempty" form:"group"`      // Logical grouping label
	Comment             string           `json:"comment" form:"comment"`            // Client comment
	// Contacts is what the panel knows about the customer, by field: telegram, email, phone,
	// bale, soroush and rubika are searched and exported; any other field is only kept.
	Contacts     map[string]string `json:"contacts,omitempty"`
	Reset        int               `json:"reset" form:"reset"`               // Reset period in days
	ResetDay     int               `json:"resetDay" form:"resetDay"`         // Calendar renewal day 1-31, 0 disables monthly renewal
	ResetWeekday int               `json:"resetWeekday" form:"resetWeekday"` // Calendar weekday 1-7 (Mon-Sun), 0 disables weekly renewal
	ResetMax     int               `json:"resetMax" form:"resetMax"`         // Max auto-renew count, 0 = unlimited
	// Per-client traffic reset cycle, independent of the inbound's own (#5497).
	TrafficReset    string `json:"trafficReset,omitempty" form:"trafficReset" validate:"omitempty,oneof=never hourly daily weekly monthly yearly days"`
	TrafficResetDay int    `json:"trafficResetDay,omitempty" form:"trafficResetDay" validate:"omitempty,gte=1,lte=31"`
	// The month of a yearly cycle, the length of an every-N-days one, and the
	// calendar (gregorian or persian) monthly and yearly cycles follow.
	TrafficResetMonth    int    `json:"trafficResetMonth,omitempty" form:"trafficResetMonth"`
	TrafficResetEvery    int    `json:"trafficResetEvery,omitempty" form:"trafficResetEvery"`
	TrafficResetCalendar string `json:"trafficResetCalendar,omitempty" form:"trafficResetCalendar"`
	CreatedAt            int64  `json:"created_at,omitempty"` // Creation timestamp
	UpdatedAt            int64  `json:"updated_at,omitempty"` // Last update timestamp
}

type ClientRecord struct {
	Id                int               `json:"id" gorm:"primaryKey;autoIncrement"`
	Email             string            `json:"email" gorm:"uniqueIndex;not null"`
	SubID             string            `json:"subId" gorm:"index;column:sub_id"`
	UUID              string            `json:"uuid" gorm:"column:uuid"`
	Password          string            `json:"password"`
	Auth              string            `json:"auth"`
	Flow              string            `json:"flow"`
	Security          string            `json:"security"`
	Reverse           string            `json:"reverse" gorm:"column:reverse"`
	ClientHostRuleIds []int             `json:"clientHostRuleIds,omitempty" gorm:"serializer:json;column:client_host_rule_ids" example:"[1,2]"`
	PrivateKey        string            `json:"privateKey" gorm:"column:wg_private_key"`
	PublicKey         string            `json:"publicKey" gorm:"column:wg_public_key"`
	AllowedIPs        string            `json:"allowedIPs" gorm:"column:wg_allowed_ips"`
	PreSharedKey      string            `json:"preSharedKey" gorm:"column:wg_pre_shared_key"`
	KeepAlive         KeepAliveValue    `json:"keepAlive" gorm:"-"` // Numeric values or AmneziaWG ranges.
	KeepAliveLegacy   int               `json:"-" gorm:"column:wg_keep_alive;default:0"`
	KeepAliveRange    KeepAliveValue    `json:"-" gorm:"column:wg_keep_alive_range;type:text;default:''"`
	ForwardedPorts    string            `json:"forwardedPorts" gorm:"column:wg_forwarded_ports"`
	Secret            string            `json:"secret" gorm:"column:secret"`
	AdTag             string            `json:"adTag" gorm:"column:ad_tag;default:''"`
	LimitIP           int               `json:"limitIp" gorm:"column:limit_ip"`
	UserLimit         int               `json:"userLimit" gorm:"column:user_limit;default:0"`
	LimitHwid         int               `json:"limitHwid" gorm:"column:limit_hwid;default:0"`
	SpeedLimit        int               `json:"speedLimit" gorm:"column:speed_limit;default:0"`
	TotalGB           int64             `json:"totalGB" gorm:"column:total_gb"`
	ExpiryTime        int64             `json:"expiryTime" gorm:"column:expiry_time"`
	Enable            bool              `json:"enable" gorm:"default:true"`
	TgID              int64             `json:"tgId" gorm:"column:tg_id;index:idx_clients_tg_id"`
	Group             string            `json:"group" gorm:"column:group_name;default:'';index:idx_client_record_group"`
	Comment           string            `json:"comment"`
	Contacts          map[string]string `json:"contacts" gorm:"serializer:json;column:contacts;type:text"`
	// ContactsText holds the standard contact values, for the search box.
	ContactsText    string `json:"-" gorm:"column:contacts_text;default:''"`
	Reset           int    `json:"reset" gorm:"default:0"`
	ResetDay        int    `json:"resetDay" gorm:"column:reset_day;default:0"`
	ResetWeekday    int    `json:"resetWeekday" gorm:"column:reset_weekday;default:0"`
	ResetMax        int    `json:"resetMax" gorm:"column:reset_max;default:0"`
	TrafficReset    string `json:"trafficReset" gorm:"column:traffic_reset;default:never;index:idx_clients_traffic_reset"`
	TrafficResetDay int    `json:"trafficResetDay" gorm:"column:traffic_reset_day;default:1"`
	// TrafficResetMonth, TrafficResetEvery and TrafficResetCalendar shape the cycle; see Client.
	TrafficResetMonth    int    `json:"trafficResetMonth" gorm:"column:traffic_reset_month;default:0"`
	TrafficResetEvery    int    `json:"trafficResetEvery" gorm:"column:traffic_reset_every;default:0"`
	TrafficResetCalendar string `json:"trafficResetCalendar" gorm:"column:traffic_reset_calendar;default:''"`
	// TrafficResetAt is when the cycle last reset the traffic; an every-N-days cycle counts from it.
	TrafficResetAt int64 `json:"-" gorm:"column:traffic_reset_at;default:0"`
	CreatedAt      int64 `json:"createdAt" gorm:"autoCreateTime:milli"`
	UpdatedAt      int64 `json:"updatedAt" gorm:"autoUpdateTime:milli"`
	// Owned solely by the node-snapshot sweep, which soft-orphans instead of
	// deleting; orphans from any other cause stay at zero and are never reaped.
	SyncOrphanedAt int64 `json:"-" gorm:"column:sync_orphaned_at;default:0"`
	// The node whose merge orphaned the record: only that node may take it back.
	SyncOrphanedBy int `json:"-" gorm:"column:sync_orphaned_by;default:0"`
	// OwnerId is the admin account the user belongs to; 0 is the panel (main admins).
	OwnerId int `json:"ownerId" gorm:"column:owner_id;default:0;index"`
	// OwnerSuspended marks users switched off because their reseller ran out, so only those come back.
	OwnerSuspended bool `json:"-" gorm:"column:owner_suspended;default:false"`
}

func (ClientRecord) TableName() string { return "clients" }

func (r *ClientRecord) BeforeSave(*gorm.DB) error {
	legacy, ranged, err := splitKeepAliveStorage(r.KeepAlive)
	if err != nil {
		return err
	}
	r.KeepAliveLegacy = legacy
	r.KeepAliveRange = ranged
	return nil
}

func (r *ClientRecord) AfterFind(*gorm.DB) error {
	if r.KeepAliveLegacy != 0 {
		r.KeepAlive = KeepAliveValue(strconv.Itoa(r.KeepAliveLegacy))
	} else if r.KeepAliveRange != "" {
		r.KeepAlive = r.KeepAliveRange
	} else {
		r.KeepAlive = ""
	}
	return nil
}

func splitKeepAliveStorage(value KeepAliveValue) (int, KeepAliveValue, error) {
	if value == "" {
		return 0, "", nil
	}
	if n, err := strconv.Atoi(string(value)); err == nil && strconv.Itoa(n) == string(value) {
		if n == 0 {
			return 0, "0", nil
		}
		return n, "", nil
	}
	if err := value.Validate(true); err != nil || !strings.Contains(string(value), "-") {
		return 0, "", fmt.Errorf("invalid stored keepAlive %q", value)
	}
	return 0, value, nil
}

func KeepAliveStorage(value KeepAliveValue) (int, KeepAliveValue, error) {
	return splitKeepAliveStorage(value)
}

type ClientGroup struct {
	Id        int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Name      string `json:"name" gorm:"uniqueIndex;not null"`
	ResetUp   int64  `json:"resetUp" gorm:"column:reset_up;default:0"`
	ResetDown int64  `json:"resetDown" gorm:"column:reset_down;default:0"`
	CreatedAt int64  `json:"createdAt" gorm:"autoCreateTime:milli"`
	UpdatedAt int64  `json:"updatedAt" gorm:"autoUpdateTime:milli"`
}

func (ClientGroup) TableName() string { return "client_groups" }

// MarshalJSON emits the reverse column as a nested JSON object rather than an
// escaped JSON-text string, matching the same convention Inbound uses for its
// JSON-text columns. Empty storage renders as null.
func (r ClientRecord) MarshalJSON() ([]byte, error) {
	type alias ClientRecord
	return json.Marshal(struct {
		alias
		Reverse json.RawMessage `json:"reverse"`
	}{
		alias:   alias(r),
		Reverse: jsonStringFieldToRaw(r.Reverse),
	})
}

// UnmarshalJSON accepts reverse as either a JSON object (modern shape) or a
// JSON-encoded string (legacy shape).
func (r *ClientRecord) UnmarshalJSON(data []byte) error {
	type alias ClientRecord
	aux := struct {
		*alias
		Reverse json.RawMessage `json:"reverse"`
	}{
		alias: (*alias)(r),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	r.Reverse = jsonStringFieldFromRaw(aux.Reverse)
	return nil
}

type ClientInbound struct {
	ClientId     int    `json:"clientId" gorm:"primaryKey;column:client_id;index"`
	InboundId    int    `json:"inboundId" gorm:"primaryKey;column:inbound_id;index"`
	FlowOverride string `json:"flowOverride" gorm:"column:flow_override"`
	CreatedAt    int64  `json:"createdAt" gorm:"autoCreateTime:milli"`
}

func (ClientInbound) TableName() string { return "client_inbounds" }

type ClientHwid struct {
	Id          int    `json:"id" gorm:"primaryKey;autoIncrement"`
	SubID       string `json:"subId" gorm:"column:sub_id;not null;index;uniqueIndex:idx_client_hwids_sub_hash,priority:1"`
	HwidHash    string `json:"-" gorm:"column:hwid_hash;size:64;not null;uniqueIndex:idx_client_hwids_sub_hash,priority:2"`
	FirstSeen   int64  `json:"firstSeen" gorm:"column:first_seen;not null"`
	LastSeen    int64  `json:"lastSeen" gorm:"column:last_seen;not null;index"`
	UserAgent   string `json:"userAgent" gorm:"column:user_agent"`
	DeviceOS    string `json:"deviceOs" gorm:"column:device_os"`
	OsVersion   string `json:"osVersion" gorm:"column:os_version"`
	DeviceModel string `json:"deviceModel" gorm:"column:device_model"`
}

func (ClientHwid) TableName() string { return "client_hwids" }

// AppSession is a device signed in to the app API with a subscription link and
// one of its usernames; the device also holds a slot of the link's HWID limit.
type AppSession struct {
	Id         int    `json:"id" gorm:"primaryKey;autoIncrement"`
	SubID      string `json:"subId" gorm:"column:sub_id;not null;index"`
	Email      string `json:"email" gorm:"not null"`
	HwidHash   string `json:"-" gorm:"column:hwid_hash;size:64;not null;index"`
	TokenHash  string `json:"-" gorm:"column:token_hash;size:64;not null;uniqueIndex"`
	DeviceName string `json:"deviceName" gorm:"column:device_name"`
	DeviceOS   string `json:"deviceOs" gorm:"column:device_os"`
	OsVersion  string `json:"osVersion" gorm:"column:os_version"`
	AppVersion string `json:"appVersion" gorm:"column:app_version"`
	UserAgent  string `json:"userAgent" gorm:"column:user_agent"`
	CreatedAt  int64  `json:"createdAt" gorm:"column:created_at;not null"`
	LastSeen   int64  `json:"lastSeen" gorm:"column:last_seen;not null"`
}

func (AppSession) TableName() string { return "app_sessions" }

// AppLocation is a place the app offers, served by the inbounds linked to it on any
// protocol or server; InboundIds is kept in AppLocationInbound.
type AppLocation struct {
	Id          int    `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Name        string `json:"name" example:"Germany"`
	CountryCode string `json:"countryCode" gorm:"column:country_code" example:"DE"`
	City        string `json:"city" example:"Frankfurt"`
	Timezone    string `json:"timezone" example:"Europe/Berlin"`
	SortOrder   int    `json:"sortOrder" gorm:"column:sort_order;default:0" example:"0"`
	// Fragment has the app split the TLS hello of this location's Xray configs, against SNI filtering.
	Fragment   bool  `json:"fragment" gorm:"column:fragment;not null;default:false" example:"false"`
	InboundIds []int `json:"inboundIds" gorm:"-" example:"[3,7]"`
}

func (AppLocation) TableName() string { return "locations" }

// AppConnEvent is one connect attempt an app reported, kept without the account or device it
// came from: the panel sums them per location, protocol and network to show where connecting fails.
type AppConnEvent struct {
	Id         int    `json:"-" gorm:"primaryKey;autoIncrement"`
	At         int64  `json:"at" gorm:"column:at;not null;index"`
	LocationID int    `json:"locationId" gorm:"column:location_id;not null;default:0"`
	Protocol   string `json:"protocol" gorm:"size:32;not null"`
	OK         bool   `json:"ok" gorm:"column:ok;not null"`
	Ms         int    `json:"ms" gorm:"column:ms;not null;default:0"`
	Error      string `json:"error" gorm:"size:48"`
	Network    string `json:"network" gorm:"size:16"`
	Carrier    string `json:"carrier" gorm:"size:48"`
	OS         string `json:"os" gorm:"column:os;size:16"`
	AppVersion string `json:"appVersion" gorm:"column:app_version;size:24"`
}

func (AppConnEvent) TableName() string { return "app_conn_events" }

// AppNotice is a message the panel publishes to every app; Level is how loudly the
// app shows it: info in its notices list, warning and critical also as a banner.
type AppNotice struct {
	Id        int    `json:"id" gorm:"primaryKey;autoIncrement" example:"4"`
	Body      string `json:"body" gorm:"not null" example:"قطعی سرور هلند تا ساعت ۱۸"`
	Level     string `json:"level" gorm:"not null;default:info" example:"critical"`
	CreatedAt int64  `json:"createdAt" gorm:"column:created_at;not null" example:"1767225600000"`
}

func (AppNotice) TableName() string { return "app_notices" }

// SubGuideSection is an admin's own connection guide for one tab, platform and language of the
// subscription page, its blocks as JSON; without a row the page shows the shipped default.
type SubGuideSection struct {
	Id        int    `gorm:"primaryKey;autoIncrement"`
	Tab       string `gorm:"not null;uniqueIndex:idx_sub_guide_section_key"`
	Platform  string `gorm:"not null;uniqueIndex:idx_sub_guide_section_key"`
	Lang      string `gorm:"not null;uniqueIndex:idx_sub_guide_section_key"`
	Blocks    string `gorm:"type:text;not null"`
	UpdatedAt int64  `gorm:"column:updated_at;not null;autoUpdateTime:milli"`
}

func (SubGuideSection) TableName() string { return "sub_guide_sections" }

// SubGuideMedia is a video or picture an admin uploaded for the guide, stored under Name in the
// panel's sub-guide folder; Title is the name it was uploaded with.
type SubGuideMedia struct {
	Id        int    `json:"id" gorm:"primaryKey;autoIncrement" example:"3"`
	Name      string `json:"name" gorm:"not null;uniqueIndex" example:"0f1e2d3c4b5a69788796a5b4c3d2e1f0.mp4"`
	Title     string `json:"title" gorm:"not null" example:"wireguard-android.mp4"`
	Kind      string `json:"kind" gorm:"not null" example:"video"`
	Size      int64  `json:"size" gorm:"not null" example:"7340032"`
	CreatedAt int64  `json:"createdAt" gorm:"column:created_at;not null;autoCreateTime:milli" example:"1767225600000"`
}

func (SubGuideMedia) TableName() string { return "sub_guide_media" }

// AppReport is a support report a signed-in app sent: the user's words and its log, filed under
// the session's account and that account's Telegram id as they were at the time.
type AppReport struct {
	Id         int    `json:"id" gorm:"primaryKey;autoIncrement" example:"12"`
	CreatedAt  int64  `json:"createdAt" gorm:"column:created_at;not null;index" example:"1767225600000"`
	SubID      string `json:"subId" gorm:"column:sub_id;not null" example:"k3x9q2m7"`
	Email      string `json:"email" gorm:"not null;index" example:"dana@example.com"`
	TgID       int64  `json:"tgId" gorm:"column:tg_id" example:"987654321"`
	HwidHash   string `json:"-" gorm:"column:hwid_hash;size:64;not null;index"`
	DeviceName string `json:"deviceName" gorm:"column:device_name" example:"Pixel 8"`
	DeviceOS   string `json:"deviceOs" gorm:"column:device_os" example:"android"`
	OsVersion  string `json:"osVersion" gorm:"column:os_version" example:"15"`
	AppVersion string `json:"appVersion" gorm:"column:app_version" example:"1.1.0"`
	Message    string `json:"message" example:"به هیچ لوکیشنی وصل نشد"`
	Log        string `json:"log,omitempty" example:"=== app ===\n2026-11-19 01:02:03.456 [vpn] trying vless"`
	LogSize    int    `json:"logSize" gorm:"column:log_size" example:"48213"`
	Seen       bool   `json:"seen" gorm:"not null;default:false" example:"false"`
}

func (AppReport) TableName() string { return "app_reports" }

// AppLocationInbound links an inbound to the one location it serves.
type AppLocationInbound struct {
	InboundID  int `gorm:"column:inbound_id;primaryKey;autoIncrement:false"`
	LocationID int `gorm:"column:location_id;index"`
}

func (AppLocationInbound) TableName() string { return "location_inbounds" }

// ClientExternalLink is a per-client entry surfaced in the client's
// subscription. Two kinds:
//   - "link": a single third-party share link (vless://, vmess://, trojan://,
//     ss://, hysteria2://, wireguard://). Emitted verbatim in raw subs; parsed
//     into an outbound/proxy for JSON and Clash.
//   - "subscription": a remote subscription URL. The panel fetches it (cached),
//     decodes its links, and merges them into the client's subscription.
type ClientExternalLink struct {
	Id             int    `json:"id" gorm:"primaryKey;autoIncrement"`
	ClientId       int    `json:"clientId" gorm:"index;column:client_id"`
	Kind           string `json:"kind" gorm:"column:kind"`
	Value          string `json:"value" gorm:"column:value"`
	Remark         string `json:"remark" gorm:"column:remark"`
	Enable         *bool  `json:"enable" gorm:"column:enable;default:true"`
	ExpiryTime     int64  `json:"expiryTime" gorm:"column:expiry_time;default:0"`
	NamePrefix     string `json:"namePrefix" gorm:"column:name_prefix"`
	LastFetchAt    int64  `json:"lastFetchAt" gorm:"column:last_fetch_at;default:0"`
	LastFetchError string `json:"lastFetchError" gorm:"column:last_fetch_error"`
	SortIndex      int    `json:"sortIndex" gorm:"column:sort_index"`
	CreatedAt      int64  `json:"createdAt" gorm:"autoCreateTime:milli"`
}

func (ClientExternalLink) TableName() string { return "client_external_links" }

// External link kinds.
const (
	ExternalLinkKindLink         = "link"
	ExternalLinkKindSubscription = "subscription"
)

type InboundFallback struct {
	Id        int    `json:"id" gorm:"primaryKey;autoIncrement"`
	MasterId  int    `json:"masterId" gorm:"index;not null;column:master_id"`
	ChildId   int    `json:"childId" gorm:"index;not null;column:child_id"`
	Name      string `json:"name"`
	Alpn      string `json:"alpn"`
	Path      string `json:"path"`
	Dest      string `json:"dest"`
	Xver      int    `json:"xver"`
	SortOrder int    `json:"sortOrder" gorm:"default:0;column:sort_order"`
}

func (InboundFallback) TableName() string { return "inbound_fallbacks" }

type Host struct {
	Id                int      `json:"id" form:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	GroupId           string   `json:"groupId" form:"groupId" gorm:"column:group_id;index"`
	InboundId         int      `json:"inboundId" form:"inboundId" gorm:"index;not null;column:inbound_id" validate:"required" example:"1"`
	SortOrder         int      `json:"sortOrder" form:"sortOrder" gorm:"default:0;column:sort_order"`
	Remark            string   `json:"remark" form:"remark" validate:"required,max=256" example:"cdn-front"`
	ServerDescription string   `json:"serverDescription" form:"serverDescription" gorm:"column:server_description" validate:"omitempty,max=64"`
	IsDisabled        bool     `json:"isDisabled" form:"isDisabled" gorm:"default:false;column:is_disabled"`
	IsHidden          bool     `json:"isHidden" form:"isHidden" gorm:"default:false;column:is_hidden"`
	Tags              []string `json:"tags" form:"tags" gorm:"serializer:json"`

	Address string `json:"address" form:"address" example:"cdn.example.com"`
	Port    int    `json:"port" form:"port" gorm:"default:0" validate:"gte=0,lte=65535" example:"8443"`

	Security               string   `json:"security" form:"security" gorm:"default:same" validate:"omitempty,oneof=same tls none reality" example:"same"`
	Sni                    string   `json:"sni" form:"sni"`
	Snis                   []string `json:"snis,omitempty" form:"snis" gorm:"serializer:json;column:snis"`
	SniSharedRandom        bool     `json:"sniSharedRandom" form:"sniSharedRandom" gorm:"column:sni_shared_random"`
	HostHeader             string   `json:"hostHeader" form:"hostHeader" gorm:"column:host_header"`
	Path                   string   `json:"path" form:"path"`
	Alpn                   []string `json:"alpn" form:"alpn" gorm:"serializer:json"`
	Fingerprint            string   `json:"fingerprint" form:"fingerprint"`
	CipherSuites           string   `json:"cipherSuites" form:"cipherSuites" gorm:"column:cipher_suites"`
	OverrideSniFromAddress bool     `json:"overrideSniFromAddress" form:"overrideSniFromAddress" gorm:"column:override_sni_from_address"`
	KeepSniBlank           bool     `json:"keepSniBlank" form:"keepSniBlank" gorm:"column:keep_sni_blank"`
	PinnedPeerCertSha256   []string `json:"pinnedPeerCertSha256" form:"pinnedPeerCertSha256" gorm:"serializer:json;column:pinned_peer_cert_sha256"`
	VerifyPeerCertByName   string   `json:"verifyPeerCertByName" form:"verifyPeerCertByName" gorm:"column:verify_peer_cert_by_name"`
	AllowInsecure          bool     `json:"allowInsecure" form:"allowInsecure" gorm:"column:allow_insecure"`
	EchConfigList          string   `json:"echConfigList" form:"echConfigList" gorm:"column:ech_config_list"`

	MuxParams     string `json:"muxParams" form:"muxParams" gorm:"type:text;column:mux_params"`
	SockoptParams string `json:"sockoptParams" form:"sockoptParams" gorm:"type:text;column:sockopt_params"`
	// FinalMask is a JSON object of xray finalmask masks (tcp/udp/quicParams),
	// merged into this host's JSON-subscription stream. Empty = no override.
	FinalMask string `json:"finalMask" form:"finalMask" gorm:"type:text;column:final_mask"`

	// Single VLESS route value (0-65535) baked into the subscription UUID's 3rd
	// group (bytes 6-7), which xray reads via net.PortFromBytes(id[6:8]). Empty = none.
	VlessRoute string `json:"vlessRoute" form:"vlessRoute" gorm:"column:vless_route" example:"443"`

	ExcludeFromSubTypes []string `json:"excludeFromSubTypes" form:"excludeFromSubTypes" gorm:"serializer:json;column:exclude_from_sub_types"`

	MihomoIpVersion string `json:"mihomoIpVersion" form:"mihomoIpVersion" gorm:"column:mihomo_ip_version" validate:"omitempty,oneof=dual ipv4 ipv6 ipv4-prefer ipv6-prefer"`
	MihomoX25519    bool   `json:"mihomoX25519" form:"mihomoX25519" gorm:"column:mihomo_x25519"`
	ShuffleHost     bool   `json:"shuffleHost" form:"shuffleHost" gorm:"column:shuffle_host"`
	RandomCount     int    `json:"randomCount" form:"randomCount" gorm:"default:1;column:random_count" example:"1"`

	NodeGuids []string `json:"nodeGuids,omitempty" form:"nodeGuids" gorm:"serializer:json;column:node_guids"`

	CreatedAt int64 `json:"createdAt" gorm:"autoCreateTime:milli"`
	UpdatedAt int64 `json:"updatedAt" gorm:"autoUpdateTime:milli"`
}

func (Host) TableName() string { return "hosts" }

// HostTombstone keeps the inbound a deleted host served, so a client still bound to that host
// fails closed on that inbound alone.
type HostTombstone struct {
	HostId    int `json:"hostId" gorm:"primaryKey;autoIncrement:false;column:host_id"`
	InboundId int `json:"inboundId" gorm:"not null;column:inbound_id"`
}

func (HostTombstone) TableName() string { return "host_tombstones" }

// KeepAliveSeconds returns a scalar value; ranges are emitted by native AWG config.
func (c Client) KeepAliveSeconds() int {
	if c.KeepAlive == nil {
		return 0
	}
	return c.KeepAlive.Seconds()
}

// LimitedKeepAlive is the keepalive of a config that names none: a limited account's seat follows
// its peer's traffic, and a relay or mobile NAT forgets an idle UDP mapping within a minute or two.
const LimitedKeepAlive = 25

// ExportKeepAliveSeconds is the keepalive a client's WireGuard config carries; a client set to 0
// without a user limit has it off.
func (c Client) ExportKeepAliveSeconds() int {
	if ka := c.KeepAliveSeconds(); ka > 0 {
		return ka
	}
	if c.KeepAlive != nil && c.UserLimit <= 0 {
		return 0
	}
	return LimitedKeepAlive
}

func (c Client) KeepAliveText() string {
	if c.KeepAlive == nil {
		return ""
	}
	return c.KeepAlive.String()
}

func KeepAlivePtr(v int) *KeepAliveValue {
	value := KeepAliveValue(fmt.Sprintf("%d", v))
	return &value
}

func keepAlivePtr(value KeepAliveValue) *KeepAliveValue {
	if value == "" {
		return nil
	}
	v := value
	return &v
}

func keepAliveValue(value *KeepAliveValue) KeepAliveValue {
	if value == nil {
		return ""
	}
	return *value
}

// ForwardedPortsSpec is the client's port-forwarding spec, "" when unset.
func (c Client) ForwardedPortsSpec() string {
	if c.ForwardedPorts == nil {
		return ""
	}
	return strings.TrimSpace(*c.ForwardedPorts)
}

// ForwardedPortsPtr wraps an explicit spec, "" included: distinct from a nil
// ForwardedPorts, which means the field was never sent.
func ForwardedPortsPtr(spec string) *string { return &spec }

// nonEmptyForwardedPorts keeps a stored "" nil: a record re-saved as a client must not
// read as a request to withdraw the forwards.
func nonEmptyForwardedPorts(spec string) *string {
	if spec == "" {
		return nil
	}
	return ForwardedPortsPtr(spec)
}

func (c *Client) ToRecord() *ClientRecord {
	rec := &ClientRecord{
		Email:                c.Email,
		SubID:                c.SubID,
		UUID:                 c.ID,
		Password:             c.Password,
		Auth:                 c.Auth,
		Flow:                 c.Flow,
		Security:             c.Security,
		ClientHostRuleIds:    CloneClientHostRuleIds(c.ClientHostRuleIds),
		LimitIP:              c.LimitIP,
		UserLimit:            c.UserLimit,
		SpeedLimit:           c.SpeedLimit,
		TotalGB:              c.TotalGB,
		ExpiryTime:           c.ExpiryTime,
		Enable:               c.Enable,
		TgID:                 c.TgID,
		Group:                strings.TrimSpace(c.Group),
		Comment:              c.Comment,
		Contacts:             CloneContacts(c.Contacts),
		ContactsText:         ContactsSearchText(c.Contacts),
		Reset:                c.Reset,
		ResetDay:             c.ResetDay,
		ResetWeekday:         c.ResetWeekday,
		ResetMax:             c.ResetMax,
		TrafficReset:         c.TrafficReset,
		TrafficResetDay:      c.TrafficResetDay,
		TrafficResetMonth:    c.TrafficResetMonth,
		TrafficResetEvery:    c.TrafficResetEvery,
		TrafficResetCalendar: c.TrafficResetCalendar,
		CreatedAt:            c.CreatedAt,
		UpdatedAt:            c.UpdatedAt,

		PrivateKey:     c.PrivateKey,
		PublicKey:      c.PublicKey,
		AllowedIPs:     strings.Join(c.AllowedIPs, ","),
		PreSharedKey:   c.PreSharedKey,
		KeepAlive:      keepAliveValue(c.KeepAlive),
		ForwardedPorts: c.ForwardedPortsSpec(),
		Secret:         c.Secret,
		AdTag:          c.AdTag,
	}
	if c.Reverse != nil {
		if b, err := json.Marshal(c.Reverse); err == nil {
			rec.Reverse = string(b)
		}
	}
	return rec
}

func splitWireguardAllowedIPs(csv string) []string {
	if csv == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (r *ClientRecord) ToClient() *Client {
	c := &Client{
		ID:                   r.UUID,
		Email:                r.Email,
		SubID:                r.SubID,
		Password:             r.Password,
		Auth:                 r.Auth,
		Flow:                 r.Flow,
		Security:             r.Security,
		ClientHostRuleIds:    CloneClientHostRuleIds(r.ClientHostRuleIds),
		LimitIP:              r.LimitIP,
		UserLimit:            r.UserLimit,
		SpeedLimit:           r.SpeedLimit,
		TotalGB:              r.TotalGB,
		ExpiryTime:           r.ExpiryTime,
		Enable:               r.Enable,
		TgID:                 r.TgID,
		Group:                r.Group,
		Comment:              r.Comment,
		Contacts:             CloneContacts(r.Contacts),
		Reset:                r.Reset,
		ResetDay:             r.ResetDay,
		ResetWeekday:         r.ResetWeekday,
		ResetMax:             r.ResetMax,
		TrafficReset:         r.TrafficReset,
		TrafficResetDay:      r.TrafficResetDay,
		TrafficResetMonth:    r.TrafficResetMonth,
		TrafficResetEvery:    r.TrafficResetEvery,
		TrafficResetCalendar: r.TrafficResetCalendar,
		CreatedAt:            r.CreatedAt,
		UpdatedAt:            r.UpdatedAt,

		PrivateKey:     r.PrivateKey,
		PublicKey:      r.PublicKey,
		AllowedIPs:     splitWireguardAllowedIPs(r.AllowedIPs),
		PreSharedKey:   r.PreSharedKey,
		KeepAlive:      keepAlivePtr(r.KeepAlive),
		ForwardedPorts: nonEmptyForwardedPorts(r.ForwardedPorts),
		Secret:         r.Secret,
		AdTag:          r.AdTag,
	}
	if r.Reverse != "" {
		var rev ClientReverse
		if err := json.Unmarshal([]byte(r.Reverse), &rev); err == nil {
			c.Reverse = &rev
		}
	}
	return c
}

type ClientMergeConflict struct {
	Field string
	Old   any
	New   any
	Kept  any
}

// CloneClientHostRuleIds copies a host binding list, preserving the
// nil vs empty distinction so an explicit clear is not confused with unset.
func CloneClientHostRuleIds(in []int) []int {
	if in == nil {
		return nil
	}
	out := make([]int, len(in))
	copy(out, in)
	return out
}

// NormalizeClientHostRuleIds drops non-positive and repeated ids, keeping order; nil stays nil,
// since nil means "leave the stored binding alone" and empty clears it.
func NormalizeClientHostRuleIds(in []int) []int {
	if in == nil {
		return nil
	}
	out := make([]int, 0, len(in))
	seen := make(map[int]struct{}, len(in))
	for _, id := range in {
		if _, dup := seen[id]; id <= 0 || dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// equalClientHostRuleIds compares binding lists as sets of positive ids.
func equalClientHostRuleIds(a, b []int) bool {
	na, nb := NormalizeClientHostRuleIds(a), NormalizeClientHostRuleIds(b)
	if len(na) != len(nb) {
		return false
	}
	seen := make(map[int]int, len(na))
	for _, id := range na {
		seen[id]++
	}
	for _, id := range nb {
		seen[id]--
		if seen[id] < 0 {
			return false
		}
	}
	return true
}

// EncodeClientHostRuleIds marshals ids into the JSON text stored by raw
// column writes (Update/Updates), which bypass GORM's serializer.
// ContactFields are the customer fields the panel searches, filters and exports.
var ContactFields = []string{"telegram", "email", "phone", "bale", "soroush", "rubika"}

// CloneContacts copies a contact map; nil stays nil, which leaves stored contacts alone.
func CloneContacts(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// ContactsSearchText joins the standard contact values, the part of a contact map searched.
func ContactsSearchText(c map[string]string) string {
	parts := make([]string, 0, len(ContactFields))
	for _, f := range ContactFields {
		if v := strings.TrimSpace(c[f]); v != "" {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, " ")
}

// EncodeContacts is the stored form of a contact map.
func EncodeContacts(c map[string]string) string {
	if len(c) == 0 {
		return "{}"
	}
	b, err := json.Marshal(c)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func EncodeClientHostRuleIds(ids []int) string {
	b, err := json.Marshal(ids)
	if err != nil {
		return "null"
	}
	return string(b)
}

// EffectiveClientHostRuleIds returns the client's bound host rule ids, deduplicated, in order.
func EffectiveClientHostRuleIds(c Client) []int {
	return NormalizeClientHostRuleIds(c.ClientHostRuleIds)
}

type OutboundSubscription struct {
	Id                   int    `json:"id" form:"id" gorm:"primaryKey;autoIncrement"`
	Remark               string `json:"remark" form:"remark"`
	Url                  string `json:"url" form:"url"`
	Enabled              bool   `json:"enabled" form:"enabled" gorm:"default:true"`
	AllowPrivate         bool   `json:"allowPrivate" form:"allowPrivate" gorm:"default:false"`
	AllowInsecure        bool   `json:"allowInsecure" form:"allowInsecure" gorm:"default:false"`
	UserAgent            string `json:"userAgent" form:"userAgent"`
	TagPrefix            string `json:"tagPrefix" form:"tagPrefix"`
	UpdateInterval       int    `json:"updateInterval" form:"updateInterval" gorm:"default:600"` // seconds between refreshes
	Priority             int    `json:"priority" form:"priority" gorm:"default:0"`               // order among subscriptions in the merged outbounds (lower = earlier)
	Prepend              bool   `json:"prepend" form:"prepend" gorm:"default:false"`             // place this subscription's outbounds before the manual template outbounds
	LastUpdated          int64  `json:"lastUpdated" form:"lastUpdated"`
	LastError            string `json:"lastError" form:"lastError"`
	LastFetchedOutbounds string `json:"lastFetchedOutbounds" form:"lastFetchedOutbounds" gorm:"type:text"`
	LinkIdentities       string `json:"-" gorm:"type:text;column:link_identities"`
	CreatedAt            int64  `json:"createdAt" gorm:"autoCreateTime:milli"`
	UpdatedAt            int64  `json:"updatedAt" gorm:"autoUpdateTime:milli"`
	OutboundCount        int    `json:"outboundCount" gorm:"-"`
}

// SubBalancer is one extra JSON-subscription config document whose members are
// the selected inbounds' proxy outbounds. SortOrder shares SubSortIndex semantics.
type SubBalancer struct {
	Id         int    `json:"id" form:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Remark     string `json:"remark" form:"remark" validate:"required,max=256" example:"auto-fastest"`
	Strategy   string `json:"strategy" form:"strategy" validate:"omitempty,oneof=leastLoad leastPing random roundRobin" example:"random"`
	InboundIds []int  `json:"inboundIds" form:"inboundIds" gorm:"serializer:json;column:inbound_ids" example:"[1,3]"`
	// inboundId -> leastLoad weight; absent entries mean 1.0. Only meaningful
	// with Strategy "leastLoad" — xray ignores costs on every other strategy.
	MemberWeights map[int]float64 `json:"memberWeights,omitempty" form:"memberWeights" gorm:"serializer:json;column:member_weights"`
	SortOrder     int             `json:"sortOrder" form:"sortOrder" gorm:"column:sort_order" validate:"omitempty,gte=1" example:"1"`
	// No gorm default:true — a bool default makes an explicit false at insert
	// collapse back to the column default (zero value is skipped).
	Enabled   bool  `json:"enabled" form:"enabled" example:"true"`
	CreatedAt int64 `json:"createdAt" gorm:"autoCreateTime:milli" example:"1710000000000"`
	UpdatedAt int64 `json:"updatedAt" gorm:"autoUpdateTime:milli" example:"1710000000000"`
}

func MergeClientRecord(existing *ClientRecord, incoming *ClientRecord) []ClientMergeConflict {
	var conflicts []ClientMergeConflict
	keep := func(field string, oldV, newV, kept any) {
		conflicts = append(conflicts, ClientMergeConflict{Field: field, Old: oldV, New: newV, Kept: kept})
	}
	const redacted = "<redacted>"
	keepSecret := func(field string) {
		conflicts = append(conflicts, ClientMergeConflict{Field: field, Old: redacted, New: redacted, Kept: redacted})
	}

	incomingNewer := incoming.UpdatedAt > existing.UpdatedAt ||
		(incoming.UpdatedAt == existing.UpdatedAt && incoming.CreatedAt > existing.CreatedAt)

	if existing.UUID != incoming.UUID && incoming.UUID != "" {
		if incomingNewer || existing.UUID == "" {
			existing.UUID = incoming.UUID
		}
		keepSecret("uuid")
	}
	if existing.Password != incoming.Password && incoming.Password != "" {
		if incomingNewer || existing.Password == "" {
			existing.Password = incoming.Password
			keepSecret("password")
		}
	}
	if existing.Auth != incoming.Auth && incoming.Auth != "" {
		if incomingNewer || existing.Auth == "" {
			existing.Auth = incoming.Auth
			keepSecret("auth")
		}
	}
	if existing.Flow != incoming.Flow && incoming.Flow != "" {
		if incomingNewer || existing.Flow == "" {
			keep("flow", existing.Flow, incoming.Flow, incoming.Flow)
			existing.Flow = incoming.Flow
		}
	}
	if existing.Security != incoming.Security && incoming.Security != "" {
		if incomingNewer || existing.Security == "" {
			keep("security", existing.Security, incoming.Security, incoming.Security)
			existing.Security = incoming.Security
		}
	}
	if existing.SubID != incoming.SubID && incoming.SubID != "" {
		if incomingNewer || existing.SubID == "" {
			existing.SubID = incoming.SubID
			keepSecret("subId")
		}
	}
	if existing.TotalGB != incoming.TotalGB {
		picked := existing.TotalGB
		if existing.TotalGB == 0 || (incoming.TotalGB != 0 && incoming.TotalGB > existing.TotalGB) {
			picked = incoming.TotalGB
		}
		if picked != existing.TotalGB {
			keep("totalGB", existing.TotalGB, incoming.TotalGB, picked)
			existing.TotalGB = picked
		}
	}
	if existing.ExpiryTime != incoming.ExpiryTime {
		picked := existing.ExpiryTime
		if existing.ExpiryTime == 0 || (incoming.ExpiryTime != 0 && incoming.ExpiryTime > existing.ExpiryTime) {
			picked = incoming.ExpiryTime
		}
		if picked != existing.ExpiryTime {
			keep("expiryTime", existing.ExpiryTime, incoming.ExpiryTime, picked)
			existing.ExpiryTime = picked
		}
	}
	if existing.LimitIP != incoming.LimitIP && incoming.LimitIP != 0 {
		picked := existing.LimitIP
		if existing.LimitIP == 0 || incoming.LimitIP > existing.LimitIP {
			picked = incoming.LimitIP
		}
		if picked != existing.LimitIP {
			keep("limitIp", existing.LimitIP, incoming.LimitIP, picked)
			existing.LimitIP = picked
		}
	}
	if existing.UserLimit != incoming.UserLimit && incoming.UserLimit != 0 {
		picked := existing.UserLimit
		if existing.UserLimit == 0 || incoming.UserLimit > existing.UserLimit {
			picked = incoming.UserLimit
		}
		if picked != existing.UserLimit {
			keep("userLimit", existing.UserLimit, incoming.UserLimit, picked)
			existing.UserLimit = picked
		}
	}
	if existing.SpeedLimit != incoming.SpeedLimit && incoming.SpeedLimit != 0 {
		picked := existing.SpeedLimit
		if existing.SpeedLimit == 0 || incoming.SpeedLimit > existing.SpeedLimit {
			picked = incoming.SpeedLimit
		}
		if picked != existing.SpeedLimit {
			keep("speedLimit", existing.SpeedLimit, incoming.SpeedLimit, picked)
			existing.SpeedLimit = picked
		}
	}
	if existing.LimitHwid != incoming.LimitHwid && incoming.LimitHwid != 0 {
		picked := existing.LimitHwid
		if existing.LimitHwid == 0 || incoming.LimitHwid > existing.LimitHwid {
			picked = incoming.LimitHwid
		}
		if picked != existing.LimitHwid {
			keep("limitHwid", existing.LimitHwid, incoming.LimitHwid, picked)
			existing.LimitHwid = picked
		}
	}
	if existing.TgID != incoming.TgID && incoming.TgID != 0 {
		if incomingNewer || existing.TgID == 0 {
			keep("tgId", existing.TgID, incoming.TgID, incoming.TgID)
			existing.TgID = incoming.TgID
		}
	}
	if existing.ResetWeekday != 0 || incoming.ResetWeekday != 0 {
		// A mode switch must carry its zeroes, not fill them from another mode.
		// Empty snapshots still preserve the existing schedule during migration.
		incomingSet := incoming.Reset != 0 || incoming.ResetDay != 0 || incoming.ResetWeekday != 0
		existingSet := existing.Reset != 0 || existing.ResetDay != 0 || existing.ResetWeekday != 0
		if incomingSet && (incomingNewer || !existingSet) {
			for _, field := range []struct {
				name    string
				current *int
				value   int
			}{
				{"reset", &existing.Reset, incoming.Reset},
				{"resetDay", &existing.ResetDay, incoming.ResetDay},
				{"resetWeekday", &existing.ResetWeekday, incoming.ResetWeekday},
			} {
				if *field.current != field.value {
					keep(field.name, *field.current, field.value, field.value)
					*field.current = field.value
				}
			}
		}
	} else {
		if existing.Reset != incoming.Reset && incoming.Reset != 0 {
			if incomingNewer || existing.Reset == 0 {
				keep("reset", existing.Reset, incoming.Reset, incoming.Reset)
				existing.Reset = incoming.Reset
			}
		}
		if existing.ResetDay != incoming.ResetDay && incoming.ResetDay != 0 {
			if incomingNewer || existing.ResetDay == 0 {
				keep("resetDay", existing.ResetDay, incoming.ResetDay, incoming.ResetDay)
				existing.ResetDay = incoming.ResetDay
			}
		}
	}
	if existing.ResetMax != incoming.ResetMax && incoming.ResetMax != 0 {
		if incomingNewer || existing.ResetMax == 0 {
			keep("resetMax", existing.ResetMax, incoming.ResetMax, incoming.ResetMax)
			existing.ResetMax = incoming.ResetMax
		}
	}
	if existing.TrafficReset != incoming.TrafficReset && incoming.TrafficReset != "" {
		if incomingNewer || existing.TrafficReset == "" {
			keep("trafficReset", existing.TrafficReset, incoming.TrafficReset, incoming.TrafficReset)
			existing.TrafficReset = incoming.TrafficReset
		}
	}
	if existing.TrafficResetDay != incoming.TrafficResetDay && incoming.TrafficResetDay != 0 {
		if incomingNewer || existing.TrafficResetDay == 0 {
			keep("trafficResetDay", existing.TrafficResetDay, incoming.TrafficResetDay, incoming.TrafficResetDay)
			existing.TrafficResetDay = incoming.TrafficResetDay
		}
	}
	if existing.Reverse != incoming.Reverse && incoming.Reverse != "" {
		if incomingNewer || existing.Reverse == "" {
			keep("reverse", existing.Reverse, incoming.Reverse, incoming.Reverse)
			existing.Reverse = incoming.Reverse
		}
	}
	if existing.PrivateKey != incoming.PrivateKey && incoming.PrivateKey != "" {
		if incomingNewer || existing.PrivateKey == "" {
			existing.PrivateKey = incoming.PrivateKey
			keepSecret("privateKey")
		}
	}
	if existing.PublicKey != incoming.PublicKey && incoming.PublicKey != "" {
		if incomingNewer || existing.PublicKey == "" {
			existing.PublicKey = incoming.PublicKey
			keepSecret("publicKey")
		}
	}
	if existing.PreSharedKey != incoming.PreSharedKey && incoming.PreSharedKey != "" {
		if incomingNewer || existing.PreSharedKey == "" {
			existing.PreSharedKey = incoming.PreSharedKey
			keepSecret("preSharedKey")
		}
	}
	if existing.Secret != incoming.Secret && incoming.Secret != "" {
		if incomingNewer || existing.Secret == "" {
			existing.Secret = incoming.Secret
			keepSecret("secret")
		}
	}
	if existing.AllowedIPs != incoming.AllowedIPs && incoming.AllowedIPs != "" {
		if incomingNewer || existing.AllowedIPs == "" {
			keep("allowedIPs", existing.AllowedIPs, incoming.AllowedIPs, incoming.AllowedIPs)
			existing.AllowedIPs = incoming.AllowedIPs
		}
	}
	if incoming.KeepAlive != "" && existing.KeepAlive != incoming.KeepAlive {
		if incomingNewer || existing.KeepAlive == "" {
			keep("keepAlive", existing.KeepAlive, incoming.KeepAlive, incoming.KeepAlive)
			existing.KeepAlive = incoming.KeepAlive
		}
	}
	if existing.ForwardedPorts != incoming.ForwardedPorts && incoming.ForwardedPorts != "" {
		if incomingNewer || existing.ForwardedPorts == "" {
			keep("forwardedPorts", existing.ForwardedPorts, incoming.ForwardedPorts, incoming.ForwardedPorts)
			existing.ForwardedPorts = incoming.ForwardedPorts
		}
	}
	if existing.Comment != incoming.Comment && incoming.Comment != "" {
		if incomingNewer || existing.Comment == "" {
			keep("comment", existing.Comment, incoming.Comment, incoming.Comment)
			existing.Comment = incoming.Comment
		}
	}
	if existing.Group != incoming.Group && incoming.Group != "" {
		if incomingNewer || existing.Group == "" {
			keep("group", existing.Group, incoming.Group, incoming.Group)
			existing.Group = incoming.Group
		}
	}
	if !equalClientHostRuleIds(existing.ClientHostRuleIds, incoming.ClientHostRuleIds) && incoming.ClientHostRuleIds != nil {
		if incomingNewer || existing.ClientHostRuleIds == nil {
			keep("clientHostRuleIds", existing.ClientHostRuleIds, incoming.ClientHostRuleIds, incoming.ClientHostRuleIds)
			existing.ClientHostRuleIds = CloneClientHostRuleIds(incoming.ClientHostRuleIds)
		}
	}
	existing.ClientHostRuleIds = NormalizeClientHostRuleIds(existing.ClientHostRuleIds)
	if existing.Enable != incoming.Enable {
		if incoming.Enable {
			if !existing.Enable {
				keep("enable", existing.Enable, incoming.Enable, true)
				existing.Enable = true
			}
		}
	}
	if incoming.CreatedAt != 0 && (existing.CreatedAt == 0 || incoming.CreatedAt < existing.CreatedAt) {
		existing.CreatedAt = incoming.CreatedAt
	}
	if incoming.UpdatedAt > existing.UpdatedAt {
		existing.UpdatedAt = incoming.UpdatedAt
	}
	return conflicts
}

// TunnelEnd is one end of a tunnel between this server and another; its
// settings are the JSON internal/tunnel reads for its kind.
type TunnelEnd struct {
	Id        int    `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	PairId    string `json:"pairId" gorm:"column:pair_id;uniqueIndex;not null" example:"5d1c0a9e7b2f4c11a0e3d8f6"`
	Name      string `json:"name" gorm:"not null" example:"uk-relay"`
	Kind      string `json:"kind" gorm:"not null" example:"gre"`
	Role      string `json:"role" gorm:"not null" example:"client"`
	Enable    bool   `json:"enable" gorm:"default:true" example:"true"`
	RelayId   int    `json:"relayId" gorm:"column:relay_id;default:0;index" example:"0"`
	Settings  string `json:"settings" gorm:"type:text" example:"{}"`
	CreatedAt int64  `json:"createdAt" gorm:"autoCreateTime:milli" example:"1763300000000"`
	UpdatedAt int64  `json:"updatedAt" gorm:"autoUpdateTime:milli" example:"1763300000000"`
}

// Addon is a program installed into the panel through its manifest: it acts with its own
// API token, narrowed to the permissions it asked for, and hears events through a webhook.
type Addon struct {
	Id          int    `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	AddonId     string `json:"addonId" gorm:"uniqueIndex;not null" example:"mirza-bot"`
	Name        string `json:"name" example:"Mirza Bot"`
	Version     string `json:"version" example:"1.0.0"`
	Manifest    string `json:"-" gorm:"type:text"`
	TokenId     int    `json:"tokenId" example:"7"`
	WebhookId   int    `json:"webhookId" example:"3"`
	Enable      bool   `json:"enable" example:"true"`
	InstalledBy int    `json:"installedBy" example:"1"`
	CreatedAt   int64  `json:"createdAt" gorm:"autoCreateTime:milli" example:"1763300000000"`
}

// TunnelGroup is a set of this relay's tunnels to several origins that share forwarded
// ports, in failover, balance or weighted; Settings holds the forwards as tunnel settings do.
type TunnelGroup struct {
	Id      int    `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Name    string `json:"name" gorm:"not null" example:"origins"`
	Mode    string `json:"mode" gorm:"not null;default:failover" example:"failover"`
	Members []int  `json:"members" gorm:"serializer:json" example:"[1,2]"`
	Backups []int  `json:"backups" gorm:"serializer:json" example:"[3]"`
	Sticky  bool   `json:"sticky" gorm:"not null;default:false" example:"false"`
	// Weights are the members' in weighted mode, in their order; none has them measured.
	Weights []int `json:"weights" gorm:"serializer:json" example:"[80,20]"`
	// Draining members and backups take no new connection.
	Draining  []int  `json:"draining" gorm:"serializer:json" example:"[]"`
	Forwards  string `json:"-" gorm:"type:text"`
	Enable    bool   `json:"enable" example:"true"`
	CreatedAt int64  `json:"createdAt" gorm:"autoCreateTime:milli" example:"1763300000000"`
	// RelayId places the group on that managed relay, over this panel's ends of its tunnels.
	RelayId int `json:"relayId" gorm:"not null;default:0" example:"0"`
	// PairId names a group placed on a relay, on both panels; empty for a group of this server's own.
	PairId string `json:"pairId" gorm:"index" example:"9f3c2a7b1d4e5f6071829304"`
}

// TunnelBench is a finished tunnel test as this server saw it; Report is its JSON.
type TunnelBench struct {
	Id         int    `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	BenchId    string `json:"benchId" gorm:"column:bench_id;index;not null" example:"5d1c0a9e7b2f4c11a0e3d8f6"`
	Initiator  bool   `json:"initiator" example:"true"`
	Side       string `json:"side" example:"server"`
	Peer       string `json:"peer" example:"198.51.100.7"`
	State      string `json:"state" example:"done"`
	Best       string `json:"best" example:"reverse:tcpmux"`
	Report     string `json:"-" gorm:"type:text"`
	CreatedAt  int64  `json:"createdAt" gorm:"autoCreateTime:milli" example:"1763300000000"`
	FinishedAt int64  `json:"finishedAt" example:"1763300600000"`
}

// TunnelRelay is a relay this panel manages over its API with a tunnel-scoped token.
type TunnelRelay struct {
	Id    int    `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Name  string `json:"name" gorm:"not null" example:"uk-relay"`
	Url   string `json:"url" gorm:"not null" example:"https://relay.example.com:2053/secret/"`
	Token string `json:"-" gorm:"column:token"`
	// Version is the relay's product version as its last answer gave it; empty until it answers.
	Version   string `json:"version" example:"0.14.0"`
	CreatedAt int64  `json:"createdAt" gorm:"autoCreateTime:milli" example:"1763300000000"`
}

// NodeHealth is one five-minute look at a node: whether it answered, and its load then.
type NodeHealth struct {
	Id        int     `json:"-" gorm:"primaryKey;autoIncrement"`
	NodeId    int     `json:"-" gorm:"uniqueIndex:idx_node_health_slot"`
	At        int64   `json:"at" gorm:"uniqueIndex:idx_node_health_slot" example:"1700000000"`
	Up        bool    `json:"up" example:"true"`
	Cpu       float64 `json:"cpu" example:"12.5"`
	Mem       float64 `json:"mem" example:"40.1"`
	LatencyMs int     `json:"latencyMs" example:"42"`
}

// IngressListener shares one TCP port among services by the name each connection asks for.
type IngressListener struct {
	Id     int            `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Remark string         `json:"remark" example:"443 for everything"`
	Enable bool           `json:"enable" example:"true"`
	Listen string         `json:"listen" example:""`
	Port   int            `json:"port" gorm:"index" example:"443"`
	Routes []IngressRoute `json:"routes" gorm:"serializer:json"`
	// DefaultTarget takes what no route names; empty closes it.
	DefaultTarget        string `json:"defaultTarget" example:"127.0.0.1:8443"`
	DefaultProxyProtocol int    `json:"defaultProxyProtocol" example:"0"`
}

// IngressRoute sends the TLS names or HTTP hosts in Hosts to Target.
type IngressRoute struct {
	Remark        string   `json:"remark" example:"panel"`
	Hosts         []string `json:"hosts" example:"[\"panel.example.com\"]"`
	ALPN          []string `json:"alpn,omitempty" example:"[\"h2\"]"`
	Target        string   `json:"target" example:"127.0.0.1:2053"`
	ProxyProtocol int      `json:"proxyProtocol" example:"0"`
}

// SubAlias lets a subscription link another panel handed out reach the user it was
// imported as: an exact path, or "token:<name>" for a signed token naming that user.
type SubAlias struct {
	Id     int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Alias  string `json:"alias" gorm:"uniqueIndex;not null"`
	SubId  string `json:"subId" gorm:"index;not null"`
	Source string `json:"source"`
	// NotBefore refuses tokens made before the old panel revoked the user's links.
	NotBefore int64 `json:"notBefore"`
}

// LegacySubSecret verifies the subscription tokens an imported panel signed.
type LegacySubSecret struct {
	Id     int    `json:"id" gorm:"primaryKey;autoIncrement"`
	Source string `json:"source"`
	Secret string `json:"-" gorm:"uniqueIndex;not null"`
}

// Certificate is one certificate of the store, issued over ACME or uploaded, kept as PEM
// files under the panel's folder and copied to the nodes it names.
type Certificate struct {
	Id          int      `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Name        string   `json:"name" gorm:"uniqueIndex;not null" example:"example.com"`
	Domains     []string `json:"domains" gorm:"serializer:json" example:"[\"example.com\",\"*.example.com\"]"`
	Source      string   `json:"source" example:"acme"`
	Challenge   string   `json:"challenge" example:"dns-01"`
	Port        int      `json:"port" example:"0"`
	DNSProvider string   `json:"dnsProvider" example:"cloudflare"`
	DNSToken    string   `json:"-"`
	Email       string   `json:"email" example:""`
	Staging     bool     `json:"staging" example:"false"`
	AutoRenew   bool     `json:"autoRenew" example:"true"`
	NodeIds     []int    `json:"nodeIds" gorm:"serializer:json" example:"[2]"`
	AccountKey  string   `json:"-"`
	CertPEM     string   `json:"-"`
	KeyPEM      string   `json:"-"`
	Issuer      string   `json:"issuer" example:"R11"`
	NotBefore   int64    `json:"notBefore" example:"1763340000000"`
	NotAfter    int64    `json:"notAfter" example:"1771116000000"`
	Issuing     bool     `json:"issuing" example:"false"`
	LastRun     int64    `json:"lastRun" example:"1763340000000"`
	LastError   string   `json:"lastError" example:""`
	WarnedAt    int64    `json:"-"`
	CreatedAt   int64    `json:"createdAt" gorm:"autoCreateTime:milli" example:"1763340000000"`
}

// BackupTarget is where scheduled full backups go: this server, an S3 bucket or another
// server over SSH. Secrets are write-only and never leave the panel.
type BackupTarget struct {
	Id         int    `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Name       string `json:"name" example:"offsite"`
	Enable     bool   `json:"enable" example:"true"`
	Kind       string `json:"kind" example:"s3"`
	EveryHours int    `json:"everyHours" example:"24"`
	Keep       int    `json:"keep" example:"7"`
	Passphrase string `json:"-"`
	Dir        string `json:"dir" example:"/var/backups/manifold"`
	Endpoint   string `json:"endpoint" example:"https://s3.ir-thr-at1.arvanstorage.ir"`
	Region     string `json:"region" example:"us-east-1"`
	Bucket     string `json:"bucket" example:"manifold"`
	Prefix     string `json:"prefix" example:"fra-1"`
	AccessKey  string `json:"accessKey" example:"AKIA..."`
	SecretKey  string `json:"-"`
	Host       string `json:"host" example:"backup.example.com"`
	Port       int    `json:"port" example:"22"`
	User       string `json:"user" example:"backup"`
	Password   string `json:"-"`
	PrivateKey string `json:"-"`
	HostKey    string `json:"hostKey" example:"SHA256:..."`
	LastRun    int64  `json:"lastRun" example:"1700000000000"`
	LastFile   string `json:"lastFile" example:"manifold-backup-panel-20261117-030000.tar.gz.enc"`
	LastSize   int64  `json:"lastSize" example:"1048576"`
	LastError  string `json:"lastError" example:""`
}

// Webhook receives events: a signed HTTP POST, an ntfy topic, or a Bale bot message.
type Webhook struct {
	Id     int      `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Name   string   `json:"name" example:"mirza"`
	Enable bool     `json:"enable" example:"true"`
	Kind   string   `json:"kind" example:"http"`
	URL    string   `json:"url" example:"https://bot.example.com/manifold"`
	Secret string   `json:"-"`
	ChatId string   `json:"chatId" example:""`
	Events []string `json:"events" gorm:"serializer:json" example:"[\"user.limited\"]"`
	// UserId is the account the webhook belongs to; a reseller's hears only its own users.
	UserId    int   `json:"userId" gorm:"index" example:"1"`
	CreatedAt int64 `json:"createdAt" gorm:"autoCreateTime:milli" example:"1700000000000"`
}

// WebhookDelivery is one event owed to one webhook: the outbox row and its delivery log.
type WebhookDelivery struct {
	Id          int    `json:"id" gorm:"primaryKey;autoIncrement" example:"10"`
	WebhookId   int    `json:"webhookId" gorm:"index" example:"1"`
	EventId     string `json:"eventId" gorm:"index" example:"0f3c2a9b5d7e4f61"`
	Event       string `json:"event" example:"user.limited"`
	Payload     string `json:"payload"`
	Status      string `json:"status" gorm:"index" example:"pending"`
	Attempts    int    `json:"attempts" example:"0"`
	NextAt      int64  `json:"nextAt" gorm:"index" example:"1700000000000"`
	LastCode    int    `json:"lastCode" example:"200"`
	LastError   string `json:"lastError" example:""`
	CreatedAt   int64  `json:"createdAt" example:"1700000000000"`
	DeliveredAt int64  `json:"deliveredAt" example:"0"`
}
