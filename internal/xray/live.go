package xray

import (
	"context"
	"errors"
	"strings"
	"time"

	statsService "github.com/xtls/xray-core/app/stats/command"

	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
)

// LiveReader reads the running core's counters over a connection of its own, so billing keeps its
// baselines and neither waits for the other.
type LiveReader struct {
	api  XrayAPI
	port int
}

// Counters returns the totals of every user and inbound of the core on apiPort. Xray counts a user
// over all its inbounds, so a user's counter names none.
func (r *LiveReader) Counters(ctx context.Context, apiPort int) ([]livespeed.Counter, error) {
	if r.port != apiPort {
		r.Close()
		if err := r.api.Init(apiPort); err != nil {
			return nil, err
		}
		r.port = apiPort
	}
	client := r.api.StatsServiceClient
	if client == nil {
		return nil, errors.New("xray stats client is not initialized")
	}
	byName := map[string]*livespeed.Counter{}
	for _, family := range []string{"user>>>", "inbound>>>"} {
		resp, err := (*client).QueryStats(ctx, &statsService.QueryStatsRequest{Pattern: family})
		if err != nil {
			return nil, err
		}
		at := time.Now()
		for _, stat := range resp.GetStat() {
			addLiveStat(byName, family, stat.GetName(), stat.GetValue(), at)
		}
	}
	out := make([]livespeed.Counter, 0, len(byName))
	for _, c := range byName {
		out = append(out, *c)
	}
	return out, nil
}

// addLiveStat reads "<family><name>>>>traffic>>>uplink|downlink"; the uplink is the user's upload.
func addLiveStat(byName map[string]*livespeed.Counter, family, stat string, value int64, at time.Time) {
	rest, ok := strings.CutPrefix(stat, family)
	if !ok {
		return
	}
	name, direction, ok := strings.Cut(rest, ">>>traffic>>>")
	if !ok || name == "" {
		return
	}
	key := family + name
	c := byName[key]
	if c == nil {
		c = &livespeed.Counter{Key: key, At: at}
		if family == "user>>>" {
			c.Email = name
		} else {
			c.Inbound = name
		}
		byName[key] = c
	}
	switch direction {
	case "uplink":
		c.Up = value
	case "downlink":
		c.Down = value
	}
}

// Close drops the connection; the next reading opens a new one.
func (r *LiveReader) Close() {
	r.api.Close()
	r.port = 0
}
