package service

import (
	"reflect"
	"slices"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// A new client field must be decided for accounts that sell from plans only, and what a plan
// writes is never theirs to write.
func TestEveryClientFieldIsDecidedForPlansOnlyAccounts(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range reflect.VisibleFields(reflect.TypeOf(clientPayloadWithHwid{})) {
		if f.Anonymous {
			continue
		}
		seen[f.Name] = true
		if _, decided := plansOnlyMay[f.Name]; !decided {
			t.Errorf("client field %s: say in plansOnlyMay whether a plans-only account may set it", f.Name)
		}
	}
	for name := range plansOnlyMay {
		if !seen[name] {
			t.Errorf("plansOnlyMay decides %s, which no client has", name)
		}
	}
	planLimits := []string{
		"TotalGB", "ExpiryTime", "LimitIP", "UserLimit", "SpeedLimit", "LimitHwid", "Reset",
		"TrafficReset", "TrafficResetDay", "TrafficResetMonth", "TrafficResetEvery", "TrafficResetCalendar",
	}
	for _, name := range planLimits {
		if plansOnlyMay[name] {
			t.Errorf("a plan sets %s, so a plans-only account must not", name)
		}
	}
}

// A name owns the one record stored under it, on either database and in any script.
func TestOwnershipFollowsTheStoredName(t *testing.T) {
	setupBulkDB(t)
	db := database.GetDB()
	for name, owner := range map[string]int{"ali": 0, "Ali": 7, "ärzte": 0, "Ärzte": 7, "علی": 7, " pad": 0, "pad": 7} {
		if err := db.Create(&model.ClientRecord{Email: name, SubID: "s-" + name, OwnerId: owner, Enable: true}).Error; err != nil {
			t.Fatal(err)
		}
	}
	got, err := NotOwned(7, []string{"Ali", "ali", "ALI", "Ärzte", "ärzte", "علی", " علی ", " pad", "pad", "nobody"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ALI", "ali", "nobody", "pad", "ärzte"}; !slices.Equal(got, want) {
		t.Fatalf("NotOwned = %q, want %q", got, want)
	}
	owned, err := OwnedEmailSet(7)
	if err != nil || len(owned) != 4 || !owned["Ali"] || owned["ali"] || !owned["Ärzte"] || owned["ärzte"] {
		t.Fatalf("OwnedEmailSet = %v, %v", owned, err)
	}
	for name, want := range map[string]bool{"ALI": true, "ÄRZTE": true, "Pad": true, "new": false} {
		if taken, err := emailTaken(db, name, 0); err != nil || taken != want {
			t.Errorf("emailTaken(%q) = %v, %v; want %v", name, taken, err, want)
		}
	}
}

func seedPair(t *testing.T, svc *ClientService) (lower, upper *model.Inbound) {
	t.Helper()
	add := func(port int, c model.Client) *model.Inbound {
		ib := mkInbound(t, port, model.VLESS, clientsSettings(t, []model.Client{c}))
		if err := svc.SyncInbound(nil, ib.Id, []model.Client{c}); err != nil {
			t.Fatal(err)
		}
		mkTraffic(t, ib.Id, c.Email, 0, 0, 0, 0, true)
		return ib
	}
	return add(53201, model.Client{Email: "ali", ID: "11111111-1111-4111-8111-111111111111", SubID: "sub-lower", Enable: true}),
		add(53202, model.Client{Email: "Ali", ID: "22222222-2222-4222-8222-222222222222", SubID: "sub-upper", Enable: true})
}

// Where two stored names differ in letter case only, an edit, an attach and a detach of one
// work and leave the other's entry alone, also on an inbound that lost the first one's.
func TestAnEditStaysWithTheNameItIsFor(t *testing.T) {
	setupBulkDB(t)
	svc, inboundSvc := &ClientService{}, &InboundService{}
	lower, upper := seedPair(t, svc)
	third := mkInbound(t, 53203, model.VLESS, `{"clients":[]}`)
	uuidOn := func(inbound int, email string) string {
		t.Helper()
		ib, err := inboundSvc.GetInbound(inbound)
		if err != nil {
			t.Fatal(err)
		}
		clients, err := inboundSvc.GetClients(ib)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range clients {
			if c.Email == email {
				return c.ID
			}
		}
		return ""
	}

	for _, email := range []string{"ali", "Ali"} {
		if _, err := svc.AttachByEmail(inboundSvc, email, []int{third.Id}); err != nil {
			t.Fatalf("attach %s: %v", email, err)
		}
		if uuidOn(third.Id, email) == "" {
			t.Fatalf("%s is not on the inbound it was attached to", email)
		}
		if _, err := svc.DetachByEmailMany(inboundSvc, email, []int{third.Id}); err != nil {
			t.Fatalf("detach %s: %v", email, err)
		}
	}
	res, _, err := svc.BulkDetach(inboundSvc, []string{"ali", "Ali"}, []int{lower.Id, upper.Id})
	if err != nil || !slices.Equal(res.Detached, []string{"ali", "Ali"}) {
		t.Fatalf("BulkDetach = %+v, %v; want both users detached", res, err)
	}
	if _, err := svc.AttachByEmail(inboundSvc, "ali", []int{lower.Id}); err != nil {
		t.Fatal(err)
	}

	// Ali's link to an inbound that holds only ali, as an older cleanup of its settings left it.
	rec, err := svc.GetRecordByEmail(nil, "Ali")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.GetDB().Create(&model.ClientInbound{ClientId: rec.Id, InboundId: lower.Id}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateByEmailJSON(ClientAccess{}, inboundSvc, "Ali", []byte(`{"id":"33333333-3333-4333-8333-333333333333"}`)); err == nil {
		t.Error("an edit of a user the inbound does not hold was reported as done")
	}
	if got := uuidOn(lower.Id, "ali"); got != "11111111-1111-4111-8111-111111111111" {
		t.Fatalf("editing Ali gave ali the credential %q", got)
	}
}

// What a master reports for one name is not another's usage.
func TestPushedUsageStaysWithItsName(t *testing.T) {
	setupBulkDB(t)
	svc, inboundSvc := &ClientService{}, &InboundService{}
	seedPair(t, svc)
	if err := inboundSvc.AcceptGlobalTraffic("master", []*xray.ClientTraffic{{Email: "Ali", Up: 5000}, {Email: "ali", Up: 10}}); err != nil {
		t.Fatal(err)
	}
	rows := []*xray.ClientTraffic{{Email: "ali"}, {Email: "Ali"}}
	overlayGlobalTraffic(database.GetDB(), rows)
	if rows[0].Up != 10 || rows[1].Up != 5000 {
		t.Fatalf("ali %d and Ali %d, want 10 and 5000", rows[0].Up, rows[1].Up)
	}
}
