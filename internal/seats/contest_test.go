package seats

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

// login asks for a seat that can wait and returns where the ledger's word on it lands.
func login(l *Ledger, h Hold, limit int, patience time.Duration) *string {
	verdict := new(string)
	l.Request(h, limit, 30*time.Second, patience, func(granted bool) {
		*verdict = "refused"
		if granted {
			*verdict = "granted"
		}
	})
	return verdict
}

func speaking(id, account, protocol string, k *kicks) Hold {
	h := k.hold(id, account, protocol)
	h.Speaks = true
	return h
}

// run moves the clock in the judge's own steps and calls each at every one of them.
func run(l *Ledger, c *clock, d time.Duration, each func()) {
	for range d / judgeEvery {
		c.add(judgeEvery)
		if each != nil {
			each()
		}
		l.Judge()
	}
}

func TestDeviceThatDroppedOffGetsItsSeatBackInSeconds(t *testing.T) {
	l, c := newTestLedger()
	k := &kicks{}
	l.Take(speaking("openvpn/1#1/1", "alice", "openvpn", k), 1, 0)
	c.add(3 * time.Second)
	l.Heard("openvpn/1#1/1", c.now())

	// The phone changes networks and dials again; its old session says nothing more.
	c.add(2 * time.Second)
	verdict := login(l, speaking("openvpn/1#1/2", "alice", "openvpn", k), 1, time.Minute)
	run(l, c, 21*time.Second, nil)
	if *verdict != "" || len(k.cut()) != 0 {
		t.Fatalf("after 21 s: verdict %q, cut %v; a living device could still be heard", *verdict, k.cut())
	}
	run(l, c, 2*time.Second, nil)
	if *verdict != "granted" || !reflect.DeepEqual(k.cut(), []string{"openvpn/1#1/1"}) {
		t.Fatalf("after 23 s: verdict %q, cut %v; want the dead session's seat", *verdict, k.cut())
	}
}

func TestSecondPersonIsRefusedOnceTheFirstIsHeard(t *testing.T) {
	l, c := newTestLedger()
	k := &kicks{}
	l.Take(speaking("openvpn/1#1/1", "alice", "openvpn", k), 1, 0)
	c.add(time.Minute)
	l.Heard("openvpn/1#1/1", c.now())
	verdict := login(l, speaking("l2tp/9#1/p1", "alice", "l2tp", k), 1, time.Minute)

	// Something came since the last reading, which was before the login: it proves nothing.
	last := c.now()
	c.add(3 * time.Second)
	l.Heard("openvpn/1#1/1", last)
	l.Judge()
	if *verdict != "" {
		t.Fatalf("verdict %q on what may have come before the login", *verdict)
	}
	last = c.now()
	c.add(3 * time.Second)
	l.Heard("openvpn/1#1/1", last)
	l.Judge()
	if *verdict != "refused" || len(k.cut()) != 0 {
		t.Fatalf("verdict %q, cut %v; want the second connection refused and the first left alone", *verdict, k.cut())
	}
	got := l.Refusals("Alice")
	if len(got) != 1 || got[0].Reason != ReasonUserLimit || got[0].Protocol != "l2tp" || got[0].Inbound != 0 {
		t.Fatalf("refusals = %+v", got)
	}
}

// A friend who keeps dialling must not win the seat by one lost packet of its owner.
func TestStubbornSecondPersonNeverTakesALivingDevicesSeat(t *testing.T) {
	l, c := newTestLedger()
	k := &kicks{}
	l.Take(speaking("openvpn/1#1/1", "alice", "openvpn", k), 1, 0)
	since, pings, refused := time.Duration(0), 0, 0
	verdict := login(l, speaking("openvpn/1#1/2", "alice", "openvpn", k), 1, time.Minute)
	run(l, c, 10*time.Minute, func() {
		// An idle client pings every 10 s; every third one is lost on the way.
		if since += judgeEvery; since >= 10*time.Second {
			since = 0
			if pings++; pings%3 != 0 {
				l.Heard("openvpn/1#1/1", c.now())
			}
		}
		if *verdict == "refused" {
			refused++
			verdict = login(l, speaking("openvpn/1#1/2", "alice", "openvpn", k), 1, time.Minute)
		}
	})
	if refused < 10 || len(k.cut()) != 0 {
		t.Fatalf("refused %d times, cut %v", refused, k.cut())
	}
	if got := ids(l.Seats("alice")); !reflect.DeepEqual(got, []string{"openvpn/1#1/1"}) {
		t.Fatalf("seats = %v, want the first device to keep its own", got)
	}
}

func TestSameDeviceTakesItsOwnSeatOverAtOnce(t *testing.T) {
	l, c := newTestLedger()
	k := &kicks{}
	phone := speaking("openvpn/1#1/1", "alice", "openvpn", k)
	phone.Device = "phone"
	l.Take(phone, 1, 0)
	c.add(time.Second)

	other := speaking("openvpn/1#1/2", "alice", "openvpn", k)
	other.Device = "laptop"
	if l.Take(other, 1, 0) {
		t.Fatal("another device took the living one's seat")
	}
	again := speaking("openvpn/1#1/3", "alice", "openvpn", k)
	again.Device = "phone"
	if verdict := login(l, again, 1, 0); *verdict != "granted" {
		t.Fatalf("verdict %q for the device that holds the seat", *verdict)
	}
	if got := k.cut(); !reflect.DeepEqual(got, []string{"openvpn/1#1/1"}) {
		t.Fatalf("cut %v, want the phone's older session", got)
	}

	// Were the replaced session told to dial again, two clients on one device would swap for ever.
	ended := ""
	fourth, fifth := again, again
	fourth.ID, fourth.End = "openvpn/1#1/4", func() { ended = "openvpn/1#1/4" }
	fifth.ID = "openvpn/1#1/5"
	l.Take(fourth, 1, 0)
	l.Take(fifth, 1, 0)
	if ended != fourth.ID || slices.Contains(k.cut(), fourth.ID) {
		t.Fatalf("ended %q, kicked %v; want the replaced connection ended for good", ended, k.cut())
	}
}

func TestReconnectingDeviceLeavesNoSecondSeatUnderAHigherLimit(t *testing.T) {
	l, _ := newTestLedger()
	k := &kicks{}
	for _, id := range []string{"openvpn/1#1/1", "openvpn/1#1/2"} {
		h := speaking(id, "alice", "openvpn", k)
		h.Device = "phone"
		if !l.Take(h, 2, 0) {
			t.Fatalf("%s refused", id)
		}
	}
	tablet := speaking("l2tp/9#1/s1", "alice", "l2tp", k)
	if !l.Take(tablet, 2, 0) {
		t.Fatal("the second person was refused: the phone's dead session still held a seat")
	}
}

func TestLoginThatNeverFinishedDoesNotKeepTheNextOneOut(t *testing.T) {
	l, c := newTestLedger()
	k := &kicks{}
	l.Take(speaking("openvpn/1#1/1", "alice", "openvpn", k), 1, 90*time.Second)
	c.add(5 * time.Second)
	verdict := login(l, speaking("openvpn/1#1/2", "alice", "openvpn", k), 1, time.Minute)
	run(l, c, unfinished-5*time.Second, nil)
	if *verdict != "granted" {
		t.Fatalf("verdict %q %s after a login that never became a session", *verdict, unfinished)
	}
}

func TestQuietWireGuardPeerIsAskedBeforeItsSeatGoes(t *testing.T) {
	l, c := newTestLedger()
	k := &kicks{}
	var asked []string
	l.ask = func(address string) bool {
		asked = append(asked, address)
		return false
	}
	l.Take(k.hold("wireguard/3#1/k", "alice", "wireguard"), 1, 0)
	l.Confirm("wireguard/3#1/k", "10.0.0.2")

	// Idle WireGuard speaks every 25 s at best: silence alone proves nothing.
	c.add(40 * time.Second)
	if l.Others("alice", "") != 1 {
		t.Fatal("a WireGuard seat was given up for dead without a question")
	}
	verdict := login(l, speaking("openvpn/1#1/1", "alice", "openvpn", k), 1, time.Minute)
	run(l, c, 11*time.Second, nil)
	if len(asked) < 3 || asked[0] != "10.0.0.2" {
		t.Fatalf("asked %v, want the peer's address several times over", asked)
	}
	l.Heard("wireguard/3#1/k", c.now())
	l.Judge()
	if *verdict != "refused" {
		t.Fatalf("verdict %q after the peer answered", *verdict)
	}

	// The same person then leaves WireGuard for OpenVPN.
	c.add(time.Second)
	verdict = login(l, speaking("openvpn/1#1/2", "alice", "openvpn", k), 1, time.Minute)
	run(l, c, stoppedAnswering, nil)
	if *verdict != "granted" || !slices.Contains(k.cut(), "wireguard/3#1/k") {
		t.Fatalf("verdict %q, cut %v once the peer stopped answering", *verdict, k.cut())
	}
}

func TestTwoLoginsWaitingAreServedInTheirOrder(t *testing.T) {
	l, c := newTestLedger()
	k := &kicks{}
	l.Take(speaking("openvpn/1#1/1", "alice", "openvpn", k), 1, 0)
	first := login(l, speaking("openvpn/1#1/2", "alice", "openvpn", k), 1, 25*time.Second)
	second := login(l, speaking("openvpn/1#1/3", "alice", "openvpn", k), 1, 25*time.Second)
	c.add(time.Second)
	l.Release("openvpn/1#1/1")
	l.Judge()
	if *first != "granted" || *second != "" {
		t.Fatalf("first %q, second %q; one seat goes to the login that came first", *first, *second)
	}
	l.Confirm("openvpn/1#1/2", "10.8.0.6")
	c.add(3 * time.Second)
	l.Heard("openvpn/1#1/2", c.now())
	l.Judge()
	if *second != "refused" {
		t.Fatalf("second %q while the first one's session is alive", *second)
	}
}

func TestContestIsForgottenOnceNobodyWantsTheSeat(t *testing.T) {
	l, c := newTestLedger()
	l.Take(Hold{ID: "wireguard/3#1/k", Account: "alice", Protocol: "wireguard"}, 1, 0)
	l.Claim(Hold{ID: "wireguard/4#1/k", Account: "alice", Protocol: "wireguard", Inbound: 4}, 1, ReasonUserLimit)
	if !l.Judge() {
		t.Fatal("nothing to follow right after a claim")
	}
	c.add(contestTTL + time.Second)
	l.Judge()
	if l.Judge() {
		t.Fatal("the contest is still followed after nobody claimed the seat for its lifetime")
	}
	if l.Others("alice", "") != 1 {
		t.Fatal("the seat counts as dead although its device was only asked long ago")
	}
}

func TestRaisedLimitIsTheOneReported(t *testing.T) {
	l, _ := newTestLedger()
	l.Take(Hold{ID: "openvpn/1#1/1", Account: "alice"}, 1, 0)
	l.Limit("alice", 2)
	if got := l.Report().Seats[0].Limit; got != 2 {
		t.Fatalf("the seat still reports limit %d; the master would hold alice to it", got)
	}
	l.Limit("alice", 0)
	if got := l.Report().Seats[0].Limit; got != 0 {
		t.Fatalf("the seat still reports limit %d after it was lifted", got)
	}
}

func TestLoweredLimitCutsADeadDeviceBeforeALivingOne(t *testing.T) {
	l, c := newTestLedger()
	k := &kicks{}
	l.Take(speaking("dead", "alice", "openvpn", k), 2, 0)
	c.add(silence)
	l.Take(speaking("alive", "alice", "openvpn", k), 2, 0)
	l.Limit("alice", 1)
	if got := k.cut(); !reflect.DeepEqual(got, []string{"dead"}) {
		t.Fatalf("cut %v, want the connection nobody is behind", got)
	}
}

func TestEndCutsForGood(t *testing.T) {
	l, _ := newTestLedger()
	k := &kicks{}
	ended := ""
	h := k.hold("openvpn/1#1/1", "alice", "openvpn")
	h.End = func() { ended = h.ID }
	l.Take(h, 1, 0)
	if !l.End(h.ID) || ended != h.ID || len(k.cut()) != 0 || len(l.Seats("alice")) != 0 {
		t.Fatalf("ended %q, kicked %v, seats %+v", ended, k.cut(), l.Seats("alice"))
	}
	if l.End(h.ID) {
		t.Fatal("a seat that is gone was ended")
	}
}

func TestRefusalsCountARetryOnceAndForgetOldOnes(t *testing.T) {
	l, c := newTestLedger()
	for range 3 {
		l.Refuse(Refusal{Account: "alice", Protocol: "openvpn", Inbound: 1, Reason: ReasonLogin})
		c.add(time.Minute)
	}
	l.Refuse(Refusal{Account: "alice", Protocol: "l2tp", Inbound: 9, Reason: ReasonLogin})
	got := l.Refusals("alice")
	if len(got) != 2 || got[0].Protocol != "l2tp" || got[1].Count != 3 || got[1].Last.Sub(got[1].First) != 2*time.Minute {
		t.Fatalf("refusals = %+v", got)
	}
	for range refusalsKept {
		c.add(time.Millisecond)
		l.Refuse(Refusal{Account: c.now().String(), Reason: ReasonLogin})
	}
	if got := l.Refusals("alice"); len(got) != 0 {
		t.Fatalf("%d refusals kept past the log's size", len(got))
	}
	l.Refuse(Refusal{Account: "bob", Reason: ReasonLogin})
	c.add(refusalTTL)
	if got := l.Refusals("bob"); len(got) != 0 {
		t.Fatalf("a refusal a day old is still shown: %+v", got)
	}
}

// A session's last packets before it died can surface in a later reading; the question comes
// only after a first reading, and what that one shows is not an answer.
func TestCountersAreReadBeforeTheDeviceIsAsked(t *testing.T) {
	l, c := newTestLedger()
	var order []string
	l.ask = func(string) bool {
		order = append(order, "ask")
		return false
	}
	h := Hold{ID: "openvpn/1#1/1", Account: "alice", Protocol: "openvpn", Speaks: true, Look: func() { order = append(order, "look") }}
	l.Take(h, 1, 0)
	l.Confirm(h.ID, "10.8.0.6")
	c.add(time.Minute)
	l.Heard(h.ID, c.now())
	login(l, Hold{ID: "openvpn/1#1/2", Account: "alice", Protocol: "openvpn"}, 1, time.Minute)
	for range 3 {
		l.Judge()
		c.add(judgeEvery)
	}
	want := []string{"look", "ask", "look"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}

	// The device answers; a login ten seconds on, in the same contest, asks it again right away.
	l.Heard(h.ID, c.now())
	l.Judge()
	c.add(10 * time.Second)
	l.Heard(h.ID, c.now())
	order = nil
	login(l, Hold{ID: "openvpn/1#1/3", Account: "alice", Protocol: "openvpn"}, 1, time.Minute)
	for range 3 {
		c.add(judgeEvery)
		l.Judge()
	}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("order for a later login = %v, want %v", order, want)
	}
}

// WireGuard has no login to refuse: a device that knocks is only written down, and once.
func TestKnockIsLoggedAsRefusedOnceTheHolderIsHeard(t *testing.T) {
	l, c := newTestLedger()
	l.Take(Hold{ID: "wireguard/3#1/k", Account: "alice", Protocol: "wireguard", Inbound: 3}, 1, 0)
	knock := func(id, reason string, inbound int) {
		l.Claim(Hold{ID: id, Account: "alice", Protocol: "wireguard", Inbound: inbound, Remote: "203.0.113.9:4000"}, 1, reason)
	}
	knock("wireguard/4#1/k", ReasonUserLimit, 4)
	knock("wireguard/3#1/k", ReasonSharedKey, 3)
	// Bob knocked too, and has his seat by the time his claim is looked at.
	l.Claim(Hold{ID: "wireguard/3#1/b", Account: "bob", Protocol: "wireguard", Inbound: 3}, 1, ReasonUserLimit)
	l.Take(Hold{ID: "wireguard/3#1/b", Account: "bob", Protocol: "wireguard", Inbound: 3}, 1, 0)
	run(l, c, 5*time.Second, nil)
	if got := l.Refusals("alice"); len(got) != 0 {
		t.Fatalf("refusals = %+v before the holder was heard", got)
	}
	l.Heard("wireguard/3#1/k", c.now())
	l.Judge()
	for range 6 {
		c.add(5 * time.Second)
		knock("wireguard/4#1/k", ReasonUserLimit, 4)
		l.Heard("wireguard/3#1/k", c.now())
		l.Judge()
	}
	l.Heard("wireguard/3#1/b", c.now())
	l.Judge()
	if got := l.Refusals("bob"); len(got) != 0 {
		t.Fatalf("refusals = %+v for a device that was let in", got)
	}
	got := l.Refusals("alice")
	if len(got) != 2 || got[0].Count != 1 || got[1].Count != 1 || got[0].Reason == got[1].Reason {
		t.Fatalf("refusals = %+v, want the two knocks, each once", got)
	}
	if held := ids(l.Seats("alice")); !reflect.DeepEqual(held, []string{"wireguard/3#1/k"}) {
		t.Fatalf("seats = %v: a knock took one", held)
	}
}

// Most systems answer a question at once. One that did and has gone silent is dead sooner,
// and one that still does settles a login right away.
func TestDeviceThatAnswersAtOnceIsJudgedSooner(t *testing.T) {
	l, c := newTestLedger()
	k := &kicks{}
	answers := true
	l.ask = func(string) bool { return answers }
	l.Take(k.hold("wireguard/3#1/k", "alice", "wireguard"), 1, 0)
	l.Confirm("wireguard/3#1/k", "10.0.0.2")
	c.add(time.Minute)
	verdict := login(l, speaking("openvpn/1#1/1", "alice", "openvpn", k), 1, time.Minute)
	run(l, c, 2*time.Second, nil)
	if *verdict != "refused" {
		t.Fatalf("verdict %q two seconds after a device that answers was asked", *verdict)
	}

	c.add(contestTTL + time.Second)
	l.Judge()
	answers = false
	verdict = login(l, speaking("openvpn/1#1/2", "alice", "openvpn", k), 1, time.Minute)
	run(l, c, unprompt-time.Second, nil)
	if *verdict != "" {
		t.Fatalf("verdict %q before the device missed its last question", *verdict)
	}
	run(l, c, 2*time.Second, nil)
	if *verdict != "granted" {
		t.Fatalf("verdict %q %s after the device stopped answering", *verdict, unprompt)
	}

	// The same in a contest that outlasted many answers, as with a second device that keeps knocking.
	answers = true
	l.Confirm("openvpn/1#1/2", "10.8.0.6")
	knock := func() {
		l.Claim(Hold{ID: "wireguard/3#1/k", Account: "alice", Protocol: "wireguard"}, 1, ReasonUserLimit)
	}
	run(l, c, time.Minute, knock)
	answers = false
	run(l, c, quietFor+unprompt+time.Second, knock)
	if !l.Dead("openvpn/1#1/2") {
		t.Fatal("a device that stopped answering is still taken for alive")
	}
}

func TestQuestionIsAnsweredByASystemWhosePortIsClosed(t *testing.T) {
	if !Ask("127.0.0.1") {
		t.Fatal("this host did not answer a question to itself")
	}
}
