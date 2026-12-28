package sub

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/subguide"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// PageFile is one file of a tab, numbered as its download route is; Body is set only for a
// WireGuard config, which the page shows as a QR code.
type PageFile struct {
	N      int    `json:"n"`
	Name   string `json:"name"`
	Title  string `json:"title"`
	Flag   string `json:"flag,omitempty"`
	City   string `json:"city,omitempty"`
	Detail string `json:"detail,omitempty"`
	Body   string `json:"body,omitempty"`
}

// PageFiles are the files of a page's WireGuard and OpenVPN tabs and the login OpenVPN asks for.
type PageFiles struct {
	WireGuard []PageFile `json:"wireguard"`
	OpenVPN   []PageFile `json:"openvpn"`
	Username  string     `json:"username,omitempty"`
	Password  string     `json:"password,omitempty"`
}

var tabOfScheme = map[string]string{
	"wireguard": subguide.TabWireGuard, "wg": subguide.TabWireGuard, "awg": subguide.TabWireGuard, "vpn": subguide.TabWireGuard,
	"openvpn": subguide.TabOpenVPN, "l2tp": subguide.TabL2TP,
}

// pageTabs are the tabs of the kinds of config the account holds, in the page's order.
func pageTabs(links []string, app, browser bool) []string {
	has := map[string]bool{subguide.TabApp: app, subguide.TabBrowser: app && browser}
	for _, link := range links {
		scheme, _, ok := strings.Cut(strings.TrimSpace(link), "://")
		if !ok {
			continue
		}
		if tab, tunnel := tabOfScheme[strings.ToLower(scheme)]; tunnel {
			has[tab] = true
		} else if strings.ToLower(scheme) != "browser" {
			has[subguide.TabV2Ray] = true
		}
	}
	var tabs []string
	for _, tab := range subguide.Tabs {
		if has[tab] {
			tabs = append(tabs, tab)
		}
	}
	return tabs
}

func pageFilesOf(set subFileSet, withBody bool) []PageFile {
	out := make([]PageFile, 0, len(set.Files))
	for _, f := range set.Files {
		file := PageFile{N: f.N, Name: f.Name, Title: f.Title, Flag: f.Flag, City: f.City, Detail: f.Detail}
		if withBody {
			file.Body = f.Body
		}
		out = append(out, file)
	}
	return out
}

// addPageTabs gives the page its tabs, each tab's files, the guide of those tabs and the app's
// sign-in link.
func (a *SUBController) addPageTabs(c *gin.Context, subReq *SubService, page *PageData) {
	app, _ := a.settingService.GetAppEnable()
	browser := false
	if app {
		inbounds, _ := subReq.getInboundsBySubId(page.SId)
		for _, inbound := range inbounds {
			browser = browser || (inbound.Protocol == model.Browser && inbound.Enable)
		}
	}
	page.Tabs = pageTabs(page.Result, app, browser)
	page.Guide = (&service.SubGuideService{}).ForPage(page.Tabs)
	if app && page.SubUrl != "" {
		if emails := dedupeEmails(page.Emails); len(emails) > 0 {
			page.AppSignIn = appSignInLink(page.SubUrl, emails[0])
		}
	}
	page.Files = PageFiles{WireGuard: []PageFile{}, OpenVPN: []PageFile{}}
	for _, tab := range page.Tabs {
		if tab != subguide.TabWireGuard && tab != subguide.TabOpenVPN {
			continue
		}
		sources, emails, found, err := subReq.subEntrySources(c.Param("subid"))
		if err != nil || !found {
			return
		}
		wg := subReq.filesOf(sources, emails, wireguardFiles)
		ovpn := subReq.filesOf(sources, emails, openvpnFiles)
		page.Files.WireGuard = pageFilesOf(wg, true)
		page.Files.OpenVPN = pageFilesOf(ovpn, false)
		page.Files.Username, page.Files.Password = ovpn.Username, ovpn.Password
		return
	}
}

// appSignInLink is the DT Connect sign-in link the app's scanner, a tap and a paste all read.
func appSignInLink(subURL, username string) string {
	escape := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	return "dtconnect://login?sub=" + escape(subURL) + "&user=" + escape(username)
}

// guideMedia serves the guide's videos and pictures to a subscription's page.
func (a *SUBController) guideMedia(c *gin.Context) {
	var count int64
	if err := database.GetDB().Model(&model.ClientRecord{}).Where("sub_id = ?", c.Param("subid")).Count(&count).Error; err != nil || count == 0 {
		c.Status(http.StatusNotFound)
		return
	}
	(&service.SubGuideService{}).ServeMedia(c.Writer, c.Request, c.Param("file"))
}
