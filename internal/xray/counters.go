package xray

import "sync"

// counterReader reads the traffic of one core process. The counters start at zero with the
// process, so what was read of them belongs to it, not to whoever happens to ask.
type counterReader struct {
	mu  sync.Mutex
	api XrayAPI
}

// countFromZero makes the first reading traffic like any other instead of a baseline.
func (x *XrayAPI) countFromZero() {
	x.StatsLastValues = map[string]int64{}
	x.statsBaselined = make(map[string]bool, len(statsFamilies))
	for _, family := range statsFamilies {
		x.statsBaselined[family] = true
	}
}

// ReadTraffic returns what moved through this core since the last call, whoever made it.
func (p *Process) ReadTraffic() ([]*Traffic, []*ClientTraffic, error) {
	p.counters.mu.Lock()
	defer p.counters.mu.Unlock()
	api := &p.counters.api
	if api.StatsLastValues == nil {
		api.countFromZero()
	}
	if err := api.Init(p.GetAPIPort()); err != nil {
		return nil, nil, err
	}
	defer api.Close()
	return api.GetTraffic()
}
