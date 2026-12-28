package sub

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// noticePort is where the notice entries start, one port each in case an app merges equal
// servers; ports this low are closed on every device, while 1080 can be an app's own proxy.
const noticePort = 1

// bodyOption adjusts the request a subscription body is rendered for.
type bodyOption func(*SubService)

// proxiesOnly leaves the WireGuard entries out as well as the OpenVPN and L2TP ones.
func proxiesOnly(s *SubService) { s.proxiesOnly = true }

// forPanel serves a panel that turns the entries into outbounds: a notice would become one.
func forPanel(s *SubService) { s.forPanel = true }

// bodyOptions decides what an app's body carries. The agent cannot be asked whether it is a proxy
// app (v2rayN sends a random word), so the body is for proxy apps unless the agent is a known other.
func (a *SUBController) bodyOptions(c *gin.Context) []bodyOption {
	agent := c.GetHeader("User-Agent")
	switch {
	case agent == service.OutboundSubscriptionUserAgent:
		return []bodyOption{forPanel}
	case a.wireguardUserAgent != nil && a.wireguardUserAgent.MatchString(agent):
		return nil
	default:
		return []bodyOption{proxiesOnly}
	}
}

// leavesOut reports a protocol the requested body does not carry; pages and the panel's own
// windows carry every one.
func (s *SubService) leavesOut(protocol model.Protocol) bool {
	if !s.subscriptionBody {
		return false
	}
	switch protocol {
	case model.OpenVPN, model.L2TP, model.Browser:
		return true
	case model.WireGuard, model.AmneziaWG:
		return s.proxiesOnly
	default:
		return false
	}
}

var tunnelLinkProtocols = map[string]model.Protocol{
	"wireguard": model.WireGuard, "wg": model.WireGuard, "awg": model.AmneziaWG, "vpn": model.AmneziaWG,
	"openvpn": model.OpenVPN, "l2tp": model.L2TP,
}

// linkProtocol is the protocol of an external link, which only its scheme describes.
func linkProtocol(link string) model.Protocol {
	scheme, _, _ := strings.Cut(strings.TrimSpace(link), "://")
	return tunnelLinkProtocols[strings.ToLower(scheme)]
}

// leavesOutLink is leavesOut for an external link.
func (s *SubService) leavesOutLink(link string) bool {
	return s.leavesOut(linkProtocol(link))
}

// leftOutTunnel records that the account has an entry of this protocol the body does not carry.
func (s *SubService) leftOutTunnel(protocol model.Protocol) {
	s.tunnelsLeftOut = !s.forPanel
	if s.tunnelsLeftOut && !slices.Contains(s.leftOutProtocols, protocol) {
		s.leftOutProtocols = append(s.leftOutProtocols, protocol)
	}
}

// noticeProtocolNames are the left-out protocols a customer can be told about, in this order.
var noticeProtocolNames = []struct {
	protocol model.Protocol
	name     string
}{
	{model.WireGuard, "WireGuard"}, {model.AmneziaWG, "AmneziaWG"}, {model.OpenVPN, "OpenVPN"}, {model.L2TP, "L2TP"},
}

// noticeProtocols joins the left-out protocols the Persian way: "A، B و C".
func (s *SubService) noticeProtocols() string {
	var names []string
	for _, p := range noticeProtocolNames {
		if slices.Contains(s.leftOutProtocols, p.protocol) {
			names = append(names, p.name)
		}
	}
	switch len(names) {
	case 0:
		return "VPN"
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], "، ") + " و " + names[len(names)-1]
}

var repeatedSpaces = regexp.MustCompile(`[ \t]{2,}`)

// noticeLines name the entries of a body whose account has configs, but none for a proxy app:
// apps report an empty list as a failed update and go on showing the entries they had. Apps cut
// a long name, so each line of the template is an entry of its own.
func (s *SubService) noticeLines(subId string, emails []string, traffic xray.ClientTraffic) []string {
	if lines := s.expandNotice(s.subVpnOnlyTemplate, subId, emails, traffic); len(lines) > 0 {
		return lines
	}
	return s.expandNotice(service.DefaultSubVpnOnlyTemplate, subId, emails, traffic)
}

func (s *SubService) expandNotice(template, subId string, emails []string, traffic xray.ClientTraffic) []string {
	ctx := remarkContext{client: model.Client{SubID: subId}}
	if len(emails) > 0 {
		ctx.client.Email = emails[0]
	}
	unlimited := ""
	if traffic.Total <= 0 {
		unlimited = "نامحدود"
	}
	template = strings.NewReplacer("{{PROTOCOLS}}", s.noticeProtocols(), "{{UNLIMITED}}", unlimited).Replace(template)
	var lines []string
	for _, line := range strings.Split(template, "\n") {
		line = rtlEmbedded(strings.TrimSpace(repeatedSpaces.ReplaceAllString(expandRemarkVars(line, ctx), " ")))
		if line != "" && !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	return lines
}

// rtlEmbedded wraps a line that starts in Persian in an RTL embedding: Flutter apps such as
// Hiddify lay a name out in the UI's direction, which in English moves the English words first.
func rtlEmbedded(line string) string {
	for _, r := range line {
		switch {
		case unicode.In(r, unicode.Arabic, unicode.Hebrew):
			return "\u202b" + line + "\u202c"
		case unicode.IsLetter(r):
			return line
		}
	}
	return line
}

// placeholderLink is an entry that leads nowhere and is only there for its name.
func placeholderLink(port int, remark string) string {
	return fmt.Sprintf("socks://127.0.0.1:%d#%s", port, strings.ReplaceAll(url.QueryEscape(remark), "+", "%20"))
}

func placeholderProxy(port int, remark string) map[string]any {
	return map[string]any{"name": remark, "type": "socks5", "server": "127.0.0.1", "port": port}
}

// nameSet holds the entry names a body left out and nothing left in it defines.
type nameSet map[string]struct{}

func (n nameSet) has(v any) bool {
	name, _ := v.(string)
	_, ok := n[strings.TrimSpace(name)]
	return ok
}

// without returns refs less the names left out, or fallback when nothing else was there.
func (n nameSet) without(refs any, fallback string) (any, bool) {
	list, ok := asAnySlice(refs)
	if !ok || !slices.ContainsFunc(list, n.has) {
		return nil, false
	}
	kept := make([]any, 0, len(list))
	for _, ref := range list {
		if !n.has(ref) {
			kept = append(kept, ref)
		}
	}
	if len(kept) == 0 {
		kept = append(kept, fallback)
	}
	return kept, true
}

// forgetInClash takes names out of an admin's groups, rules and providers: Mihomo refuses a
// whole profile over one name nobody defines.
func (n nameSet) forgetInClash(config map[string]any) {
	if len(n) == 0 {
		return
	}
	groups, _ := asAnySlice(config["proxy-groups"])
	selector := "DIRECT"
	if slices.ContainsFunc(groups, func(g any) bool { return clashProxyGroupName(g) == "PROXY" }) {
		selector = "PROXY"
	}
	for i, value := range groups {
		group, ok := value.(map[string]any)
		if !ok {
			continue
		}
		fallback := selector
		if clashProxyGroupName(group) == selector {
			fallback = "DIRECT"
		}
		if kept, changed := n.without(group["proxies"], fallback); changed {
			groups[i] = withKey(group, "proxies", kept)
		}
	}
	if len(groups) > 0 {
		config["proxy-groups"] = groups
	}
	if rules, ok := asAnySlice(config["rules"]); ok {
		pruned := slices.Clone(rules)
		for i, value := range pruned {
			rule, _ := value.(string)
			if parts, at := clashRuleTarget(rule); at > 0 && n.has(parts[at]) {
				parts[at] = selector
				pruned[i] = strings.Join(parts, ",")
			}
		}
		config["rules"] = pruned
	}
	if providers, ok := config["rule-providers"].(map[string]any); ok {
		pruned := make(map[string]any, len(providers))
		for name, value := range providers {
			if provider, ok := value.(map[string]any); ok && n.has(provider["proxy"]) {
				value = withKey(provider, "proxy", selector)
			}
			pruned[name] = value
		}
		config["rule-providers"] = pruned
	}
}

// withKey copies m with one key replaced: remote routing documents are cached and shared.
func withKey(m map[string]any, key string, value any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	out[key] = value
	return out
}

// clashRuleTarget splits a rule and finds its target, which option flags may follow; 0 for none.
func clashRuleTarget(rule string) ([]string, int) {
	parts := strings.Split(rule, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	at := len(parts) - 1
	for at >= 1 && (strings.EqualFold(parts[at], "no-resolve") || strings.EqualFold(parts[at], "src")) {
		at--
	}
	return parts, at
}

// forgetInSingbox does the same for an operator's sing-box base profile, freshly parsed per request.
func (n nameSet) forgetInSingbox(profile map[string]any) {
	if len(n) == 0 {
		return
	}
	outbounds, _ := profile["outbounds"].([]any)
	for _, value := range outbounds {
		out, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if kept, changed := n.without(out["outbounds"], "proxy"); changed {
			out["outbounds"] = kept
		}
		if n.has(out["default"]) {
			delete(out, "default")
		}
	}
	n.forgetSingboxRefs(profile)
}

// forgetSingboxRefs walks the profile for the keys that name one outbound.
func (n nameSet) forgetSingboxRefs(value any) {
	switch node := value.(type) {
	case []any:
		for _, item := range node {
			n.forgetSingboxRefs(item)
		}
	case map[string]any:
		for key, item := range node {
			switch key {
			case "outbound", "final", "detour", "download_detour":
				if n.has(item) {
					node[key] = "proxy"
				}
			default:
				n.forgetSingboxRefs(item)
			}
		}
	}
}
