package live

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

const (
	// nodesFor is how long the node list is kept between two reads.
	nodesFor = 10 * time.Second
	// oldNodeFor is how long a node without the route is not asked again; it may be updated.
	oldNodeFor = 5 * time.Minute
	// nodeAnswerFor is how long a node's last answer stands when the next one is late.
	nodeAnswerFor = 7 * time.Second
	// oldNodeEvery is how often an old node's stored total moves: its jobs book every ten seconds
	// and the sync looks every five, so while bytes pass two moves are up to 15 s apart.
	oldNodeEvery = 8 * time.Second
)

type nodeAnswer struct {
	at     time.Time
	report *livespeed.LiveReport
}

type fetchReport func(ctx context.Context) (*livespeed.LiveReport, error)

// nodeSpeeds asks the nodes for their own speeds, each at most once at a time.
type nodeSpeeds struct {
	list func() (map[int]fetchReport, error)

	mu       sync.Mutex
	listed   time.Time
	fetchers map[int]fetchReport
	busy     map[int]bool
	old      map[int]time.Time
	answers  map[int]nodeAnswer
	totals   map[string]livespeed.Counter

	meter *livespeed.Meter
}

func newNodeSpeeds() *nodeSpeeds {
	n := &nodeSpeeds{
		list: onlineNodes, busy: map[int]bool{}, old: map[int]time.Time{},
		totals: map[string]livespeed.Counter{}, meter: livespeed.NewMeter(),
	}
	n.reset()
	return n
}

func (n *nodeSpeeds) reset() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.answers = map[int]nodeAnswer{}
}

func onlineNodes() (map[int]fetchReport, error) {
	manager := runtime.GetManager()
	if manager == nil {
		return nil, nil
	}
	var nodeService service.NodeService
	nodes, err := nodeService.GetAll()
	if err != nil {
		return nil, err
	}
	out := map[int]fetchReport{}
	for _, node := range nodes {
		if !node.Enable || node.Status != "online" {
			continue
		}
		if remote, err := manager.RemoteFor(node); err == nil {
			out[node.Id] = remote.FetchLiveSpeeds
		}
	}
	return out, nil
}

func (n *nodeSpeeds) ask(dir *directory, pending *sync.WaitGroup) {
	if len(dir.nodes) == 0 {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	if now.Sub(n.listed) > nodesFor {
		fetchers, err := n.list()
		if err != nil {
			logger.Debug("live speeds: reading nodes failed:", err)
		} else {
			n.fetchers, n.listed = fetchers, now
		}
	}
	for id, fetch := range n.fetchers {
		if n.busy[id] || !dir.nodes[id] || now.Sub(n.old[id]) < oldNodeFor {
			continue
		}
		n.busy[id] = true
		pending.Add(1)
		common.GoRecover("live-speeds:node", func() {
			defer pending.Done()
			n.fetch(id, fetch)
		})
	}
}

func (n *nodeSpeeds) fetch(id int, fetch fetchReport) {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout+readyAfter)
	defer cancel()
	report, err := fetch(ctx)
	n.mu.Lock()
	defer n.mu.Unlock()
	n.busy[id] = false
	switch {
	case errors.Is(err, runtime.ErrNoLiveSpeeds):
		n.old[id] = time.Now()
	case err != nil:
		logger.Debugf("live speeds: node %d: %v", id, err)
	default:
		n.answers[id] = nodeAnswer{at: time.Now(), report: report}
	}
}

// addTo books what the nodes said. A node that does not answer has no speed; one that is too old to
// be asked is measured by the usage the node sync stores, and then by inbound only.
func (n *nodeSpeeds) addTo(snap *snapshot, now time.Time) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for id, answer := range n.answers {
		if now.Sub(answer.at) > nodeAnswerFor {
			continue
		}
		for _, in := range answer.report.Inbounds {
			if speed := (livespeed.Speed{Up: in.Up, Down: in.Down}); speed.Total() > 0 {
				snap.addInbound(snap.directory.inboundOn(id, in.Tag), speed)
			}
		}
		for _, u := range answer.report.Users {
			for engine, speed := range u.Engines {
				snap.addUser(u.Email, part{engine: engine, node: id}, speed)
			}
		}
	}
	stored, _ := n.meter.Speeds(now)
	for _, in := range snap.directory.inbounds {
		if in.NodeID == nil || now.Sub(n.old[*in.NodeID]) >= oldNodeFor {
			continue
		}
		if speed, moving := stored[in.Tag]; moving {
			snap.addInbound(in.Id, speed)
		}
	}
}

// observeTotals dates a total by when it moved, so what a node gathered while it was out of reach
// is not shown as a spike.
func (n *nodeSpeeds) observeTotals(totals map[string][2]int64, at time.Time) {
	n.mu.Lock()
	defer n.mu.Unlock()
	next := make(map[string]livespeed.Counter, len(totals))
	counters := make([]livespeed.Counter, 0, len(totals))
	for tag, total := range totals {
		c, seen := n.totals[tag]
		if !seen || c.Up != total[0] || c.Down != total[1] {
			c = livespeed.Counter{Key: tag, Inbound: tag, Up: total[0], Down: total[1], At: at, Every: oldNodeEvery}
		}
		next[tag] = c
		counters = append(counters, c)
	}
	n.totals = next
	n.meter.Observe(counters)
}
