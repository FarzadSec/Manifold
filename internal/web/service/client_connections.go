package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
)

const (
	nodeSeatsTimeout = 5 * time.Second
	// The core's addresses are read every 10 seconds, a node's fetched every 10 more.
	ipInUseFor = time.Minute
)

// ClientLimits is what a client may use and uses now, on this server and its nodes. A limit of
// 0 is none.
type ClientLimits struct {
	UserLimit  int `json:"userLimit" example:"1"`
	Users      int `json:"users" example:"1"`
	LimitIP    int `json:"limitIp" example:"2"`
	IPs        int `json:"ips" example:"1"`
	LimitHwid  int `json:"limitHwid" example:"3"`
	Devices    int `json:"devices" example:"2"`
	SpeedLimit int `json:"speedLimit" example:"20"`
	// Connections are those that count against the user limit, the oldest first.
	Connections []seats.ClientConnection `json:"connections"`
	// Refusals are the last day's, the latest first.
	Refusals []seats.ClientRefusal `json:"refusals"`
	// Unanswered names the nodes that did not say: offline, or older than this answer.
	Unanswered []string `json:"unanswered" example:"[\"nl-ams-1\"]"`
}

// DisconnectRequest names one connection of a client, as ClientLimits lists it.
type DisconnectRequest struct {
	ID   string `json:"id" example:"openvpn/3#1/12"`
	Node int    `json:"node" example:"0"`
}

// seatNode is a node's side of the calls below.
type seatNode interface {
	AccountSeats(ctx context.Context, account string) (seats.AccountSeats, error)
	EndSeat(ctx context.Context, account, id string) error
}

// Limits gathers a client's limits and usage; a node that does not answer is named, not waited for.
func (s *ClientService) Limits(ctx context.Context, email string) (*ClientLimits, error) {
	rec, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return nil, err
	}
	out := &ClientLimits{UserLimit: rec.UserLimit, LimitIP: rec.LimitIP, LimitHwid: rec.LimitHwid, SpeedLimit: rec.SpeedLimit, Unanswered: []string{}}
	if out.IPs, err = addressesInUse(rec.Email); err != nil {
		return nil, err
	}
	devices, err := s.ListClientHwids(rec.Email)
	if err != nil {
		return nil, err
	}
	out.Devices = len(devices)
	local, err := s.LocalSeats(rec.Email)
	if err != nil {
		return nil, err
	}
	out.Connections, out.Refusals = local.Connections, local.Refusals

	nodes, err := sessionNodes(rec.Id)
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, node := range nodes {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, nodeSeatsTimeout)
			defer cancel()
			held, err := seatsOnNode(ctx, node.Id, rec.Email)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				logger.Debugf("sessions of a client on node %s: %v", node.Name, err)
				out.Unanswered = append(out.Unanswered, node.Name)
				return
			}
			for _, c := range held.Connections {
				c.Node, c.NodeName = node.Id, node.Name
				out.Connections = append(out.Connections, c)
			}
			for _, r := range held.Refusals {
				r.Node, r.NodeName = node.Id, node.Name
				out.Refusals = append(out.Refusals, r)
			}
		})
	}
	wg.Wait()
	slices.Sort(out.Unanswered)
	slices.SortStableFunc(out.Connections, func(a, b seats.ClientConnection) int { return cmp.Compare(a.Since, b.Since) })
	slices.SortStableFunc(out.Refusals, func(a, b seats.ClientRefusal) int { return cmp.Compare(b.Last, a.Last) })
	for _, c := range out.Connections {
		if !c.Gone {
			out.Users++
		}
	}
	return out, nil
}

func seatsOnNode(ctx context.Context, nodeID int, account string) (seats.AccountSeats, error) {
	node, err := seatNodeFor(nodeID)
	if err != nil {
		return seats.AccountSeats{}, err
	}
	held, err := node.AccountSeats(ctx, account)
	return held.OnClock(time.Now()), err
}

func seatNodeFor(nodeID int) (seatNode, error) {
	manager := runtime.GetManager()
	if manager == nil {
		return nil, errors.New("the panel is still starting")
	}
	rt, err := manager.RuntimeFor(&nodeID)
	if err != nil {
		return nil, err
	}
	node, ok := rt.(seatNode)
	if !ok {
		return nil, errors.New("not a node")
	}
	return node, nil
}

// sessionNodes are the enabled nodes that serve the client over a protocol with sessions.
func sessionNodes(clientID int) ([]model.Node, error) {
	var nodes []model.Node
	serving := database.GetDB().Table("inbounds").Select("inbounds.node_id").
		Joins("JOIN client_inbounds ON client_inbounds.inbound_id = inbounds.id").
		Where("client_inbounds.client_id = ? AND inbounds.node_id IS NOT NULL", clientID).
		Where("inbounds.protocol IN ?", []model.Protocol{model.OpenVPN, model.L2TP, model.WireGuard, model.Browser})
	err := database.GetDB().Select("id", "name").Where("enable = ? AND id IN (?)", true, serving).Order("id").Find(&nodes).Error
	return nodes, err
}

// addressesInUse counts the devices Xray saw the client at within the last minute, on any server.
func addressesInUse(email string) (int, error) {
	var rows []model.NodeClientIp
	if err := database.GetDB().Where("email = ?", email).Find(&rows).Error; err != nil {
		return 0, err
	}
	since := time.Now().Add(-ipInUseFor).Unix()
	devices := map[string]bool{}
	for _, row := range rows {
		var entries []model.ClientIpEntry
		if json.Unmarshal([]byte(row.Ips), &entries) != nil {
			continue
		}
		for _, e := range entries {
			if e.Timestamp >= since {
				devices[DeviceOfIP(e.IP)] = true
			}
		}
	}
	return len(devices), nil
}

// LocalSeats is who is connected with an account on this very server, and who was refused.
func (s *ClientService) LocalSeats(account string) (seats.AccountSeats, error) {
	out := seats.Local().Account(account)
	var ids []int
	for _, c := range out.Connections {
		ids = append(ids, c.InboundID)
	}
	for _, r := range out.Refusals {
		ids = append(ids, r.InboundID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	var inbounds []model.Inbound
	if err := database.GetDB().Select("id", "remark", "tag").Where("id IN ?", ids).Find(&inbounds).Error; err != nil {
		return out, err
	}
	names := make(map[int]string, len(inbounds))
	for _, ib := range inbounds {
		names[ib.Id] = cmp.Or(strings.TrimSpace(ib.Remark), ib.Tag)
	}
	for i := range out.Connections {
		out.Connections[i].InboundName = names[out.Connections[i].InboundID]
	}
	for i := range out.Refusals {
		out.Refusals[i].InboundName = names[out.Refusals[i].InboundID]
	}
	return out, nil
}

// EndLocalSeat disconnects a session of the account on this server, if it has not ended by itself
// meanwhile; one of another account's is left alone.
func (s *ClientService) EndLocalSeat(account, id string) {
	if slices.ContainsFunc(seats.Local().Held(account), func(seat seats.Seat) bool { return seat.ID == id }) {
		seats.Local().End(id)
	}
}

// Disconnect ends one of the client's sessions, on whichever server it is.
func (s *ClientService) Disconnect(ctx context.Context, email string, req DisconnectRequest) error {
	rec, err := s.GetRecordByEmail(nil, email)
	if err != nil {
		return err
	}
	if req.Node == 0 {
		s.EndLocalSeat(rec.Email, req.ID)
		return nil
	}
	node, err := seatNodeFor(req.Node)
	if err != nil {
		return err
	}
	return node.EndSeat(ctx, rec.Email, req.ID)
}
