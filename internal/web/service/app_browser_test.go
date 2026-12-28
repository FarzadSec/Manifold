package service

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/browserproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"

	"github.com/xtls/xray-core/infra/conf"
)

func browserSettings(t *testing.T, domain string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: domain}, DNSNames: []string{domain}, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	server := browserproxy.Server{Domain: domain, CertificateFile: filepath.Join(dir, "c.pem"), KeyFile: filepath.Join(dir, "k.pem")}
	for file, block := range map[string]*pem.Block{server.CertificateFile: {Type: "CERTIFICATE", Bytes: der}, server.KeyFile: {Type: "EC PRIVATE KEY", Bytes: keyDER}} {
		if err := os.WriteFile(file, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, _ := json.Marshal(map[string]any{"server": server, "clients": []any{}})
	return string(out)
}

func attachedTo(t *testing.T, inboundID int) []string {
	t.Helper()
	var emails []string
	if err := database.GetDB().Table("clients").Joins("JOIN client_inbounds ON client_inbounds.client_id = clients.id").
		Where("client_inbounds.inbound_id = ?", inboundID).Order("clients.email").Pluck("clients.email", &emails).Error; err != nil {
		t.Fatal(err)
	}
	return emails
}

func TestEveryUserIsGivenTheBrowserInbounds(t *testing.T) {
	service := initAppTestDB(t, true)
	t.Cleanup(browserproxy.GetManager().StopAll)
	db := database.GetDB()
	inbounds := &InboundService{}
	port := freeTCPPort(t)
	created, _, err := inbounds.AddInbound(&model.Inbound{UserId: 1, Tag: "web-de", Remark: "web-de", Listen: "127.0.0.1", Port: port, Protocol: model.Browser, Enable: true, Settings: browserSettings(t, "de.example.com")})
	if err != nil {
		t.Fatal(err)
	}
	// A customer who only ever had V2Ray has no password the proxy could ask for.
	for _, record := range []*model.ClientRecord{
		{Email: "bob", SubID: "s1", UUID: "11111111-2222-4333-8444-555555555555", Enable: true},
		{Email: "ann", SubID: "s2", Password: "kept", Enable: true, UserLimit: 2},
	} {
		if err := db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.GiveBrowserAccess(); err != nil {
		t.Fatal(err)
	}
	if got := attachedTo(t, created.Id); !slices.Equal(got, []string{"ann", "bob"}) {
		t.Fatalf("attached %v", got)
	}
	desired, err := inbounds.DesiredBrowserInstances()
	if err != nil || len(desired) != 1 || len(desired[0].Users) != 2 {
		t.Fatalf("the proxy would serve %+v, %v", desired, err)
	}
	for _, user := range desired[0].Users {
		if user.Password == "" || user.Name == "ann" && (user.Password != "kept" || user.MaxSessions != 2) {
			t.Errorf("user %+v", user)
		}
	}

	if err := db.Create(&model.ClientRecord{Email: "new", SubID: "s3", Enable: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := (&SettingService{}).setBool("appBrowser", false); err != nil {
		t.Fatal(err)
	}
	if _, err := service.GiveBrowserAccess(); err != nil || len(attachedTo(t, created.Id)) != 2 {
		t.Fatalf("switched off, and it still attached: %v, %v", attachedTo(t, created.Id), err)
	}
}

func TestABrowserInboundIsRefusedWithACertificateNoBrowserTakes(t *testing.T) {
	setupConflictDB(t)
	t.Cleanup(browserproxy.GetManager().StopAll)
	inbounds := &InboundService{}
	save := func(settings string) error {
		_, _, err := inbounds.AddInbound(&model.Inbound{UserId: 1, Tag: "web", Remark: "web", Listen: "127.0.0.1", Port: freeTCPPort(t), Protocol: model.Browser, Enable: true, Settings: settings})
		return err
	}
	other := strings.Replace(browserSettings(t, "de.example.com"), "de.example.com", "fi.example.com", 1)
	if err := save(other); err == nil || !strings.Contains(err.Error(), "not for fi.example.com") {
		t.Errorf("a certificate for another name: %v", err)
	}
	if err := save(`{"server":{"domain":"de.example.com","certificateFile":"/none.pem","keyFile":"/none.key"},"clients":[]}`); err == nil {
		t.Error("files that are not there passed")
	}
}

func TestARoutingRuleOnABrowserInboundGivesItAProxyOfTheCore(t *testing.T) {
	setupConflictDB(t)
	seedInboundConflict(t, "web-germany", "", 48201, model.Browser, "", browserSettings(t, "de.example.com"))
	saveRoutingTemplate(t, map[string]any{"type": "field", "inboundTag": []any{"web-germany"}, "outboundTag": "warp"})
	cfg, err := (&XrayService{}).GetXrayConfig()
	if err != nil {
		t.Fatal(err)
	}
	in := inboundTagged(cfg, nativeRouteTag("web-germany"))
	if in == nil {
		t.Fatal("no Xray inbound takes the browsers' traffic")
	}
	if in.Protocol != "socks" || string(in.Listen) != `"127.0.0.1"` {
		t.Fatalf("not a loopback SOCKS proxy: %+v", in)
	}
	raw, _ := json.Marshal(in)
	detour := new(conf.InboundDetourConfig)
	if err := json.Unmarshal(raw, detour); err != nil {
		t.Fatal(err)
	}
	if _, err := detour.Build(); err != nil {
		t.Fatalf("Xray refuses it: %v", err)
	}
	if got := nativeRoutePorts(&xray.Config{InboundConfigs: cfg.InboundConfigs}); len(got) != 1 || got["web-germany"] != in.Port {
		t.Fatalf("ports %v", got)
	}
}

func TestSignedOutBrowsers(t *testing.T) {
	service := initAppTestDB(t, true)
	db := database.GetDB()
	for _, record := range []*model.ClientRecord{
		{Email: "free", SubID: "s1", Enable: true},
		{Email: "full", SubID: "s2", Enable: true, LimitHwid: 2},
		{Email: "led", SubID: "s3", Enable: true},
	} {
		if err := db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	tag := func(id string) string { return browserproxy.DeviceTag(hashHwid(id)) }
	signIn := func(sub, name, id string) string {
		t.Helper()
		token, err := service.Login(sub, name, appDevice(id))
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	leaving := signIn("s1", "free", "leaving")
	signIn("s1", "free", "staying")
	signIn("s2", "full", "removed")
	signIn("s2", "full", "trimmed")
	signIn("s2", "full", "removed")
	// The account's other panel signed this one in, and tells its nodes so by the account's usage.
	if err := db.Create(&model.ClientGlobalTraffic{MasterGuid: "master", Email: "led"}).Error; err != nil {
		t.Fatal(err)
	}
	all := browserproxy.Browsers{
		"free": {tag("leaving"), tag("staying"), tag("never")}, "full": {tag("removed"), tag("trimmed")}, "led": {tag("elsewhere")}, "unknown": {tag("elsewhere")},
	}
	check := func(what string, want browserproxy.Browsers) {
		t.Helper()
		got, err := service.SignedOutBrowsers(all)
		if err != nil || !maps.EqualFunc(got, want, slices.Equal) {
			t.Errorf("%s: %v, %v; want %v", what, got, err, want)
		}
	}
	check("all signed in", browserproxy.Browsers{"free": {tag("never")}})
	if err := service.Logout("s1", leaving); err != nil {
		t.Fatal(err)
	}
	check("one signed out", browserproxy.Browsers{"free": {tag("leaving"), tag("never")}})
	signIn("s1", "free", "leaving")

	devices, err := service.clientService.ListClientHwids("full")
	if err != nil || len(devices) != 2 {
		t.Fatalf("devices %+v, %v", devices, err)
	}
	if err := db.Model(&model.ClientHwid{}).Where("hwid_hash = ?", hashHwid("trimmed")).Update("last_seen", 1).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.clientService.setClientLimitHwidByEmail("full", 1); err != nil {
		t.Fatal(err)
	}
	check("a lower device limit", browserproxy.Browsers{"free": {tag("never")}, "full": {tag("trimmed")}})
	if err := service.clientService.ClearClientHwids("full"); err != nil {
		t.Fatal(err)
	}
	check("the devices reset", browserproxy.Browsers{"free": {tag("never")}, "full": {tag("removed"), tag("trimmed")}})

	if err := (&SettingService{}).setBool("appEnable", false); err != nil {
		t.Fatal(err)
	}
	check("app access off, as on a node", nil)
}
