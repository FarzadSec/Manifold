package service

import (
	"encoding/json"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/openvpn"
)

// OpenVPNRefusedLine is an extra profile line of an OpenVPN inbound that profiles leave out, and why.
type OpenVPNRefusedLine struct {
	Line   string `json:"line" example:"management 0.0.0.0 7505"`
	Reason string `json:"reason" example:"\"management 0.0.0.0 7505\" is not a connection setting"`
}

// RefusedOpenVPNLines checks the extra profile lines of an OpenVPN inbound's form.
func (s *ServerService) RefusedOpenVPNLines(lines string) []OpenVPNRefusedLine {
	out := []OpenVPNRefusedLine{}
	for _, refused := range openvpn.RefusedLines(lines) {
		out = append(out, OpenVPNRefusedLine(refused))
	}
	return out
}

// LogOpenVPNLinesLeftOut tells the log at start which stored extra lines each OpenVPN inbound's
// profiles leave out: lines an older panel took are no longer sent, and nothing else says so.
func LogOpenVPNLinesLeftOut() {
	var inbounds []model.Inbound
	if err := database.GetDB().Where("protocol = ?", model.OpenVPN).Find(&inbounds).Error; err != nil {
		logger.Warning("openvpn: reading the inbounds for their extra profile lines:", err)
		return
	}
	for _, ib := range inbounds {
		var settings openvpn.InboundSettings
		if json.Unmarshal([]byte(ib.Settings), &settings) != nil || settings.Server == nil {
			continue
		}
		refused := openvpn.RefusedLines(settings.Server.ClientDirectives)
		if len(refused) == 0 {
			continue
		}
		reasons := make([]string, 0, len(refused))
		for _, r := range refused {
			reasons = append(reasons, r.Reason)
		}
		logger.Warningf("openvpn: inbound %d (%s): its profiles leave out %d extra profile line(s) this version no longer sends: %s",
			ib.Id, ib.Remark, len(refused), strings.Join(reasons, "; "))
	}
}
