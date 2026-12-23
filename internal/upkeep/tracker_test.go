package upkeep

import (
	"errors"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestTracker() (*Tracker, *clock) {
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	tr := New()
	tr.now = c.now
	return tr, c
}

// Catches a server that cannot start being started again on every tick for ever.
func TestAServerThatKeepsFailingIsTriedLessAndLessOften(t *testing.T) {
	tr, c := newTestTracker()
	var gaps []time.Duration
	for range 7 {
		if !tr.Due(4, "cfg") {
			t.Fatal("not due when its delay had passed")
		}
		tr.Failed(4, "cfg", errors.New("port taken"))
		waited := time.Duration(0)
		for !tr.Due(4, "cfg") {
			c.advance(time.Second)
			waited += time.Second
		}
		gaps = append(gaps, waited)
	}
	want := []time.Duration{0, 10, 20, 40, 60, 60, 60}
	for i, w := range want {
		if gaps[i] != w*time.Second {
			t.Fatalf("waits between attempts = %v, want %v seconds", gaps, want)
		}
	}
}

// Catches an admin's fix having to wait out the delay the broken settings earned.
func TestChangedSettingsAreTriedAtOnce(t *testing.T) {
	tr, _ := newTestTracker()
	for range 5 {
		tr.Failed(4, "port 1194", errors.New("port taken"))
	}
	if tr.Due(4, "port 1194") {
		t.Fatal("the unchanged settings are due right after five failures")
	}
	if !tr.Due(4, "port 1195") {
		t.Fatal("the changed settings must wait for the old ones' delay")
	}
	tr.Failed(4, "port 1195", errors.New("port taken too"))
	if got := tr.Failures()[0].Attempts; got != 1 {
		t.Fatalf("attempts of the changed settings = %d, want a count of their own", got)
	}
}

// Catches a crash loop whose every start succeeds, which would never be slowed down or shown.
func TestAServerThatDiesSoonAfterStartingCountsAsFailing(t *testing.T) {
	tr, c := newTestTracker()
	for range 3 {
		tr.Started(4, "cfg")
		c.advance(2 * time.Second)
		tr.Failed(4, "cfg", errors.New("killed"))
	}
	if tr.Due(4, "cfg") {
		t.Fatal("the third death in a row is followed by a start at once")
	}
	tr.Started(4, "cfg")
	if got := tr.Failures(); len(got) != 1 || got[0].Attempts != 3 || got[0].Reason != "killed" {
		t.Fatalf("while it has only just come back: %+v, want the crash loop still shown", got)
	}
	c.advance(settled)
	if got := tr.Failures(); len(got) != 0 {
		t.Fatalf("after it stayed up: %+v, want nothing", got)
	}
	tr.Failed(4, "cfg", errors.New("killed"))
	if !tr.Due(4, "cfg") {
		t.Fatal("a server that had been stable is not restarted at once")
	}
}

func TestFailuresNameTheReasonAndTheNextAttempt(t *testing.T) {
	tr, c := newTestTracker()
	first := c.t
	tr.Failed(9, "cfg", errors.New("no such program"))
	tr.Failed(3, "cfg", errors.New("port taken"))
	c.advance(5 * time.Second)
	tr.Failed(3, "cfg", errors.New("port still taken"))
	got := tr.Failures()
	if len(got) != 2 || got[0].InboundID != 3 || got[1].InboundID != 9 {
		t.Fatalf("failures = %+v, want inbounds 3 and 9 in order", got)
	}
	want := Failure{InboundID: 3, Reason: "port still taken", Attempts: 2, Since: first, NextTry: c.t.Add(10 * time.Second)}
	if got[0] != want {
		t.Fatalf("failure = %+v, want %+v", got[0], want)
	}
	tr.Forget(3)
	if got := tr.Failures(); len(got) != 1 || got[0].InboundID != 9 {
		t.Fatalf("after forgetting 3: %+v", got)
	}
}
