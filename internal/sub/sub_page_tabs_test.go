package sub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

type pageFile struct {
	N     int    `json:"n"`
	Name  string `json:"name"`
	Title string `json:"title"`
	Flag  string `json:"flag"`
	Body  string `json:"body"`
}

type pageData struct {
	Tabs  []string `json:"tabs"`
	Files struct {
		WireGuard []pageFile `json:"wireguard"`
		OpenVPN   []pageFile `json:"openvpn"`
		Username  string     `json:"username"`
		Password  string     `json:"password"`
	} `json:"files"`
	Guide     map[string]map[string]map[string][]json.RawMessage `json:"guide"`
	AppSignIn string                                             `json:"appSignIn"`
	SubURL    string                                             `json:"subUrl"`
}

func readPageData(t *testing.T, router *gin.Engine, path string) pageData {
	t.Helper()
	oldDistFS := distFS
	distFS = testDistFS
	t.Cleanup(func() { distFS = oldDistFS })
	req := httptest.NewRequest(http.MethodGet, "http://vpn.example.com"+path, nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	body := rec.Body.String()
	_, after, ok := strings.Cut(body, "window.__SUB_PAGE_DATA__=")
	if !ok {
		t.Fatalf("page %d carries no data:\n%s", rec.Code, body)
	}
	raw, _, _ := strings.Cut(after, ";</script>")
	var data pageData
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatalf("page data: %v\n%s", err, raw)
	}
	return data
}

func names(files []pageFile) string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = fmt.Sprintf("%d:%s", f.N, f.Name)
	}
	return strings.Join(out, ",")
}

// The page has one tab per kind of config the account holds, each tab's files numbered as their
// download routes are, and the guide of those tabs alone.
func TestThePageGroupsTheAccountsConfigsByTabWithTheirFilesAndGuide(t *testing.T) {
	seedFilesAccount(t)
	router := newFilesRouter()
	data := readPageData(t, router, "/subs/"+filesSubID)
	if strings.Join(data.Tabs, ",") != "v2ray,wireguard,openvpn" {
		t.Fatalf("tabs = %v", data.Tabs)
	}
	if got := names(data.Files.WireGuard); got != "1:Netherlands.conf,2:Germany.conf" {
		t.Fatalf("WireGuard files = %s", got)
	}
	if !strings.HasPrefix(data.Files.WireGuard[0].Body, "[Interface]") || data.Files.WireGuard[0].Flag != "🇳🇱" {
		t.Fatalf("WireGuard file = %+v, want its config for the QR code and its flag", data.Files.WireGuard[0])
	}
	if got := names(data.Files.OpenVPN); got != "1:Netherlands.ovpn,2:Germany.ovpn,3:Germany-2.ovpn,4:Backup.ovpn" {
		t.Fatalf("OpenVPN files = %s", got)
	}
	if data.Files.OpenVPN[0].Body != "" {
		t.Fatalf("an OpenVPN profile is a download, not page data")
	}
	if data.Files.Username != filesUser || data.Files.Password != filesPass {
		t.Fatalf("login = %q/%q", data.Files.Username, data.Files.Password)
	}
	if len(data.Guide) != 3 || len(data.Guide["wireguard"]["android"]["fa"]) == 0 || len(data.Guide["openvpn"]["linux"]["en"]) == 0 {
		t.Fatalf("guide tabs = %d, want the three tabs in both languages", len(data.Guide))
	}
	if data.AppSignIn != "" {
		t.Fatalf("app sign-in offered while app access is off")
	}
}

// With app access on, the DT Connect tab signs in with this link, and an account given a browser
// inbound also gets the extension's tab.
func TestThePageOffersTheAppAndTheExtensionOnlyWhenTheAccountHasThem(t *testing.T) {
	seedFilesAccount(t)
	db := database.GetDB()
	if err := db.Create(&model.Setting{Key: "appEnable", Value: "true"}).Error; err != nil {
		t.Fatal(err)
	}
	router := newFilesRouter()
	data := readPageData(t, router, "/subs/"+filesSubID)
	if strings.Join(data.Tabs, ",") != "v2ray,wireguard,openvpn,app" {
		t.Fatalf("tabs = %v", data.Tabs)
	}
	sub := data.SubURL
	if !strings.HasSuffix(sub, "/subs/"+filesSubID) {
		t.Fatalf("subUrl = %q", sub)
	}
	if want := "dtconnect://login?sub=" + url.QueryEscape(sub) + "&user=" + filesUser; data.AppSignIn != want {
		t.Fatalf("sign-in = %q, want %q", data.AppSignIn, want)
	}

	var record model.ClientRecord
	if err := db.Where("email = ?", filesUser).First(&record).Error; err != nil {
		t.Fatal(err)
	}
	browser := &model.Inbound{
		UserId: 1, Tag: "browser", Remark: "Browser", Enable: true, Port: 8444, Protocol: model.Browser,
		Settings: fmt.Sprintf(`{"clients":[{"email":%q,"subId":%q,"enable":true,"password":"p"}]}`, filesUser, filesSubID),
	}
	if err := db.Create(browser).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ClientInbound{ClientId: record.Id, InboundId: browser.Id}).Error; err != nil {
		t.Fatal(err)
	}
	if tabs := readPageData(t, router, "/subs/"+filesSubID).Tabs; strings.Join(tabs, ",") != "v2ray,wireguard,openvpn,app,browser" {
		t.Fatalf("tabs with a browser inbound = %v", tabs)
	}
}

// Guide videos come from the subscription server, so they play with the VPN off: only to a real
// subscription, as their own type, and with ranges for seeking.
func TestGuideMediaIsServedToASubscriptionWithRanges(t *testing.T) {
	seedFilesAccount(t)
	router := newFilesRouter()
	svc := &service.SubGuideService{}
	video := append([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'}, bytes.Repeat([]byte("v"), 500)...)
	media, err := svc.SaveMedia(bytes.NewReader(video), "help.mp4", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "http://vpn.example.com/subs/"+filesSubID+"/guide/"+media.Name, nil)
	req.Header.Set("Range", "bytes=0-11")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || !bytes.Equal(rec.Body.Bytes(), video[:12]) || rec.Header().Get("Content-Type") != "video/mp4" {
		t.Fatalf("range = %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "max-age") {
		t.Fatalf("Cache-Control = %q: a video is fetched again for every seek", cc)
	}
	for _, path := range []string{"/subs/unknown/guide/" + media.Name, "/subs/" + filesSubID + "/guide/..%2f..%2fx-ui.db", "/subs/" + filesSubID + "/guide/" + strings.Repeat("0", 32) + ".mp4"} {
		rec := getFiles(t, router, path, "")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s = %d, want 404", path, rec.Code)
		}
	}
}

// ?format=info answers the app's sign-in without configs: the WireGuard files the page shows carry
// private keys and must stay out of it.
func TestTheInfoAnswerCarriesNoFilesOrGuide(t *testing.T) {
	seedFilesAccount(t)
	body := getFiles(t, newFilesRouter(), "/subs/"+filesSubID+"?format=info", "").Body.String()
	for _, leak := range []string{"PrivateKey", `"files"`, `"guide"`} {
		if strings.Contains(body, leak) {
			t.Fatalf("info answer carries %s:\n%s", leak, body)
		}
	}
	if !strings.Contains(body, filesUser) {
		t.Fatalf("info answer lost the account: %s", body)
	}
}
