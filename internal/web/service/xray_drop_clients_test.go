package service

import (
	"maps"
	"slices"
	"testing"
	"time"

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
func TestRestartToDropClients(t *testing.T) {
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
			got := (&XrayService{}).restartToDropClients(tc.diff)
			if got != tc.wantRestart {
				t.Fatalf("restartToDropClients = %v, want %v", got, tc.wantRestart)
			}
		})
	}
}

// holdClientCuts keeps cuts from being made until the test ends.
func holdClientCuts(t *testing.T) {
	t.Helper()
	clientCuts.Lock()
	clientCuts.running, clientCuts.waiting = true, nil
	clientCuts.Unlock()
	t.Cleanup(func() {
		clientCuts.Lock()
		clientCuts.running, clientCuts.waiting = false, nil
		clientCuts.Unlock()
	})
}

// Every restart dropped all users' sessions to end one client's. A client the core reports offline has
// none left once its credential is gone, and a connected one's are closed one by one where the core
// says where it connects from.
func TestRestartToDropClientsOnlyWhileConnected(t *testing.T) {
	dropped := &xray.HotDiff{RemovedUsers: []xray.UserOp{{Tag: "in-443", Email: "a@x"}}}
	cases := []struct {
		name        string
		support     xray.OnlineAPISupport
		online      []string
		wantRestart bool
		wantCut     []string
	}{
		{"dropped client offline", xray.OnlineAPISupported, []string{"b@x"}, false, nil},
		{"dropped client connected", xray.OnlineAPISupported, []string{"b@x", "a@x"}, false, []string{"a@x"}},
		{"core without connection stats", xray.OnlineAPIUnsupported, nil, true, nil},
		{"stats not probed yet", xray.OnlineAPIUnknown, nil, true, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupConflictDB(t)
			setRestartOnClientDisable(t, true)
			process := useOnlineTestProcess(t)
			process.SetOnlineAPISupport(tc.support)
			process.RefreshLocalOnline(tc.online, nil, time.Now().UnixMilli(), onlineGracePeriodMs)
			if got := (&XrayService{}).restartToDropClients(dropped); got != tc.wantRestart {
				t.Fatalf("restartToDropClients = %v, want %v", got, tc.wantRestart)
			}
			// The queue is held, so the cut asked for stays to be read.
			holdClientCuts(t)
			if got := endClientsOf(nil, []string{"a@x"}); got != tc.wantRestart {
				t.Fatalf("endClientsOf = %v, want %v", got, tc.wantRestart)
			}
			clientCuts.Lock()
			defer clientCuts.Unlock()
			if got := slices.Sorted(maps.Keys(clientCuts.waiting)); !slices.Equal(got, tc.wantCut) {
				t.Fatalf("clients to cut = %v, want %v", got, tc.wantCut)
			}
		})
	}
}
