package service

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// storedOpenVPNInbound is an OpenVPN inbound as an older panel saved it, extra profile lines included.
func storedOpenVPNInbound(t *testing.T, port int, lines string) *model.Inbound {
	t.Helper()
	var settings struct {
		Server  map[string]any `json:"server"`
		Clients []any          `json:"clients"`
	}
	if err := json.Unmarshal([]byte(openvpnSettings(t, `{"clients":[]}`)), &settings); err != nil {
		t.Fatal(err)
	}
	settings.Server["clientDirectives"] = lines
	raw, _ := json.Marshal(settings)
	return mkInbound(t, port, model.OpenVPN, string(raw))
}

// M3: after the update the log says once, per inbound, which stored extra lines its profiles leave out.
func TestThePanelLogNamesTheExtraLinesProfilesLeaveOut(t *testing.T) {
	setupBulkDB(t)
	leaving := storedOpenVPNInbound(t, 23151, "sndbuf 0\nhttp-proxy-user-pass /etc/x")
	storedOpenVPNInbound(t, 23152, "sndbuf 0\nroute-nopull")
	marker := t.Name()
	logger.Info(marker)

	LogOpenVPNLinesLeftOut()

	var found []string
	for _, line := range logger.GetLogs(1000, "DEBUG") {
		if strings.Contains(line, marker) {
			break
		}
		if strings.Contains(line, "extra profile line") {
			found = append(found, line)
		}
	}
	if len(found) != 1 || !strings.Contains(found[0], "inbound "+strconv.Itoa(leaving.Id)) || !strings.Contains(found[0], "http-proxy-user-pass /etc/x") {
		t.Fatalf("logged %q, want one line naming inbound %d and its left-out line", found, leaving.Id)
	}
}
