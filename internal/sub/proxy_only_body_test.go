package sub

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/goccy/go-yaml"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

const chromeAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

func newBodyRouter(options ...SUBControllerOption) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	base := []SUBControllerOption{
		WithSUBEncryption(false), WithSUBJsonEnabled(true), WithSUBClashEnabled(true),
		WithSUBClashAutoDetect(true), WithSUBJsonAlwaysArray(true), WithSUBSingbox(true, "/singbox/", true, "", ""),
	}
	NewSUBController(router.Group("/"), append(base, options...)...)
	return router
}

func fetchBody(t *testing.T, router *gin.Engine, path, agent string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://vpn.example.com"+path, nil)
	req.Header.Set("User-Agent", agent)
	req.Header.Set("Accept", "*/*")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// carriesWireGuard looks for an entry of its own kind in each format: a link scheme, a
// Clash type, a sing-box endpoint, an Xray outbound, or the name of a WireGuard inbound.
func carriesWireGuard(body string) bool {
	lower := strings.ToLower(body)
	for _, trace := range []string{"wireguard", "privatekey", "private-key", "private_key", "de wg", "nl wg", "openvpn"} {
		if strings.Contains(lower, trace) {
			return true
		}
	}
	return false
}

// v2rayN sends a made-up word as its agent and others let the user type one, so no list of
// names can tell a proxy app: whatever asks for the body gets the proxies alone.
func TestEveryAppFetchLeavesWireGuardOutOfEveryFormat(t *testing.T) {
	seedFilesAccount(t)
	router := newBodyRouter()
	agents := []string{
		"v2rayNG/1.10.32", "v2rayN/7.16.4", "Qwertyuio/3.14.15", "NekoBox/Android/1.4.2 (Prefer ClashMeta Format)",
		"HiddifyNext/4.0.5 (android) like ClashMeta v2ray sing-box", "Shadowrocket/2701 CFNetwork/1410.0.3 Darwin/22.6.0",
		"Streisand/1.6.52", "V2Box/9.7", "FoXray/1", "Happ/3.18.3", "INCY/2.1", "SFA/1.12.12 (sing-box 1.12.12)",
		"clash-verge/v2.4.2", "FlClash/v0.8.90", "curl/8.5.0", chromeAgent, "",
	}
	for _, path := range []string{"/sub/", "/json/", "/clash/", "/mihomo/", "/singbox/"} {
		for _, suffix := range []string{"", "?view=raw"} {
			for _, agent := range agents {
				rec := fetchBody(t, router, path+filesSubID+suffix, agent)
				if rec.Code != http.StatusOK {
					t.Fatalf("%s%s for %q: status %d", path, suffix, agent, rec.Code)
				}
				body := rec.Body.String()
				if !strings.Contains(body, "vless") {
					t.Fatalf("%s%s for %q lost the proxy:\n%s", path, suffix, agent, body)
				}
				if carriesWireGuard(body) {
					t.Fatalf("%s%s for %q still carries WireGuard:\n%s", path, suffix, agent, body)
				}
			}
		}
	}
}

// The page is where a customer takes the WireGuard and OpenVPN files from; a rule that
// looked at the agent alone would empty it for a phone's browser.
func TestTheBrowserPageKeepsEveryEntry(t *testing.T) {
	seedFilesAccount(t)
	oldDistFS := distFS
	distFS = testDistFS
	t.Cleanup(func() { distFS = oldDistFS })
	req := httptest.NewRequest(http.MethodGet, "http://vpn.example.com/sub/"+filesSubID, nil)
	req.Header.Set("User-Agent", chromeAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	rec := httptest.NewRecorder()
	newBodyRouter().ServeHTTP(rec, req)
	for scheme, want := range map[string]int{`"wireguard://`: 2, `"openvpn://`: 4, `"vless://`: 1} {
		// Each link stands in the page's data twice: the plain list and the config cards.
		if got := strings.Count(rec.Body.String(), scheme); got < want {
			t.Fatalf("page has %d of %s, want at least %d", got, scheme, want)
		}
	}
}

func TestTheAdminsPatternKeepsWireGuardForTheAppsItNames(t *testing.T) {
	seedFilesAccount(t)
	router := newBodyRouter(WithSUBWireguardUserAgentRegex(`(?i)nekobox|^SF[AI]/`))
	for agent, want := range map[string]bool{"NekoBox/Android/1.4.2": true, "SFA/1.12.12": true, "v2rayNG/1.10.32": false} {
		for _, path := range []string{"/sub/", "/json/", "/clash/", "/singbox/"} {
			body := fetchBody(t, router, path+filesSubID, agent).Body.String()
			if got := strings.Contains(strings.ToLower(body), "wireguard"); got != want {
				t.Fatalf("%s for %q: WireGuard = %v, want %v:\n%s", path, agent, got, want, body)
			}
			if strings.Contains(body, "openvpn") {
				t.Fatalf("%s for %q carries an OpenVPN profile no proxy app reads", path, agent)
			}
		}
	}
}

// Another Manifold panel builds its outbounds from this body, WireGuard ones included; without
// them its routing would lose the outbounds it already uses.
func TestAnotherPanelsOutboundFetchKeepsWireGuard(t *testing.T) {
	seedFilesAccount(t)
	body := fetchBody(t, newBodyRouter(), "/sub/"+filesSubID, service.OutboundSubscriptionUserAgent).Body.String()
	if got := strings.Count(body, "wireguard://"); got != 2 {
		t.Fatalf("outbound fetch got %d WireGuard links, want 2:\n%s", got, body)
	}
}

// Usage is written on the first entry rendered. An OpenVPN inbound with a host of its own used to
// take it into a link the body then dropped, so the customer's app showed no usage.
func TestUsageStaysOnTheFirstEntryThatIsLeft(t *testing.T) {
	seedFilesAccount(t)
	db := database.GetDB()
	db.Model(&model.Inbound{}).Where("tag IN ?", []string{"wg-de", "ovpn-de-1"}).Update("sub_sort_index", -5)
	db.Model(&model.ClientRecord{}).Where("email = ?", filesUser).Update("total_gb", int64(50)<<30)
	for _, tag := range []string{"wg-de", "ovpn-de-1"} {
		seedHost(t, &model.Host{InboundId: inboundID(t, tag), Remark: tag + "-host", Address: "host.example.com", Port: 4443})
	}

	router := newBodyRouter(WithSUBRemarkTemplate("{{INBOUND}}|{{TRAFFIC_LEFT}}"))
	for _, path := range []string{"/sub/", "/json/", "/clash/", "/singbox/"} {
		body, err := url.QueryUnescape(fetchBody(t, router, path+filesSubID, "v2rayNG/1.10.32").Body.String())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(body, "50.00GB") {
			t.Fatalf("%s: the first entry lost the usage:\n%s", path, body)
		}
	}
}

func inboundID(t *testing.T, tag string) int {
	t.Helper()
	var inbound model.Inbound
	if err := database.GetDB().Where("tag = ?", tag).First(&inbound).Error; err != nil {
		t.Fatalf("inbound %s: %v", tag, err)
	}
	return inbound.Id
}

func keepOnly(t *testing.T, protocols ...model.Protocol) {
	t.Helper()
	if err := database.GetDB().Model(&model.Inbound{}).Where("protocol NOT IN ?", protocols).Update("enable", false).Error; err != nil {
		t.Fatal(err)
	}
}

// v2rayNG, v2rayN and NekoBox report a failed update for an empty list and keep the old entries,
// so a plan without proxies answers with one entry that says where its configs are.
func TestAPlanWithoutProxiesAnswersWithANoticeInEveryFormat(t *testing.T) {
	for _, tc := range []struct {
		name      string
		protocols []model.Protocol
	}{
		{"WireGuard only", []model.Protocol{model.WireGuard}},
		{"OpenVPN only", []model.Protocol{model.OpenVPN}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seedFilesAccount(t)
			keepOnly(t, tc.protocols...)
			router := newBodyRouter()
			notice := service.DefaultSubVpnOnlyTemplate

			raw := fetchBody(t, router, "/sub/"+filesSubID, "v2rayNG/1.10.32")
			u, err := url.Parse(strings.TrimSpace(raw.Body.String()))
			if err != nil || u.Scheme != "socks" || u.Fragment != notice {
				t.Fatalf("raw body = %q, want one socks entry named %q", raw.Body.String(), notice)
			}
			if port := u.Port(); port == "" || port == "1080" {
				t.Fatalf("notice port = %q: 1080 is an app's own local proxy", port)
			}
			if !strings.Contains(raw.Header().Get("Subscription-Userinfo"), "upload=") {
				t.Fatalf("userinfo header = %q", raw.Header().Get("Subscription-Userinfo"))
			}

			var docs []struct{ Remarks string }
			if err := json.Unmarshal(fetchBody(t, router, "/json/"+filesSubID, "Streisand").Body.Bytes(), &docs); err != nil {
				t.Fatal(err)
			}
			if len(docs) != 1 || docs[0].Remarks != notice {
				t.Fatalf("JSON body = %+v, want the notice alone", docs)
			}

			for _, path := range []string{"/sub/", "/clash/", "/mihomo/", "/clash-legacy/"} {
				var profile struct {
					Proxies []struct{ Name string }
					Groups  []struct{ Proxies []string } `yaml:"proxy-groups"`
				}
				rec := fetchBody(t, router, path+filesSubID, "clash-verge/v2.4.2")
				if err := yaml.Unmarshal(rec.Body.Bytes(), &profile); err != nil {
					t.Fatalf("%s: %v\n%s", path, err, rec.Body.String())
				}
				if len(profile.Proxies) != 1 || profile.Proxies[0].Name != notice || len(profile.Groups) != 1 || profile.Groups[0].Proxies[0] != notice {
					t.Fatalf("%s = %+v, want the notice as the one proxy a person can see", path, profile)
				}
			}

			var singbox struct{ Outbounds []struct{ Type, Tag string } }
			if err := json.Unmarshal(fetchBody(t, router, "/singbox/"+filesSubID, "SFA/1.12.12").Body.Bytes(), &singbox); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, out := range singbox.Outbounds {
				found = found || (out.Type == "socks" && out.Tag == notice)
			}
			if !found {
				t.Fatalf("sing-box outbounds = %+v, want the notice", singbox.Outbounds)
			}
		})
	}
}

func TestTheNoticeSaysWhatTheAdminWrote(t *testing.T) {
	seedFilesAccount(t)
	keepOnly(t, model.WireGuard)
	if err := database.GetDB().Create(&model.Setting{Key: "subVpnOnlyTemplate", Value: "{{EMAIL}}: open the link"}).Error; err != nil {
		t.Fatal(err)
	}
	body, _ := url.QueryUnescape(fetchBody(t, newBodyRouter(), "/sub/"+filesSubID, "v2rayNG/1.10.32").Body.String())
	if want := "#" + filesUser + ": open the link"; !strings.Contains(body, want) {
		t.Fatalf("notice = %q, want %q in it", body, want)
	}
}

// A client-side balancer pinged a member that is not in the document any more.
func TestABalancerLosesItsWireGuardMembers(t *testing.T) {
	ids := seedFilesAccount(t)
	seedSubBalancer(t, &model.SubBalancer{Remark: "all", Strategy: "random", InboundIds: []int{ids["vless"], ids["wg-de"]}, SortOrder: 1, Enabled: true})
	seedSubBalancer(t, &model.SubBalancer{Remark: "wg-only", Strategy: "random", InboundIds: []int{ids["wg-de"], ids["wg-nl"]}, SortOrder: 2, Enabled: true})
	body := fetchBody(t, newBodyRouter(), "/json/"+filesSubID, "v2rayNG/1.10.32").Body.String()
	docs := parseSubJsonDocs(t, body)
	if findDocByRemarks(docs, "wg-only") != nil {
		t.Fatalf("a balancer without a member left is still there:\n%s", body)
	}
	all := findDocByRemarks(docs, "all")
	if all == nil {
		t.Fatalf("the mixed balancer is gone:\n%s", body)
	}
	for _, tag := range docOutboundTags(all) {
		if strings.Contains(tag, "wireguard") {
			t.Fatalf("balancer tags = %v", docOutboundTags(all))
		}
	}
}

// Mihomo and sing-box refuse a whole profile over one name nobody defines, so an admin's own
// groups and rules may not go on naming an entry this body leaves out.
func TestAnAdminsGroupsAndRulesForgetTheEntriesLeftOut(t *testing.T) {
	seedFilesAccount(t)
	name := "DE WG"
	rules := `
proxy-groups:
  - name: PROXY
    type: select
    proxies: ["` + name + `", "vless", "Gaming"]
  - name: Gaming
    type: fallback
    proxies: ["` + name + `"]
rules:
  - DOMAIN-SUFFIX,game.example,` + name + `
  - GEOIP,PRIVATE,DIRECT,no-resolve
  - MATCH,PROXY
`
	base := `{"outbounds":[{"type":"selector","tag":"Gaming","outbounds":["` + name + `"],"default":"` + name + `"},{"type":"direct","tag":"direct"}],
	 "route":{"rules":[{"domain_suffix":["game.example"],"outbound":"` + name + `"}],"final":"proxy"}}`
	router := newBodyRouter(
		WithSUBRemarkTemplate("{{INBOUND}}"), WithSUBClashEnableRouting(true), WithSUBClashRules(rules),
		WithSUBSingbox(true, "/singbox/", true, "", base),
	)

	body := fetchBody(t, router, "/clash/"+filesSubID, "clash-verge/v2.4.2").Body.String()
	var profile map[string]any
	if err := yaml.Unmarshal([]byte(body), &profile); err != nil {
		t.Fatal(err)
	}
	if err := validateClashRouteGraph(profile); err != nil {
		t.Fatalf("the profile names what it does not define: %v\n%s", err, body)
	}
	if !strings.Contains(body, "DOMAIN-SUFFIX,game.example,PROXY") || !strings.Contains(body, "GEOIP,PRIVATE,DIRECT,no-resolve") {
		t.Fatalf("rules = \n%s", body)
	}

	text := fetchBody(t, router, "/singbox/"+filesSubID, "SFA/1.12.12").Body.String()
	var singbox struct {
		Outbounds []struct {
			Tag       string
			Default   string
			Outbounds []string
		}
		Route struct{ Rules []struct{ Outbound string } }
	}
	if err := json.Unmarshal([]byte(text), &singbox); err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, out := range singbox.Outbounds {
		known[out.Tag] = true
	}
	for _, out := range singbox.Outbounds {
		for _, ref := range append(out.Outbounds, out.Default) {
			if ref != "" && !known[ref] {
				t.Fatalf("outbound %q names %q, which nothing defines:\n%s", out.Tag, ref, text)
			}
		}
		if out.Tag == "Gaming" && len(out.Outbounds) == 0 {
			t.Fatalf("an empty group stops sing-box:\n%s", text)
		}
	}
	if got := singbox.Route.Rules[0].Outbound; got != "proxy" {
		t.Fatalf("rule outbound = %q, want proxy", got)
	}
}

// An external link is typed in or fetched, not rendered, so the inbound's protocol says nothing.
func TestExternalTunnelLinksStayOutOfAnAppsBody(t *testing.T) {
	seedSubDB(t)
	seedSubInbound(t, "ext", "vl", 4510, 1, `{"network":"tcp","security":"none"}`)
	var client model.ClientRecord
	database.GetDB().Where("sub_id = ?", "ext").First(&client)
	for i, link := range []string{
		"WireGuard://cHJpdmF0ZQ@198.51.100.7:51820?publickey=cHVibGlj&address=10.9.0.2/32#outside-tunnel",
		"wg://cHJpdmF0ZQ@198.51.100.8:51820?publickey=cHVibGlj&address=10.9.0.3/32#outside-tunnel",
		"vpn://AAAA#outside-tunnel",
		"trojan://secret@198.51.100.9:443?security=tls&sni=t.example#outside-proxy",
	} {
		row := model.ClientExternalLink{ClientId: client.Id, Kind: model.ExternalLinkKindLink, Value: link, SortIndex: i}
		if err := database.GetDB().Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	router := newBodyRouter()
	for _, path := range []string{"/sub/", "/json/", "/clash/", "/singbox/"} {
		body := fetchBody(t, router, path+"ext", "v2rayNG/1.10.32").Body.String()
		if strings.Contains(body, "outside-tunnel") || !strings.Contains(body, "outside-proxy") {
			t.Fatalf("%s = \n%s", path, body)
		}
	}
	links, err := NewLinkProvider().SubLinksForSubId("vpn.example.com", "ext")
	if err != nil || len(links) != 5 {
		t.Fatalf("the panel's own view has %d links (%v), want all 5", len(links), err)
	}
}

// With the usage entry on, the notice comes after it: the account's usage is still worth showing.
func TestTheNoticeStandsBesideTheUsageEntry(t *testing.T) {
	seedFilesAccount(t)
	keepOnly(t, model.WireGuard)
	if err := database.GetDB().Create(&model.Setting{Key: "subInfoNodeEnable", Value: "true"}).Error; err != nil {
		t.Fatal(err)
	}
	rec := fetchBody(t, newBodyRouter(WithSUBEncryption(true), WithSUBRemarkTemplate("usage of {{EMAIL}}")), "/sub/"+filesSubID, "v2rayNG/1.10.32")
	decoded, err := base64.StdEncoding.DecodeString(rec.Body.String())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(decoded)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], fmt.Sprintf("#usage%%20of%%20%s", filesUser)) || !strings.HasPrefix(lines[1], "socks://127.0.0.1:1#") {
		t.Fatalf("body = %q, want the usage entry, then the notice", lines)
	}
}
