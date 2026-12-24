package service

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
)

// seatsNode is a node whose clock and answers the test sets.
type seatsNode struct {
	fakeNodeRuntime
	held  seats.AccountSeats
	err   error
	ended []string
}

func (n *seatsNode) AccountSeats(_ context.Context, account string) (seats.AccountSeats, error) {
	if account != "alice" {
		return seats.AccountSeats{}, fmt.Errorf("asked for %q", account)
	}
	return n.held, n.err
}

func (n *seatsNode) EndSeat(_ context.Context, account, id string) error {
	n.ended = append(n.ended, account+" "+id)
	return nil
}

func TestLimitsGatherAClientsConnectionsFromEveryServer(t *testing.T) {
	setupConflictDB(t)
	db := database.GetDB()
	useTestRuntimeManager(t)
	node := func(name string, answer *seatsNode) int {
		row := &model.Node{Name: name, Address: "127.0.0.1", Port: 2096, ApiToken: "tok", Enable: true}
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
		runtime.GetManager().SetRuntimeOverride(row.Id, answer)
		return row.Id
	}
	fastClock := time.Now().Add(time.Hour).UnixMilli()
	berlin := &seatsNode{held: seats.AccountSeats{
		Now:         fastClock,
		Connections: []seats.ClientConnection{{ID: "l2tp/9#1/4", Protocol: "l2tp", InboundName: "Berlin", Since: fastClock - 90_000, Gone: true}},
		Refusals:    []seats.ClientRefusal{{Protocol: "l2tp", InboundName: "Berlin", Reason: seats.ReasonLogin, First: fastClock - 5000, Last: fastClock - 5000, Count: 1}},
	}}
	berlinID, parisID, romeID := node("berlin", berlin), node("paris", &seatsNode{err: errors.New("no route to host")}), node("rome", &seatsNode{err: errors.New("nothing of alice's is here")})

	seedInboundConflict(t, "ovpn-here", "", 48021, model.OpenVPN, "", `{"clients":[]}`)
	here := loadInboundByTag(t, "ovpn-here")
	if err := db.Model(here).Update("remark", "Germany").Error; err != nil {
		t.Fatal(err)
	}
	alice := model.ClientRecord{Email: "alice", SubID: "alice-sub", Enable: true, UserLimit: 1, LimitIP: 3, LimitHwid: 2, SpeedLimit: 20}
	if err := db.Create(&alice).Error; err != nil {
		t.Fatal(err)
	}
	inbounds := []int{here.Id}
	for i, at := range []struct {
		node     int
		protocol model.Protocol
	}{{berlinID, model.L2TP}, {parisID, model.WireGuard}, {romeID, model.VLESS}} {
		ib := nodeInbound(t, at.node, 48030+i, nil)
		if err := db.Model(ib).Update("protocol", at.protocol).Error; err != nil {
			t.Fatal(err)
		}
		inbounds = append(inbounds, ib.Id)
	}
	for _, id := range inbounds {
		if err := db.Create(&model.ClientInbound{ClientId: alice.Id, InboundId: id}).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Unix()
	ips, _ := model.MarshalClientIpEntries([]model.ClientIpEntry{
		{IP: "203.0.113.5", Timestamp: now}, {IP: "2001:db8::1", Timestamp: now}, {IP: "2001:db8::2", Timestamp: now}, {IP: "203.0.113.6", Timestamp: now - 600},
	})
	for _, row := range []any{&model.NodeClientIp{NodeGuid: "here", Email: "alice", Ips: ips}, &model.ClientHwid{SubID: "alice-sub", HwidHash: "h1"}} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	ledger, ended := seats.Local(), []string{}
	hold := func(id, account string) {
		t.Helper()
		if !ledger.Take(seats.Hold{ID: id, Account: account, Protocol: "openvpn", Inbound: here.Id, Remote: "203.0.113.9", End: func() { ended = append(ended, id) }}, 0, 0) {
			t.Fatalf("no seat for %s", id)
		}
		t.Cleanup(func() { ledger.Release(id) })
	}
	hold("openvpn/view#1/1", "alice")
	hold("openvpn/view#1/2", "bob")

	svc := &ClientService{}
	got, err := svc.Limits(context.Background(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	usage := []int{got.Users, got.UserLimit, got.IPs, got.LimitIP, got.Devices, got.LimitHwid, got.SpeedLimit}
	if want := []int{1, 1, 2, 3, 1, 2, 20}; !slices.Equal(usage, want) {
		t.Errorf("users, IPs, devices and speed = %v, want %v", usage, want)
	}
	if want := []string{"paris"}; !slices.Equal(got.Unanswered, want) {
		t.Errorf("unanswered = %v, want %v", got.Unanswered, want)
	}
	if len(got.Connections) != 2 || len(got.Refusals) != 1 {
		t.Fatalf("connections %+v, refusals %+v", got.Connections, got.Refusals)
	}
	remote, local := got.Connections[0], got.Connections[1]
	if age := time.Now().UnixMilli() - remote.Since; age < 89_000 || age > 100_000 {
		t.Errorf("the node's session is %d ms old by this server's clock, want 90,000", age)
	}
	remote.Since, local.Since = 0, 0
	if want := (seats.ClientConnection{ID: "l2tp/9#1/4", Node: berlinID, NodeName: "berlin", Protocol: "l2tp", InboundName: "Berlin", Gone: true}); !reflect.DeepEqual(remote, want) {
		t.Errorf("node session = %+v, want %+v", remote, want)
	}
	if want := (seats.ClientConnection{ID: "openvpn/view#1/1", Protocol: "openvpn", InboundID: here.Id, InboundName: "Germany", Remote: "203.0.113.9"}); !reflect.DeepEqual(local, want) {
		t.Errorf("own session = %+v, want %+v", local, want)
	}
	if r := got.Refusals[0]; r.NodeName != "berlin" || r.Last > time.Now().UnixMilli() {
		t.Errorf("refusal = %+v, want the node's, on this server's clock", r)
	}

	for _, req := range []DisconnectRequest{{ID: "openvpn/view#1/2"}, {ID: "openvpn/view#1/1"}, {ID: "l2tp/9#1/4", Node: berlinID}} {
		if err := svc.Disconnect(context.Background(), "alice", req); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"openvpn/view#1/1"}; !slices.Equal(ended, want) {
		t.Errorf("ended here = %v, want alice's alone", ended)
	}
	if want := []string{"alice l2tp/9#1/4"}; !slices.Equal(berlin.ended, want) {
		t.Errorf("ended on the node = %v, want %v", berlin.ended, want)
	}
}
