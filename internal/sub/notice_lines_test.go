package sub

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

func rtl(line string) string { return "\u202b" + line + "\u202c" }

// rawNoticeNames reads the names of a raw body's placeholder entries, in order.
func rawNoticeNames(t *testing.T, body string) []string {
	t.Helper()
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
		u, err := url.Parse(line)
		if err != nil || u.Scheme != "socks" || u.Hostname() != "127.0.0.1" {
			t.Fatalf("entry %q is not a placeholder", line)
		}
		if u.Port() == "1080" {
			t.Fatalf("notice entry on 1080, an app's own local proxy")
		}
		names = append(names, u.Fragment)
	}
	return names
}

func setQuota(t *testing.T, email string, totalBytes int64) {
	t.Helper()
	db := database.GetDB()
	if err := db.Model(&model.ClientRecord{}).Where("email = ?", email).Update("total_gb", totalBytes).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&xray.ClientTraffic{Email: email, Enable: true, Total: totalBytes}).Error; err != nil {
		t.Fatal(err)
	}
}

// A proxy app cannot run WireGuard or OpenVPN. Its list tells the customer so in Persian, one short
// entry per line since apps cut long names, naming only the account's protocols and saying
// "unlimited" only for an account without a quota; RTL embedding keeps an English-UI app from
// reordering the words.
func TestTheNoticeNamesTheAccountsProtocolsAndSaysUnlimitedOnlyWhenItIs(t *testing.T) {
	tail := []string{
		rtl("❌ این برنامه از آن\u200cها پشتیبانی نمی\u200cکند"),
		rtl("📴 اول VPN را خاموش کنید"),
		rtl("🌐 بعد همین لینک را در Chrome باز کنید"),
		rtl("📖 و بخش «راهنمای اتصال» را بخوانید"),
	}
	for _, tc := range []struct {
		name      string
		protocols []model.Protocol
		quota     int64
		first     string
	}{
		{"unlimited WireGuard and OpenVPN", []model.Protocol{model.WireGuard, model.OpenVPN}, 0, "⚠️ اشتراک نامحدود شما: WireGuard و OpenVPN"},
		{"OpenVPN with a quota", []model.Protocol{model.OpenVPN}, 50 << 30, "⚠️ اشتراک شما: OpenVPN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seedFilesAccount(t)
			keepOnly(t, tc.protocols...)
			if tc.quota > 0 {
				setQuota(t, filesUser, tc.quota)
			}
			want := append([]string{rtl(tc.first)}, tail...)
			router := newBodyRouter()

			raw := rawNoticeNames(t, fetchBody(t, router, "/sub/"+filesSubID, "v2rayNG/1.10.32").Body.String())
			if strings.Join(raw, "\n") != strings.Join(want, "\n") {
				t.Fatalf("raw notice =\n%s\nwant\n%s", strings.Join(raw, "\n"), strings.Join(want, "\n"))
			}

			var docs []struct{ Remarks string }
			if err := json.Unmarshal(fetchBody(t, router, "/json/"+filesSubID, "Streisand").Body.Bytes(), &docs); err != nil {
				t.Fatal(err)
			}
			var remarks []string
			for _, d := range docs {
				remarks = append(remarks, d.Remarks)
			}
			if strings.Join(remarks, "\n") != strings.Join(want, "\n") {
				t.Fatalf("JSON notice = %q", remarks)
			}

			var profile struct {
				Proxies []struct{ Name string }
				Groups  []struct{ Proxies []string } `yaml:"proxy-groups"`
			}
			if err := yaml.Unmarshal(fetchBody(t, router, "/clash/"+filesSubID, "clash-verge/v2.4.2").Body.Bytes(), &profile); err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, p := range profile.Proxies {
				names = append(names, p.Name)
			}
			if strings.Join(names, "\n") != strings.Join(want, "\n") || len(profile.Groups) != 1 || !strings.HasPrefix(strings.Join(profile.Groups[0].Proxies, "\n"), strings.Join(want, "\n")) {
				t.Fatalf("Clash notice = %q, groups %+v", names, profile.Groups)
			}
		})
	}
}

// An admin's own one-line text stays one entry, as before, with the new words filled in.
func TestAnAdminsNoticeTemplateKeepsItsLinesAndFillsTheProtocols(t *testing.T) {
	seedFilesAccount(t)
	keepOnly(t, model.WireGuard)
	if err := database.GetDB().Create(&model.Setting{Key: "subVpnOnlyTemplate", Value: "{{EMAIL}}: {{PROTOCOLS}} only {{UNLIMITED}}\n\nsee the page"}).Error; err != nil {
		t.Fatal(err)
	}
	names := rawNoticeNames(t, fetchBody(t, newBodyRouter(), "/sub/"+filesSubID, "v2rayNG/1.10.32").Body.String())
	if strings.Join(names, "|") != filesUser+": WireGuard only نامحدود|see the page" {
		t.Fatalf("notice = %q", names)
	}
}
