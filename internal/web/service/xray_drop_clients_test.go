package service

import (
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

func setRestartOnClientDisable(t *testing.T, value bool) {
	t.Helper()
	if err := (&SettingService{}).SetRestartXrayOnClientDisable(value); err != nil {
		t.Fatalf("SetRestartXrayOnClientDisable(%v): %v", value, err)
	}
}

// RemoveUser drops the credential only, so a dropped client's connections must be ended as
// the setting asks; an edit re-adds the email and needs nothing.
func TestMustDropClients(t *testing.T) {
	cases := []struct {
		name        string
		diff        *xray.HotDiff
		setSetting  *bool
		wantRestart bool
	}{
		{
			// The default is what makes this reachable for a plain install.
			"disabled client, setting untouched",
			&xray.HotDiff{RemovedUsers: []xray.UserOp{{Tag: "in-443", Email: "a@x"}}},
			nil, true,
		},
		{
			"disabled client, setting on",
			&xray.HotDiff{RemovedUsers: []xray.UserOp{{Tag: "in-443", Email: "a@x"}}},
			new(true), true,
		},
		{
			"disabled client, setting off",
			&xray.HotDiff{RemovedUsers: []xray.UserOp{{Tag: "in-443", Email: "a@x"}}},
			new(false), false,
		},
		{
			"edited client",
			&xray.HotDiff{
				RemovedUsers: []xray.UserOp{{Tag: "in-443", Email: "a@x"}},
				AddedUsers:   []xray.UserOp{{Tag: "in-443", Email: "a@x"}},
			},
			new(true), false,
		},
		{
			"unrelated change",
			&xray.HotDiff{AddedInbounds: [][]byte{[]byte(`{}`)}},
			new(true), false,
		},
		{
			"nil diff",
			nil,
			new(true), false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupConflictDB(t)
			if tc.setSetting != nil {
				setRestartOnClientDisable(t, *tc.setSetting)
			}
			got := (&XrayService{}).mustDropClients(tc.diff)
			if got != tc.wantRestart {
				t.Fatalf("mustDropClients = %v, want %v", got, tc.wantRestart)
			}
		})
	}
}

// A client the core reports offline has no session left once RemoveUser drops its credential,
// so only a connected one is worth touching anybody's connections for.
func TestMustDropClientsOnlyWhileConnected(t *testing.T) {
	dropped := &xray.HotDiff{RemovedUsers: []xray.UserOp{{Tag: "in-443", Email: "a@x"}}}
	cases := []struct {
		name        string
		support     xray.OnlineAPISupport
		online      []string
		wantRestart bool
	}{
		{"dropped client offline", xray.OnlineAPISupported, []string{"b@x"}, false},
		{"dropped client connected", xray.OnlineAPISupported, []string{"b@x", "a@x"}, true},
		{"core without connection stats", xray.OnlineAPIUnsupported, nil, true},
		{"stats not probed yet", xray.OnlineAPIUnknown, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupConflictDB(t)
			setRestartOnClientDisable(t, true)
			process := useOnlineTestProcess(t)
			process.SetOnlineAPISupport(tc.support)
			process.RefreshLocalOnline(tc.online, nil, time.Now().UnixMilli(), onlineGracePeriodMs)
			if got := (&XrayService{}).mustDropClients(dropped); got != tc.wantRestart {
				t.Fatalf("mustDropClients = %v, want %v", got, tc.wantRestart)
			}
			if got := droppedClientsNeedRestart("a@x"); got != tc.wantRestart {
				t.Fatalf("droppedClientsNeedRestart = %v, want %v", got, tc.wantRestart)
			}
		})
	}
}

// A master takes a client off its node by pushing the inbound without it: unless the node sees
// that, the client's open connections go on for as long as it likes.
func TestAPushThatLeavesOutAConnectedClientEndsItsConnections(t *testing.T) {
	setupConflictDB(t)
	setRestartOnClientDisable(t, true)
	process := useOnlineTestProcess(t)
	process.SetOnlineAPISupport(xray.OnlineAPISupported)
	process.RefreshLocalOnline([]string{"a@x"}, nil, time.Now().UnixMilli(), onlineGracePeriodMs)
	inbound := func(clients string) *model.Inbound {
		return &model.Inbound{Tag: "in-443", Port: 443, Protocol: model.VLESS, Settings: `{"decryption":"none","clients":[` + clients + `]}`}
	}
	a := `{"email":"a@x","id":"11111111-1111-1111-1111-111111111111"}`
	b := `{"email":"b@x","id":"22222222-2222-2222-2222-222222222222"}`
	for name, tc := range map[string]struct {
		next string
		want bool
	}{
		"without the connected client": {b, true},
		"without the offline one":      {a, false},
		"with both":                    {a + "," + b, false},
	} {
		if got := dropsConnectedClients(inbound(a+","+b), inbound(tc.next)); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
