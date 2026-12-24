package openvpn

import (
	"bufio"
	"fmt"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

// fakeServer plays the openvpn side of a management connection.
type fakeServer struct {
	t     *testing.T
	conn  net.Conn
	lines chan string
	ctl   *control
	clock *testClock
	// seats stands in for the ledger the panel's other engines share.
	seats *seats.Ledger
	// received is what the server has had from every client that lives.
	received int
}

type testClock struct {
	mu sync.Mutex
	at time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

func newFakeServer(t *testing.T, users ...User) *fakeServer {
	t.Helper()
	panelSide, serverSide := net.Pipe()
	f := &fakeServer{t: t, conn: serverSide, lines: make(chan string, 64), clock: &testClock{at: time.Unix(1_800_000_000, 0)}}
	go func() {
		scanner := bufio.NewScanner(serverSide)
		for scanner.Scan() {
			// Asked for whenever a login waits; the tests that care answer with rows of their own.
			if scanner.Text() != "status 3" {
				f.lines <- scanner.Text()
			}
		}
		close(f.lines)
	}()
	f.seats = seats.New(f.clock.now)
	f.ctl = newControl(panelSide, 1, users)
	f.ctl.now = f.clock.now
	f.ctl.seats = f.seats
	go f.ctl.serve()
	t.Cleanup(func() {
		_ = serverSide.Close()
		f.ctl.close()
	})
	f.expect("state on")
	f.expect(fmt.Sprintf("bytecount %d", byteCountInterval))
	return f
}

func (f *fakeServer) emit(lines ...string) {
	f.t.Helper()
	for _, line := range lines {
		if _, err := f.conn.Write([]byte(line + "\r\n")); err != nil {
			f.t.Fatalf("writing %q: %v", line, err)
		}
	}
}

func (f *fakeServer) expect(want string) {
	f.t.Helper()
	select {
	case got, ok := <-f.lines:
		if !ok || got != want {
			f.t.Fatalf("panel sent %q, want %q", got, want)
		}
	case <-time.After(3 * time.Second):
		f.t.Fatalf("panel sent nothing, want %q", want)
	}
}

// settle returns once the panel has processed everything emitted so far.
func (f *fakeServer) settle() {
	f.t.Helper()
	f.emit(">HOLD:Waiting for hold release:0")
	f.expect("hold release")
}

func (f *fakeServer) login(cid int, username, password string) {
	f.t.Helper()
	f.emit(
		fmt.Sprintf(">CLIENT:CONNECT,%d,1", cid),
		">CLIENT:ENV,untrusted_ip=203.0.113.9",
		">CLIENT:ENV,password="+password,
		">CLIENT:ENV,username="+username,
		">CLIENT:ENV,END",
	)
}

func (f *fakeServer) connect(cid int, username, password string) {
	f.t.Helper()
	f.login(cid, username, password)
	f.expect(fmt.Sprintf("client-auth-nt %d 1", cid))
	f.emit(fmt.Sprintf(">CLIENT:ESTABLISHED,%d", cid), ">CLIENT:ENV,common_name="+username, ">CLIENT:ENV,END")
}

func (f *fakeServer) disconnect(cid int, received, sent int64) {
	f.t.Helper()
	f.emit(
		fmt.Sprintf(">CLIENT:DISCONNECT,%d", cid),
		fmt.Sprintf(">CLIENT:ENV,bytes_sent=%d", sent),
		fmt.Sprintf(">CLIENT:ENV,bytes_received=%d", received),
		">CLIENT:ENV,END",
	)
}

// judged lets the ledger decide the logins waiting, d after now, with these sessions still
// sending in both halves of that time.
func (f *fakeServer) judged(d time.Duration, alive ...int) {
	f.t.Helper()
	f.settle()
	for range 2 {
		f.clock.add(d / 2)
		f.received += 100
		for _, cid := range alive {
			f.emit(statusOf(cid, f.received))
		}
		f.settle()
		f.seats.Judge()
	}
}

// statusOf is a client's row in the answer of OpenVPN 2.6 to "status 3".
func statusOf(cid, received int) string {
	return fmt.Sprintf("CLIENT_LIST\talice\t203.0.113.9:4000\t10.8.0.2\t\t%d\t0\t2026-12-24 00:00:00\t1798070400\talice\t%d\t0\tAES-256-GCM", received, cid)
}

func denied(cid int, reason string) string {
	return fmt.Sprintf("client-deny %d 1 %q %q", cid, "refused by the panel", reason)
}

func TestLoginIsDecidedByAccountAndPassword(t *testing.T) {
	tests := []struct {
		name               string
		username, password string
		want               string
	}{
		{name: "right password", username: "alice", password: "s3cret=,x", want: "client-auth-nt 7 1"},
		{name: "wrong password", username: "alice", password: "s3cret", want: denied(7, deniedLogin)},
		{name: "password that only shares a prefix", username: "alice", password: "s3cret=,xx", want: denied(7, deniedLogin)},
		{name: "account the inbound does not have", username: "mallory", password: "s3cret=,x", want: denied(7, deniedLogin)},
		{name: "no credentials at all", want: denied(7, deniedLogin)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeServer(t, User{Name: "alice", Password: "s3cret=,x"})
			f.login(7, tt.username, tt.password)
			f.expect(tt.want)
		})
	}
}

func TestDeviceCapCountsOnlyLiveSessions(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw", MaxSessions: 2})
	f.connect(1, "alice", "pw")
	f.connect(2, "alice", "pw")

	f.login(3, "alice", "pw")
	f.judged(6*time.Second, 1, 2)
	f.expect(denied(3, deniedDevice))

	// A renegotiation of a session that already holds a slot must not be counted against itself.
	f.emit(">CLIENT:REAUTH,2,2", ">CLIENT:ENV,username=alice", ">CLIENT:ENV,password=pw", ">CLIENT:ENV,END")
	f.expect("client-auth-nt 2 2")

	f.disconnect(1, 0, 0)
	f.login(4, "alice", "pw")
	f.expect("client-auth-nt 4 1")
}

func TestSeatHeldOnAnotherProtocolRefusesTheLogin(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw", MaxSessions: 1})
	l2tp := seats.Hold{ID: "l2tp/9#1/s4101", Account: "alice", Protocol: "l2tp", Inbound: 9}
	f.seats.Take(l2tp, 1, 0)
	f.login(1, "alice", "pw")
	f.settle()
	f.clock.add(3 * time.Second)
	f.seats.Heard(l2tp.ID, f.clock.now())
	f.seats.Judge()
	f.expect(denied(1, deniedDevice))

	f.seats.Release(l2tp.ID)
	f.login(2, "alice", "pw")
	f.expect("client-auth-nt 2 1")
	f.emit(">CLIENT:ESTABLISHED,2", ">CLIENT:ENV,ifconfig_pool_remote_ip=10.8.0.6", ">CLIENT:ENV,END")
	f.settle()
	if f.seats.Take(l2tp, 1, 0) {
		t.Fatal("L2TP was let in beside the account's OpenVPN session")
	}
	held := f.seats.Seats("alice")
	if len(held) != 1 || held[0].Protocol != "openvpn" || held[0].Inbound != 1 || held[0].Address != "10.8.0.6" || held[0].Pending {
		t.Fatalf("seats = %+v, want the OpenVPN session with its address", held)
	}

	f.disconnect(2, 0, 0)
	f.settle()
	if !f.seats.Take(l2tp, 1, 0) {
		t.Fatal("the OpenVPN session kept its seat after it ended")
	}
}

func TestLoweredLimitCutsOpenVPNWhenAnotherProtocolWasFirst(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw", MaxSessions: 2})
	f.seats.Take(seats.Hold{ID: "l2tp/9#1/s4101", Account: "alice", Protocol: "l2tp"}, 2, 0)
	f.clock.add(time.Second)
	f.connect(1, "alice", "pw")
	f.settle()

	f.ctl.setUsers([]User{{Name: "alice", Password: "pw", MaxSessions: 1}})
	f.expect("client-kill 1 RESTART")
	if _, online := f.ctl.drain(); len(online) != 0 {
		t.Fatalf("online = %v after its session was cut", online)
	}
}

func TestStoppedServerGivesItsSeatsBack(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw", MaxSessions: 1})
	f.connect(1, "alice", "pw")
	f.settle()
	_ = f.conn.Close()
	<-f.ctl.done
	if held := f.seats.Seats("alice"); len(held) != 0 {
		t.Fatalf("seats = %+v after the server went away", held)
	}
}

func TestUnfinishedLoginGivesItsSlotBack(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw", MaxSessions: 1})
	f.login(1, "alice", "pw")
	f.expect("client-auth-nt 1 1")

	// The first login never becomes a session: the next one waits for it, not for its whole lifetime.
	f.login(2, "alice", "pw")
	f.judged(2 * time.Second)
	f.clock.add(2 * time.Second)
	f.seats.Judge()
	f.expect("client-kill 1 RESTART")
	f.expect("client-auth-nt 2 1")
}

func TestReconnectOfADeviceWhoseSessionDiedIsLetIn(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw", MaxSessions: 1})
	f.connect(1, "alice", "pw")
	f.judged(4*time.Second, 1)

	f.login(2, "alice", "pw")
	f.judged(15 * time.Second)
	f.judged(8 * time.Second)
	f.expect("client-kill 1 RESTART")
	f.expect("client-auth-nt 2 1")
	f.emit(">CLIENT:ESTABLISHED,2", ">CLIENT:ENV,ifconfig_pool_remote_ip=10.8.0.7", ">CLIENT:ENV,END")
	f.settle()
	if held := f.seats.Seats("alice"); len(held) != 1 || held[0].Address != "10.8.0.7" {
		t.Fatalf("seats = %+v, want the new session's alone", held)
	}
}

func TestLoginThatHungUpWhileItWaitedGetsNoSeat(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw", MaxSessions: 1})
	other := seats.Hold{ID: "l2tp/9#1/s4101", Account: "alice", Protocol: "l2tp"}
	f.seats.Take(other, 1, 0)
	f.loginFrom(1, "alice", "pw", "untrusted_ip=203.0.113.9")
	f.loginFrom(2, "alice", "pw", "untrusted_ip=198.51.100.7")
	f.settle()
	f.disconnect(1, 0, 0)
	f.expect(denied(1, deniedDevice))
	f.settle()
	f.seats.Release(other.ID)
	f.seats.Judge()
	f.expect("client-auth-nt 2 1")
}

func (f *fakeServer) loginFrom(cid int, username, password string, env ...string) {
	f.t.Helper()
	f.emit(fmt.Sprintf(">CLIENT:CONNECT,%d,1", cid), ">CLIENT:ENV,username="+username, ">CLIENT:ENV,password="+password)
	for _, pair := range env {
		f.emit(">CLIENT:ENV," + pair)
	}
	f.emit(">CLIENT:ENV,END")
}

func TestSameDeviceReconnectsAtOnce(t *testing.T) {
	tests := []struct {
		name          string
		first, second string
		same          bool
	}{
		{name: "same card", first: "IV_HWADDR=aa:bb:cc:00:11:22", second: "IV_HWADDR=AA:BB:CC:00:11:22", same: true},
		{name: "same name given by the panel", first: "UV_DEVICE=5f1c", second: "UV_DEVICE=5f1c", same: true},
		{name: "another card", first: "IV_HWADDR=aa:bb:cc:00:11:22", second: "IV_HWADDR=aa:bb:cc:00:11:23"},
		{name: "the address every phone answers", first: "IV_HWADDR=02:00:00:00:00:00", second: "IV_HWADDR=02:00:00:00:00:00"},
		{name: "nothing said", first: "IV_PLAT=ios", second: "IV_PLAT=ios"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFakeServer(t, User{Name: "alice", Password: "pw", MaxSessions: 1})
			f.loginFrom(1, "alice", "pw", tt.first)
			f.expect("client-auth-nt 1 1")
			f.emit(">CLIENT:ESTABLISHED,1", ">CLIENT:ENV,END")
			f.loginFrom(2, "alice", "pw", tt.second)
			if tt.same {
				f.expect("client-kill 1 HALT")
				f.expect("client-auth-nt 2 1")
				return
			}
			f.judged(6*time.Second, 1)
			f.expect(denied(2, deniedDevice))
		})
	}
}

// OpenVPN serves a client for five seconds after client-kill; by its address it goes at once.
func TestCutSessionIsDroppedOnceItHasHadTheMessage(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw"}, User{Name: "bob", Password: "pw"})
	f.loginFrom(1, "alice", "pw", "untrusted_ip=203.0.113.9", "untrusted_port=40001")
	f.expect("client-auth-nt 1 1")
	f.loginFrom(2, "bob", "pw", "untrusted_ip=203.0.113.9", "untrusted_port=40002")
	f.expect("client-auth-nt 2 1")
	f.ctl.setUsers(nil)
	f.expect("client-kill 1 RESTART")
	f.expect("client-kill 2 RESTART")
	// Bob's client left by itself: whoever has its address by now is somebody else.
	f.disconnect(2, 0, 0)
	f.expect("kill 203.0.113.9:40001")
	f.expect("kill udp:203.0.113.9:40001")
	f.settle()
}

func TestLoginThatWaitedIsRefusedWhenItsAccountWentMeanwhile(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw", MaxSessions: 1})
	l2tp := seats.Hold{ID: "l2tp/9#1/s4101", Account: "alice", Protocol: "l2tp"}
	f.seats.Take(l2tp, 1, 0)
	f.login(1, "alice", "pw")
	f.settle()
	f.ctl.setUsers(nil)
	f.seats.Release(l2tp.ID)
	f.seats.Judge()
	f.expect(denied(1, deniedLogin))
	if held := f.seats.Seats("alice"); len(held) != 0 {
		t.Fatalf("seats = %+v for a login that was refused", held)
	}
}

func TestStoppedServerTurnsItsWaitingLoginsAway(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw", MaxSessions: 1})
	f.seats.Take(seats.Hold{ID: "l2tp/9#1/s4101", Account: "alice", Protocol: "l2tp"}, 1, 0)
	f.login(1, "alice", "pw")
	f.settle()
	_ = f.conn.Close()
	<-f.ctl.done
	f.seats.Release("l2tp/9#1/s4101")
	f.seats.Judge()
	if held := f.seats.Seats("alice"); len(held) != 0 {
		t.Fatalf("seats = %+v granted to a server that is gone", held)
	}
}

// Only a user who knows the password learns what became of the account.
func TestRefusedUserIsToldWhyTheAccountIsNotServed(t *testing.T) {
	SetUnserved(func(name string) (string, string) {
		if name == "alice" {
			return "pw", seats.ReasonExpired
		}
		return "", ""
	})
	t.Cleanup(func() { unserved.Store(nil) })
	f := newFakeServer(t)
	f.login(1, "alice", "pw")
	f.expect(denied(1, deniedText[seats.ReasonExpired]))
	f.login(2, "alice", "guess")
	f.expect(denied(2, deniedLogin))
	f.login(3, "mallory", "")
	f.expect(denied(3, deniedLogin))
	var reasons []string
	for _, r := range f.seats.Refusals("alice") {
		reasons = append(reasons, r.Reason)
	}
	if want := []string{seats.ReasonLogin, seats.ReasonExpired}; !reflect.DeepEqual(reasons, want) {
		t.Fatalf("refusals = %v, want %v", reasons, want)
	}
}

func TestTrafficIsBilledOncePerByte(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw"}, User{Name: "bob", Password: "pw"})
	f.connect(1, "alice", "pw")
	f.connect(2, "bob", "pw")
	f.emit(">BYTECOUNT_CLI:1,1000,5000", ">BYTECOUNT_CLI:2,10,20", ">BYTECOUNT_CLI:9,777,777")
	f.settle()

	used, online := f.ctl.drain()
	wantUsed := map[string]usage{"alice": {up: 1000, down: 5000}, "bob": {up: 10, down: 20}}
	if !reflect.DeepEqual(used, wantUsed) {
		t.Fatalf("first drain = %+v, want %+v", used, wantUsed)
	}
	if want := []string{"alice", "bob"}; !reflect.DeepEqual(online, want) {
		t.Fatalf("online = %v, want %v", online, want)
	}

	// The counters are cumulative: only their growth, and the tail a disconnect reports, is new.
	f.emit(">BYTECOUNT_CLI:1,1500,5000")
	f.disconnect(1, 1800, 5600)
	f.settle()

	used, online = f.ctl.drain()
	wantUsed = map[string]usage{"alice": {up: 800, down: 600}}
	if !reflect.DeepEqual(used, wantUsed) {
		t.Fatalf("second drain = %+v, want %+v", used, wantUsed)
	}
	if want := []string{"bob"}; !reflect.DeepEqual(online, want) {
		t.Fatalf("online after disconnect = %v, want %v", online, want)
	}
	if used, _ = f.ctl.drain(); len(used) != 0 {
		t.Fatalf("third drain = %+v, want nothing", used)
	}
}

func TestChangedAccountsDisconnectWhatTheyNoLongerAllow(t *testing.T) {
	f := newFakeServer(t,
		User{Name: "removed", Password: "pw"},
		User{Name: "rekeyed", Password: "old"},
		User{Name: "capped", Password: "pw"},
		User{Name: "kept", Password: "pw"},
	)
	f.connect(1, "removed", "pw")
	f.connect(2, "rekeyed", "old")
	f.connect(3, "capped", "pw")
	f.connect(4, "capped", "pw")
	f.connect(5, "kept", "pw")
	f.settle()

	f.ctl.setUsers([]User{
		{Name: "rekeyed", Password: "new"},
		{Name: "capped", Password: "pw", MaxSessions: 1},
		{Name: "kept", Password: "pw"},
	})
	f.expect("client-kill 1 RESTART")
	f.expect("client-kill 2 RESTART")
	f.expect("client-kill 4 RESTART")

	// A cut session reconnects at once; the panel must already refuse it.
	f.login(6, "removed", "pw")
	f.expect(denied(6, deniedLogin))
	f.login(7, "rekeyed", "old")
	f.expect(denied(7, deniedLogin))

	_, online := f.ctl.drain()
	if want := []string{"capped", "kept"}; !reflect.DeepEqual(online, want) {
		t.Fatalf("online = %v, want %v", online, want)
	}
}

func TestServerIsReadyOnlyOnceItReportsConnected(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw"})
	f.emit(">INFO:OpenVPN Management Interface Version 5 -- type 'help' for more info")
	f.settle()
	select {
	case <-f.ctl.ready:
		t.Fatal("ready before the server reported its state")
	default:
	}

	f.emit(">STATE:1794674389,ASSIGN_IP,,10.8.0.1,,,,", ">STATE:1794674389,CONNECTED,SUCCESS,10.8.0.1,,,,")
	select {
	case <-f.ctl.ready:
	case <-time.After(3 * time.Second):
		t.Fatal("not ready after the server reported CONNECTED")
	}
}

func TestMalformedNotificationsAreIgnored(t *testing.T) {
	f := newFakeServer(t, User{Name: "alice", Password: "pw"})
	f.emit(
		">CLIENT:CONNECT,notanumber,1",
		">CLIENT:ENV,username=alice",
		">CLIENT:ENV,password=pw",
		">CLIENT:ENV,END",
		">BYTECOUNT_CLI:1,2",
		">CLIENT:ADDRESS,1,10.8.0.2,1",
		strings.Repeat("x", 1024),
	)
	f.settle()
	if used, online := f.ctl.drain(); len(used) != 0 || len(online) != 0 {
		t.Fatalf("drain = %+v %v, want nothing", used, online)
	}
}

// The speed limit polices an OpenVPN session by the address OpenVPN gave it.
func TestEstablishedSessionsReportTheirTunnelAddresses(t *testing.T) {
	changed := make(chan struct{}, 4)
	SetSessionHook(func() { changed <- struct{}{} })
	t.Cleanup(func() { SetSessionHook(nil) })
	f := newFakeServer(t, User{Name: "ali", Password: "pw"})
	f.login(1, "ali", "pw")
	f.expect("client-auth-nt 1 1")
	f.emit(">CLIENT:ESTABLISHED,1",
		">CLIENT:ENV,ifconfig_pool_remote_ip=10.8.0.6",
		">CLIENT:ENV,ifconfig_pool_remote_ip6=fd00:8::1000",
		">CLIENT:ENV,END")
	f.settle()
	want := map[string][]netip.Prefix{"ali": {netip.MustParsePrefix("10.8.0.6/32"), netip.MustParsePrefix("fd00:8::1000/128")}}
	if got := f.ctl.addresses(); !reflect.DeepEqual(got, want) {
		t.Fatalf("addresses = %v, want %v", got, want)
	}
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("no session change was signalled when the session came up")
	}
	f.emit(">CLIENT:DISCONNECT,1", ">CLIENT:ENV,bytes_received=1", ">CLIENT:ENV,bytes_sent=1", ">CLIENT:ENV,END")
	f.settle()
	if got := f.ctl.addresses(); len(got) != 0 {
		t.Fatalf("addresses after the disconnect = %v, want none", got)
	}
}
