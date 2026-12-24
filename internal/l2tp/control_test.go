package l2tp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

// fakeHost stands in for the kernel and the process table behind the sessions.
type fakeHost struct {
	mu       sync.Mutex
	counters map[string][2]int64
	dead     map[int]bool
	killed   []int
	// echoes is what each pppd has read of its link's own packets.
	echoes map[int]int64
	clock  time.Time
}

func (h *fakeHost) pass(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clock = h.clock.Add(d)
}

func (h *fakeHost) echo(pid int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.echoes[pid] += 8
}

func (h *fakeHost) set(ifname string, rx, tx int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.counters[ifname] = [2]int64{rx, tx}
}

func (h *fakeHost) killedPIDs() []int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.killed)
}

func testControl(t *testing.T, users ...User) (*control, *fakeHost, string) {
	t.Helper()
	host := &fakeHost{counters: map[string][2]int64{}, dead: map[int]bool{}, echoes: map[int]int64{}, clock: time.Unix(1_800_000_000, 0)}
	socket := filepath.Join(t.TempDir(), "control.sock")
	ctl, err := newControl(socket, 9, users)
	if err != nil {
		t.Fatalf("newControl: %v", err)
	}
	ctl.counters = func(ifname string) (int64, int64, bool) {
		host.mu.Lock()
		defer host.mu.Unlock()
		c, ok := host.counters[ifname]
		return c[0], c[1], ok
	}
	ctl.control = func(pid int) (int64, bool) {
		host.mu.Lock()
		defer host.mu.Unlock()
		return host.echoes[pid], true
	}
	ctl.alive = func(pid int) bool {
		host.mu.Lock()
		defer host.mu.Unlock()
		return !host.dead[pid]
	}
	ctl.kill = func(pid int) {
		host.mu.Lock()
		defer host.mu.Unlock()
		host.killed = append(host.killed, pid)
	}
	ctl.now = func() time.Time {
		host.mu.Lock()
		defer host.mu.Unlock()
		return host.clock
	}
	ctl.seats = seats.New(ctl.now)
	go ctl.serve()
	t.Cleanup(ctl.close)
	return ctl, host, socket
}

// login is what pppd's winbind plugin writes for an MS-CHAPv2 login, with the
// RFC 2759 vectors of the password "clientPass".
func login(user string, extra ...string) string {
	lines := []string{"Username:: " + base64.StdEncoding.EncodeToString([]byte(user))}
	lines = append(lines, extra...)
	lines = append(lines, "Request-User-Session-Key: yes", "LANMAN-Challenge: "+rfcChallengeHash, "NT-response: "+rfcNTResponse, ".")
	return strings.Join(lines, "\n") + "\n"
}

func answerTo(t *testing.T, socket, request string) string {
	t.Helper()
	var out bytes.Buffer
	RunAuthHelper(socket, strings.NewReader(request), &out)
	return out.String()
}

// answerLater is answerTo for a login that has to wait: the clock moves in half seconds, with
// each called at every one, until the ledger decides. It returns how long that took.
func answerLater(t *testing.T, ctl *control, host *fakeHost, socket, request string, each func(waited time.Duration)) (string, time.Duration) {
	t.Helper()
	answer := make(chan string, 1)
	go func() {
		var out bytes.Buffer
		RunAuthHelper(socket, strings.NewReader(request), &out)
		answer <- out.String()
	}()
	for ctl.seats.Report().Claims == nil {
		select {
		case got := <-answer:
			return got, 0
		case <-time.After(time.Millisecond):
		}
	}
	waited := time.Duration(0)
	for waited < 2*loginPatience {
		host.pass(500 * time.Millisecond)
		waited += 500 * time.Millisecond
		if each != nil {
			each(waited)
		}
		ctl.watch()
		ctl.seats.Judge()
		select {
		case got := <-answer:
			return got, waited
		case <-time.After(2 * time.Millisecond):
		}
	}
	t.Fatal("the login was never decided")
	return "", 0
}

func hook(t *testing.T, socket, event, user string, pid int, ifname string, extraEnv map[string]string) {
	t.Helper()
	env := map[string]string{"PEERNAME": user, "PPPD_PID": "0"}
	if pid > 0 {
		env["PPPD_PID"] = strconv.Itoa(pid)
	}
	for k, v := range extraEnv {
		env[k] = v
	}
	if code := RunHook(event, socket, []string{ifname, "10.9.0.2", "203.0.113.9"}, func(key string) string { return env[key] }); code != 0 {
		t.Fatalf("hook %s exited %d", event, code)
	}
}

const (
	granted = "Authenticated: Yes\nUser-session-key: " + rfcPasswordHashHash + "\n.\n"
	refused = "Authenticated: No\nAuthentication-Error: Access denied\n.\n"
)

func TestLoginIsDecidedByThePanelsAccounts(t *testing.T) {
	_, _, socket := testControl(t, User{Name: "alice", Password: "clientPass"}, User{Name: "bob", Password: "another"})
	tests := map[string]struct {
		request, want string
	}{
		"the right password":             {login("alice"), granted},
		"name typed in another case":     {login("ALICE"), granted},
		"a Windows domain is left out":   {login("alice", "NT-Domain:: "+base64.StdEncoding.EncodeToString([]byte("WORKGROUP"))), granted},
		"the wrong password":             {login("bob"), refused},
		"an account that does not exist": {login("mallory"), refused},
		"a plain-text login":             {"Full-Username:: " + base64.StdEncoding.EncodeToString([]byte("alice")) + "\nPassword:: " + base64.StdEncoding.EncodeToString([]byte("clientPass")) + "\n.\n", refused},
		"a request cut short":            {"Username:: YWxpY2U=\n", refused},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := answerTo(t, socket, tt.request); got != tt.want {
				t.Fatalf("answer:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func TestHelperRefusesWhenThePanelIsNotThere(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nobody.sock")
	want := "Authenticated: No\nAuthentication-Error: The panel is not answering\n.\n"
	if got := answerTo(t, missing, login("alice")); got != want {
		t.Fatalf("answer:\n%s\nwant:\n%s", got, want)
	}
}

func TestDeviceLimitCountsSessionsAndLoginsOnTheirWay(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "alice", Password: "clientPass", MaxSessions: 1})

	if got := answerTo(t, socket, login("alice")); got != granted {
		t.Fatalf("first device: %s", got)
	}
	// The first device is still negotiating: its login already holds the seat, and is up a second on.
	got, _ := answerLater(t, ctl, host, socket, login("alice"), func(waited time.Duration) {
		if waited == time.Second {
			hook(t, socket, "up", "alice", 4101, "ppp0", nil)
		}
		if waited%(3*time.Second) == 0 {
			host.echo(4101)
		}
	})
	if got != tooMany {
		t.Fatalf("second device while the first is connecting: %s", got)
	}
	// Idle, the first device answers pppd's echo every ten seconds and nothing else.
	got, took := answerLater(t, ctl, host, socket, login("alice"), func(waited time.Duration) {
		if waited == 7*time.Second {
			host.echo(4101)
		}
	})
	if got != tooMany || took > 8*time.Second {
		t.Fatalf("second device while the first is connected, after %s: %s", took, got)
	}
	hook(t, socket, "down", "alice", 4101, "ppp0", nil)
	if got := answerTo(t, socket, login("alice")); got != granted {
		t.Fatalf("after the first device left: %s", got)
	}
	// A login that never became a session gives its seat back.
	if got, took := answerLater(t, ctl, host, socket, login("alice"), nil); got != granted || took > 13*time.Second {
		t.Fatalf("after an abandoned login, %s on: %s", took, got)
	}
}

func TestDeviceThatDialsAgainIsLetInOnceItsOldLinkIsSilent(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "alice", Password: "clientPass", MaxSessions: 1})
	answerTo(t, socket, login("alice"))
	hook(t, socket, "up", "alice", 4101, "ppp0", nil)
	host.pass(6 * time.Second)
	ctl.watch()
	host.pass(6 * time.Second)

	// pppd itself gives a silent link up only after 30 to 40 s.
	got, took := answerLater(t, ctl, host, socket, login("alice"), nil)
	if got != granted || took > loginPatience {
		t.Fatalf("after %s: %s", took, got)
	}
	if killed := host.killedPIDs(); !slices.Equal(killed, []int{4101}) {
		t.Fatalf("killed %v, want the dead link's pppd", killed)
	}
}

// pppd does not end its helper while that waits for the panel's word, so the panel learns that a
// call is over from the next one alone. The link of that one was cut as soon as it was up.
func TestNextCallFromTheSameAddressTakesOver(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "alice", Password: "clientPass", MaxSessions: 1})
	call := func() chan reply {
		answered := make(chan reply, 1)
		go func() {
			got, err := ask(socket, request{Op: "auth", User: "alice", Challenge: rfcChallengeHash, Response: rfcNTResponse, Peer: "203.0.113.9"})
			if err != nil {
				got.Error = err.Error()
			}
			answered <- got
		}()
		return answered
	}
	if got := <-call(); !got.OK {
		t.Fatalf("first login: %+v", got)
	}
	hook(t, socket, "up", "alice", 4101, "ppp0", nil)
	given := call()
	for ctl.seats.Report().Claims == nil {
		time.Sleep(time.Millisecond)
	}
	next := call()
	if got := <-given; got.OK {
		t.Fatal("the call that was given up got the seat")
	}
	ctl.seats.Release(ctl.sessionSeat(4101).ID)
	ctl.seats.Judge()
	if got := <-next; !got.OK {
		t.Fatalf("the call that waits was refused: %+v", got)
	}
	hook(t, socket, "up", "alice", 4103, "ppp2", nil)
	if killed := host.killedPIDs(); len(killed) != 0 {
		t.Fatalf("killed %v, want the new link left alone", killed)
	}
}

func TestLinkIsNotTakenForThatOfALoginWhoseSeatIsGone(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "alice", Password: "clientPass", MaxSessions: 1})
	answerTo(t, socket, login("alice"))
	// Its link never comes, and after a while the next login has the seat.
	if got, took := answerLater(t, ctl, host, socket, login("alice"), nil); got != granted || took > 13*time.Second {
		t.Fatalf("after %s: %s", took, got)
	}
	hook(t, socket, "up", "alice", 4102, "ppp1", nil)
	if killed := host.killedPIDs(); len(killed) != 0 {
		t.Fatalf("killed %v: the link was matched to the login that lost its seat", killed)
	}
	if held := ctl.seats.Seats("alice"); len(held) != 1 || held[0].Pending {
		t.Fatalf("seats = %+v, want the link's", held)
	}
}

func TestCallerAddressIsWhatXl2tpdTellsPppd(t *testing.T) {
	files := map[string]string{
		"/proc/30/cmdline": "/bin/sh\x00-c\x00manifold l2tp-auth /x.sock\x00", "/proc/30/status": "Name:\tsh\nPPid:\t20\nUid:\t0\n",
		"/proc/20/cmdline": "/usr/sbin/pppd\x00plugin\x00pppol2tp.so\x00ipparam\x00203.0.113.9\x0010.9.0.1:10.9.0.2\x00", "/proc/20/status": "PPid:\t10\n",
		"/proc/40/cmdline": "/usr/sbin/pppd\x00nodetach\x00", "/proc/50/cmdline": "bash\x00", "/proc/50/status": "Name:\tbash\nPPid:\t1\n",
	}
	read := func(path string) ([]byte, error) {
		if text, ok := files[path]; ok {
			return []byte(text), nil
		}
		return nil, os.ErrNotExist
	}
	for pid, want := range map[int]string{30: "203.0.113.9", 20: "203.0.113.9", 40: "", 50: "", 60: ""} {
		if got := callerAddress(pid, read); got != want {
			t.Errorf("caller of %d = %q, want %q", pid, got, want)
		}
	}
}

// A login whose helper is gone got the seat all the same, and the next call of the same phone
// waited for a link that never came.
func TestLoginWhoseCallEndedIsForgotten(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "alice", Password: "clientPass", MaxSessions: 1})
	answerTo(t, socket, login("alice"))
	hook(t, socket, "up", "alice", 4101, "ppp0", nil)
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	ask, _ := json.Marshal(request{Op: "auth", User: "alice", Challenge: rfcChallengeHash, Response: rfcNTResponse})
	if _, err := conn.Write(append(ask, '\n')); err != nil {
		t.Fatal(err)
	}
	for ctl.seats.Report().Claims == nil {
		time.Sleep(time.Millisecond)
	}
	conn.Close()
	// The link it waited behind ends too, with the next call already there.
	answer := make(chan string, 1)
	go func() { answer <- answerTo(t, socket, login("alice")) }()
	time.Sleep(50 * time.Millisecond)
	host.pass(time.Second)
	ctl.seats.Release(ctl.sessionSeat(4101).ID)
	ctl.seats.Judge()
	select {
	case got := <-answer:
		if got != granted {
			t.Fatalf("the call that waits was told: %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the seat went to the call that had ended")
	}
	if got := ctl.seats.Refusals("alice"); len(got) != 0 {
		t.Fatalf("refusals = %+v for a client that hung up", got)
	}
}

func TestLinkIsNotTakenForDeadWherePppdCannotBeRead(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "alice", Password: "clientPass", MaxSessions: 1})
	answerTo(t, socket, login("alice"))
	hook(t, socket, "up", "alice", 4101, "ppp0", nil)
	ctl.control = func(int) (int64, bool) { return 0, false }
	for range 40 {
		host.pass(time.Second)
		ctl.watch()
	}
	if n := ctl.seats.Others("alice", ""); n != 1 {
		t.Fatalf("an idle link counts %d times, want once: nothing says it is dead", n)
	}
}

func TestRefusalNamesWhyTheAccountIsNotServed(t *testing.T) {
	SetUnserved(func(name string) (string, string) {
		return map[string]string{"alice": "clientPass", "bob": "another"}[name], seats.ReasonQuota
	})
	t.Cleanup(func() { unserved.Store(nil) })
	ctl, _, socket := testControl(t)
	for _, name := range []string{"alice", "bob"} {
		if got := answerTo(t, socket, login(name)); got != refused {
			t.Fatalf("%s: %s", name, got)
		}
	}
	// Bob's password does not match: what became of his account is not the reason.
	for name, want := range map[string]string{"alice": seats.ReasonQuota, "bob": seats.ReasonLogin} {
		if got := ctl.seats.Refusals(name); len(got) != 1 || got[0].Reason != want {
			t.Fatalf("%s: refusals = %+v, want %s", name, got, want)
		}
	}
}

func TestTrafficIsBilledFromTheInterfaceAndFromTheLastWordOfPppd(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "alice", Password: "clientPass"}, User{Name: "bob", Password: "another"})
	hook(t, socket, "up", `WORKGROUP\Alice`, 4101, "ppp0", nil)
	hook(t, socket, "up", "bob", 4102, "ppp1", nil)
	host.set("ppp0", 1000, 5000)
	host.set("ppp1", 10, 20)

	used, online := ctl.drain()
	if used["alice"] != (usage{up: 1000, down: 5000}) || used["bob"] != (usage{up: 10, down: 20}) {
		t.Fatalf("first reading = %+v", used)
	}
	slices.Sort(online)
	if !slices.Equal(online, []string{"alice", "bob"}) {
		t.Fatalf("online = %v", online)
	}

	host.set("ppp0", 1500, 5000)
	if used, _ := ctl.drain(); len(used) != 1 || used["alice"] != (usage{up: 500}) {
		t.Fatalf("second reading = %+v, want only alice's 500 new bytes up", used)
	}

	// pppd counts what it sent to the peer, which is the account's download.
	hook(t, socket, "down", "alice", 4101, "ppp0", map[string]string{"BYTES_RCVD": "2000", "BYTES_SENT": "6000"})
	used, online = ctl.drain()
	if used["alice"] != (usage{up: 500, down: 1000}) || !slices.Equal(online, []string{"bob"}) {
		t.Fatalf("after alice left: used %+v online %v", used, online)
	}
	if used, _ := ctl.drain(); len(used) != 0 {
		t.Fatalf("bytes billed twice: %+v", used)
	}
}

func TestSessionsOfAccountsThePanelNoLongerServesAreCut(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "alice", Password: "clientPass"}, User{Name: "bob", Password: "another"})
	hook(t, socket, "up", "alice", 4101, "ppp0", nil)
	hook(t, socket, "up", "bob", 4102, "ppp1", nil)

	ctl.setUsers([]User{{Name: "bob", Password: "another"}})
	if got := host.killedPIDs(); !slices.Equal(got, []int{4101}) {
		t.Fatalf("killed %v, want only alice's pppd 4101", got)
	}
	if got := answerTo(t, socket, login("alice")); got != refused {
		t.Fatalf("a removed account still logs in: %s", got)
	}

	// A session that slips in for an account that is gone is cut as it comes up.
	hook(t, socket, "up", "alice", 4103, "ppp2", nil)
	if got := host.killedPIDs(); !slices.Equal(got, []int{4101, 4103}) {
		t.Fatalf("killed %v, want 4101 and 4103", got)
	}
}

func TestSessionWhoseProcessDiedSilentlyIsForgotten(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "alice", Password: "clientPass", MaxSessions: 1})
	hook(t, socket, "up", "alice", 4101, "ppp0", nil)
	host.set("ppp0", 100, 100)
	ctl.drain()

	// pppd was killed hard: no ip-down, and ppp0 now belongs to somebody else's session.
	host.mu.Lock()
	host.dead[4101] = true
	host.mu.Unlock()
	host.set("ppp0", 900_000, 900_000)
	used, online := ctl.drain()
	if len(used) != 0 || len(online) != 0 {
		t.Fatalf("billed %+v, online %v for a session that is gone", used, online)
	}
	if got := answerTo(t, socket, login("alice")); got != granted {
		t.Fatalf("the dead session still holds the account's only seat: %s", got)
	}
}

// The speed limit polices an L2TP session by its ppp interface, only while pppd lives.
func TestLiveSessionsReportTheirInterfaces(t *testing.T) {
	changed := make(chan struct{}, 4)
	SetSessionHook(func() { changed <- struct{}{} })
	t.Cleanup(func() { SetSessionHook(nil) })
	ctl, host, socket := testControl(t, User{Name: "Alice", Password: "clientPass"})
	hook(t, socket, "up", "alice", 4101, "ppp0", nil)
	hook(t, socket, "up", "alice", 4102, "ppp1", nil)
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("no session change was signalled when the link came up")
	}
	got := ctl.interfaces()["Alice"]
	slices.Sort(got)
	if !slices.Equal(got, []string{"ppp0", "ppp1"}) {
		t.Fatalf("interfaces = %v, want ppp0 and ppp1 under the account's own name", ctl.interfaces())
	}
	host.mu.Lock()
	host.dead[4102] = true
	host.mu.Unlock()
	if got := ctl.interfaces()["Alice"]; !slices.Equal(got, []string{"ppp0"}) {
		t.Fatalf("interfaces = %v after pppd 4102 died, want only ppp0", got)
	}
}

const tooMany = "Authenticated: No\nAuthentication-Error: This account is connected on its maximum number of devices\n.\n"

func TestSeatHeldOnAnotherProtocolRefusesTheL2TPLogin(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "Alice", Password: "clientPass", MaxSessions: 1})
	openvpn := seats.Hold{ID: "openvpn/1#1/7", Account: "Alice", Protocol: "openvpn", Inbound: 1}
	ctl.seats.Take(openvpn, 1, 0)
	last := ctl.now()
	got, _ := answerLater(t, ctl, host, socket, login("alice"), func(time.Duration) {
		ctl.seats.Heard(openvpn.ID, last)
		last = ctl.now()
	})
	if got != tooMany {
		t.Fatalf("logged in beside the account's OpenVPN session: %s", got)
	}

	ctl.seats.Release(openvpn.ID)
	if got := answerTo(t, socket, login("alice")); got != granted {
		t.Fatalf("refused with nothing else connected: %s", got)
	}
	hook(t, socket, "up", "alice", 4101, "ppp0", nil)
	if ctl.seats.Take(openvpn, 1, 0) {
		t.Fatal("OpenVPN was let in beside the account's L2TP session")
	}
	held := ctl.seats.Seats("Alice")
	if len(held) != 1 || held[0].Protocol != "l2tp" || held[0].Inbound != 9 || held[0].Address != "10.9.0.2" || held[0].Pending {
		t.Fatalf("seats = %+v, want the L2TP session with its address", held)
	}

	hook(t, socket, "down", "alice", 4101, "ppp0", nil)
	if !ctl.seats.Take(openvpn, 1, 0) {
		t.Fatal("the L2TP session kept its seat after it ended")
	}
}

func TestSessionThatComesUpWithoutASeatIsCutWhenTheAccountIsFull(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "alice", Password: "clientPass", MaxSessions: 1})
	if got := answerTo(t, socket, login("alice")); got != granted {
		t.Fatalf("first login: %s", got)
	}
	// The link is slow: the login's seat lapses and the account's OpenVPN connection takes it.
	host.mu.Lock()
	host.clock = host.clock.Add(2 * pendingLoginTTL)
	host.mu.Unlock()
	ctl.seats.Take(seats.Hold{ID: "openvpn/1#1/7", Account: "alice", Protocol: "openvpn"}, 1, 0)

	hook(t, socket, "up", "alice", 4101, "ppp0", nil)
	if got := host.killedPIDs(); !slices.Equal(got, []int{4101}) {
		t.Fatalf("killed %v, want the session that found no seat", got)
	}
	if _, online := ctl.drain(); len(online) != 0 {
		t.Fatalf("online = %v", online)
	}
}

func TestLoweredLimitCutsL2TPWhenAnotherProtocolWasFirst(t *testing.T) {
	ctl, host, socket := testControl(t, User{Name: "alice", Password: "clientPass", MaxSessions: 2})
	ctl.seats.Take(seats.Hold{ID: "openvpn/1#1/7", Account: "alice", Protocol: "openvpn"}, 2, 0)
	host.mu.Lock()
	host.clock = host.clock.Add(time.Second)
	host.mu.Unlock()
	hook(t, socket, "up", "alice", 4101, "ppp0", nil)

	ctl.setUsers([]User{{Name: "alice", Password: "clientPass", MaxSessions: 1}})
	if got := host.killedPIDs(); !slices.Equal(got, []int{4101}) {
		t.Fatalf("killed %v, want the newer L2TP session", got)
	}
}

func TestStoppedL2TPServerGivesItsSeatsBack(t *testing.T) {
	ctl, _, socket := testControl(t, User{Name: "alice", Password: "clientPass", MaxSessions: 1})
	hook(t, socket, "up", "alice", 4101, "ppp0", nil)
	ctl.close()
	if held := ctl.seats.Seats("alice"); len(held) != 0 {
		t.Fatalf("seats = %+v after the server went away", held)
	}
}
