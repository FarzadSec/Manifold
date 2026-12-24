package service

import (
	"sync"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// xrayTraffic is one reading of a core's counters.
type xrayTraffic struct {
	tags    []*xray.Traffic
	clients []*xray.ClientTraffic
}

// owedXrayTraffic is what stopped cores had counted and no collection has taken yet.
var owedXrayTraffic struct {
	sync.Mutex
	xrayTraffic
}

type tagTrafficKey struct {
	tag     string
	inbound bool
}

// add merges a later reading into t: the stores expect one row for each tag and each client.
func (t *xrayTraffic) add(tags []*xray.Traffic, clients []*xray.ClientTraffic) {
	byTag := make(map[tagTrafficKey]*xray.Traffic, len(t.tags))
	for _, row := range t.tags {
		byTag[tagTrafficKey{row.Tag, row.IsInbound}] = row
	}
	for _, row := range tags {
		if into := byTag[tagTrafficKey{row.Tag, row.IsInbound}]; into != nil {
			into.Up += row.Up
			into.Down += row.Down
			continue
		}
		t.tags = append(t.tags, row)
	}
	byEmail := make(map[string]*xray.ClientTraffic, len(t.clients))
	for _, row := range t.clients {
		byEmail[row.Email] = row
	}
	for _, row := range clients {
		if into := byEmail[row.Email]; into != nil {
			into.Up += row.Up
			into.Down += row.Down
			continue
		}
		t.clients = append(t.clients, row)
	}
}

func takeOwedXrayTraffic() xrayTraffic {
	owedXrayTraffic.Lock()
	defer owedXrayTraffic.Unlock()
	taken := owedXrayTraffic.xrayTraffic
	owedXrayTraffic.xrayTraffic = xrayTraffic{}
	return taken
}

// stopCore stops a core and keeps what its counters, which end with it, still held.
func stopCore(process *xray.Process) error {
	tags, clients, err := process.ReadTraffic()
	if err != nil {
		logger.Debug("reading the core's counters before its stop failed:", err)
	} else {
		owedXrayTraffic.Lock()
		owedXrayTraffic.add(tags, clients)
		owedXrayTraffic.Unlock()
	}
	return process.Stop()
}

// HasXrayTraffic reports whether GetXrayTraffic has anything to ask or to hand over.
func (s *XrayService) HasXrayTraffic() bool {
	owedXrayTraffic.Lock()
	owed := len(owedXrayTraffic.tags)+len(owedXrayTraffic.clients) > 0
	owedXrayTraffic.Unlock()
	return owed || s.IsXrayRunning()
}

// GetXrayTraffic returns what moved since the previous call, through the running core and
// through the ones stopped meanwhile.
func (s *XrayService) GetXrayTraffic() ([]*xray.Traffic, []*xray.ClientTraffic, error) {
	total := takeOwedXrayTraffic()
	process := currentXrayProcess()
	if process == nil || !process.IsRunning() {
		if len(total.tags)+len(total.clients) == 0 {
			logger.Debug("Attempted to fetch Xray traffic, but Xray is not running:", ErrXrayNotRunning)
			return nil, nil, ErrXrayNotRunning
		}
		return foldSpeedTraffic(total.tags), total.clients, nil
	}
	tags, clients, err := process.ReadTraffic()
	if err != nil {
		logger.Debug("Failed to fetch Xray traffic:", err)
		if len(total.tags)+len(total.clients) == 0 {
			return nil, nil, err
		}
	}
	total.add(tags, clients)
	return foldSpeedTraffic(total.tags), total.clients, nil
}
