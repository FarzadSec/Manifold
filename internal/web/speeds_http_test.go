package web

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
	"github.com/mhsanaei/3x-ui/v3/internal/tuic"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
)

// startMeteredTuic runs a TUIC server whose accounts move so many bytes per second.
func startMeteredTuic(t *testing.T, inbound *model.Inbound, rates map[string]int64) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "t"}, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	inst := tuic.Instance{
		Id: inbound.Id, Tag: inbound.Tag, Listen: "127.0.0.1", AuthenticationTimeout: 3, MaxIdleTime: 30,
		Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		PrivateKey:  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})),
	}
	for email := range rates {
		inst.Clients = append(inst.Clients, tuic.TuicClientSettings{UUID: uuidFor(email), Password: "p", Email: email})
	}
	manager := tuic.GetManager()
	if err := manager.Ensure(inst); err != nil {
		t.Fatal(err)
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		begun, sent := time.Now(), map[string]int64{}
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			for email, rate := range rates {
				due := int64(float64(rate) * time.Since(begun).Seconds())
				manager.AddTestTraffic(inst.Id, email, 0, due-sent[email])
				sent[email] = due
			}
		}
	}()
	t.Cleanup(func() { close(stop); <-stopped; manager.Remove(inst.Id) })
}

// The bot asks this route for its customers' speeds with a reseller's token as well: that one gets
// its own users, no other name, no inbound and no total of the server.
func TestSpeedsAnswerWhatTheCallerMaySee(t *testing.T) {
	f := newAccessFixture(t)
	seller := f.account(t, model.User{Username: "seller", Tier: access.TierReseller, MayEditUsers: true})
	adminTok := f.token(t, "admin", panel.TokenAccess{UserId: f.owner.Id})
	sellerTok := f.token(t, "seller", panel.TokenAccess{UserId: seller.Id})
	f.addClient(t, adminTok, "house")
	f.addClient(t, sellerTok, "bought")
	inbound := &model.Inbound{UserId: f.owner.Id, Tag: "tuic-live", Remark: "T", Enable: true, Port: 41777, Protocol: model.TUIC, Settings: "{}"}
	if err := database.GetDB().Create(inbound).Error; err != nil {
		t.Fatal(err)
	}
	startMeteredTuic(t, inbound, map[string]int64{"house": 400_000, "bought": 100_000})

	ask := func(token, path string) livespeed.LiveReport {
		t.Helper()
		code, reply := f.call(t, token, http.MethodGet, path, "")
		var report livespeed.LiveReport
		if err := json.Unmarshal(reply.Obj, &report); code != http.StatusOK || err != nil {
			t.Fatalf("%s: %d %s %v", path, code, reply.Msg, err)
		}
		return report
	}
	within := func(what string, got, want int64) {
		t.Helper()
		if got < want*9/10 || got > want*11/10 {
			t.Fatalf("%s = %d, want about %d", what, got, want)
		}
	}
	all := ask(adminTok, "/server/speeds")
	// Another test's sampling may still run on the names of its own database.
	for deadline := time.Now().Add(20 * time.Second); len(all.Users) != 2 && time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
		all = ask(adminTok, "/server/speeds")
	}
	if len(all.Users) != 2 || all.Users[0].Email != "house" || all.Total == nil || len(all.Inbounds) != 2 {
		t.Fatalf("the admin got %+v", all)
	}
	within("house", all.Users[0].Down, 400_000)
	within("the total", all.Total.Down, 500_000)
	for _, in := range all.Inbounds {
		if in.Id == inbound.Id {
			within("the inbound", in.Down, 500_000)
		}
	}
	if own := ask(sellerTok, "/server/speeds"); len(own.Users) != 1 || own.Users[0].Email != "bought" || own.Total != nil || own.Inbounds != nil {
		t.Fatalf("the reseller got %+v, want its own user alone", own)
	}
	monitor, err := (&panel.ApiTokenService{}).Create("grafana", model.ApiScopeMonitor, 0)
	if err != nil {
		t.Fatal(err)
	}
	if tool := ask(monitor.Token, "/server/speeds"); len(tool.Users) != 0 || tool.Total == nil || len(tool.Inbounds) != 2 {
		t.Fatalf("a monitoring tool got %+v, want the inbounds and the total without a customer's name", tool)
	}
	if other := ask(sellerTok, "/server/speeds?email=house"); len(other.Users) != 0 {
		t.Fatalf("the reseller read another owner's user: %+v", other)
	}
	if two := ask(adminTok, "/server/speeds?email=BOUGHT&email=house"); len(two.Users) != 2 {
		t.Errorf("asked for two users, got %+v", two.Users)
	}
	if one := ask(adminTok, "/server/speeds?email=BOUGHT"); len(one.Users) != 1 || one.Users[0].Email != "bought" {
		t.Fatalf("one user = %+v", one.Users)
	}
}
