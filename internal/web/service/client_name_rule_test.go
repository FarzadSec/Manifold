package service

import (
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

const nameRuleUUID = "cccccccc-1111-2222-3333-444444444444"

// The core counts "user>>>NAME>>>traffic>>>uplink": a name holding ">" is refused on every way a
// client comes in, including the clients an inbound's own settings carry (P5-02).
func TestAClientNameHoldingTheStatsSeparatorIsRefused(t *testing.T) {
	setupBulkDB(t)
	svc, inboundSvc := &ClientService{}, &InboundService{}
	ib := mkInbound(t, 23101, model.VLESS, `{"clients":[]}`)
	const crafted = "x>>>user>>>bob"

	_, err := svc.Create(inboundSvc, &ClientCreatePayload{
		Client: model.Client{Email: crafted, ID: nameRuleUUID, Enable: true}, InboundIds: []int{ib.Id},
	})
	if err == nil || !strings.Contains(err.Error(), "client email") {
		t.Fatalf("Create(%q) = %v, want the name refused", crafted, err)
	}
	_, _, err = inboundSvc.AddInbound(&model.Inbound{
		UserId: 1, Enable: true, Port: 23102, Protocol: model.VLESS, Tag: "vless-carried",
		Settings: `{"clients":[{"id":"` + nameRuleUUID + `","email":"` + crafted + `","enable":true}],"decryption":"none"}`,
	})
	if err == nil || !strings.Contains(err.Error(), "client email") {
		t.Fatalf("AddInbound with the client %q = %v, want the name refused", crafted, err)
	}
	var count int64
	database.GetDB().Model(&model.ClientRecord{}).Where("email = ?", crafted).Count(&count)
	if count != 0 {
		t.Fatalf("%d records named %q were stored", count, crafted)
	}
}

// A new or renamed name holds letters and digits of any script and _ . @ - + = :; a name stored
// before the rule keeps working as long as it is not changed.
func TestNewClientNamesFollowTheAllowList(t *testing.T) {
	setupBulkDB(t)
	svc, inboundSvc := &ClientService{}, &InboundService{}
	ib := mkInbound(t, 23111, model.VLESS, `{"clients":[]}`)
	other := mkInbound(t, 23112, model.VLESS, `{"clients":[]}`)
	create := func(email, subID string, inbound int) error {
		_, err := svc.Create(inboundSvc, &ClientCreatePayload{
			Client:     model.Client{Email: email, SubID: subID, Enable: true},
			InboundIds: []int{inbound},
		})
		return err
	}
	for _, email := range []string{"علی_۱۲", "می\u200cلاد", "user+1@mail.example", "datacraft_4242", "a=b:c"} {
		if err := create(email, "", ib.Id); err != nil {
			t.Errorf("Create(%q) = %v, want it kept", email, err)
		}
	}
	for _, email := range []string{"vip😀", "a#b", "a?b", "a%b", "a<b", "a,b", "a\u202eb"} {
		if err := create(email, "", ib.Id); err == nil || !strings.Contains(err.Error(), "letters, digits") {
			t.Errorf("Create(%q) = %v, want the allow-list refusal", email, err)
		}
	}
	if err := create("bad-sub", "sub?x", ib.Id); err == nil || !strings.Contains(err.Error(), "subId") {
		t.Errorf("a new subId with '?' = %v, want it refused", err)
	}

	legacy := model.ClientRecord{Email: "old⭐", SubID: "legacy-sub", UUID: nameRuleUUID, Enable: true}
	if err := database.GetDB().Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	if err := create("old⭐", "legacy-sub", other.Id); err != nil {
		t.Fatalf("re-adding a stored name to another inbound = %v, want it kept", err)
	}
	if _, err := svc.Update(inboundSvc, legacy.Id, model.Client{Email: "old⭐", SubID: "legacy-sub", ID: nameRuleUUID, Enable: true, Comment: "renewed"}, 0); err != nil {
		t.Fatalf("an edit keeping a stored name = %v, want it kept", err)
	}
	if _, err := svc.Update(inboundSvc, legacy.Id, model.Client{Email: "new⭐", SubID: "legacy-sub", ID: nameRuleUUID, Enable: true}, 0); err == nil {
		t.Fatal("a rename to a name outside the allow-list was kept")
	}
}

// An id the core cannot read fails the whole config, and with it every inbound of the core;
// so does an unknown VMess security. Both are refused on the way in (P5-06).
func TestXrayClientIdsAndSecurityAreWhatTheCoreReads(t *testing.T) {
	setupBulkDB(t)
	svc, inboundSvc := &ClientService{}, &InboundService{}
	vless := mkInbound(t, 23121, model.VLESS, `{"clients":[],"decryption":"none"}`)
	vmess := mkInbound(t, 23122, model.VMESS, `{"clients":[]}`)
	create := func(email string, inbound int, client model.Client) error {
		client.Email, client.Enable = email, true
		_, err := svc.Create(inboundSvc, &ClientCreatePayload{Client: client, InboundIds: []int{inbound}})
		return err
	}
	for name, err := range map[string]error{
		"a UUID":                       create("uuid", vless.Id, model.Client{ID: nameRuleUUID}),
		"a short id the core hashes":   create("short", vless.Id, model.Client{ID: "my-own-id"}),
		"a VMess security of the core": create("aead", vmess.Id, model.Client{ID: "dddddddd-1111-2222-3333-444444444444", Security: "chacha20-poly1305"}),
	} {
		if err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}
	for name, err := range map[string]error{
		"an id neither UUID nor short":        create("long", vless.Id, model.Client{ID: strings.Repeat("x", 31)}),
		"a VMess id of 33 non-hex characters": create("long-vmess", vmess.Id, model.Client{ID: strings.Repeat("z", 33)}),
		"an unknown VMess security":           create("odd", vmess.Id, model.Client{ID: "eeeeeeee-1111-2222-3333-444444444444", Security: `x","level":9`}),
	} {
		if err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	_, _, err := inboundSvc.AddInbound(&model.Inbound{
		UserId: 1, Enable: true, Port: 23123, Protocol: model.VLESS, Tag: "vless-bad-id",
		Settings: `{"clients":[{"id":"` + strings.Repeat("y", 40) + `","email":"carried","enable":true}],"decryption":"none"}`,
	})
	if err == nil {
		t.Fatal("an inbound carrying a client id the core cannot read was stored")
	}
}
