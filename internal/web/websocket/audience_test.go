package websocket

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func received(t *testing.T, c *Client) map[MessageType]bool {
	t.Helper()
	got := map[MessageType]bool{}
	for {
		select {
		case raw := <-c.Send:
			var msg Message
			if err := json.Unmarshal(raw, &msg); err != nil {
				t.Fatal(err)
			}
			got[msg.Type] = true
		case <-time.After(150 * time.Millisecond):
			return got
		}
	}
}

func startHub(t *testing.T, clients ...*Client) *Hub {
	t.Helper()
	h := NewHub()
	go h.Run()
	t.Cleanup(h.Stop)
	for _, c := range clients {
		h.Register(c)
	}
	for deadline := time.Now().Add(2 * time.Second); h.GetClientCount() < len(clients); {
		if time.Now().After(deadline) {
			t.Fatal("clients did not register")
		}
		time.Sleep(time.Millisecond)
	}
	return h
}

// An operator held to its own users got every user's name, usage and speed over the socket, and
// one without the nodes permission got the node list: only the pool permission was asked for.
func TestABroadcastReachesOnlyWhoMayReadIt(t *testing.T) {
	admin := NewClient("admin", FullAudience)
	ownUsers := NewClient("operator with own users", Audience{UserID: 2, Users: true, OwnUsers: true, Pool: true, Stats: true})
	poolOnly := NewClient("pool only", Audience{UserID: 3, Pool: true})
	reseller := NewClient("reseller", Audience{UserID: 4, Users: true, OwnUsers: true})
	h := startHub(t, admin, ownUsers, poolOnly, reseller)
	kinds := []MessageType{MessageTypeStatus, MessageTypeTraffic, MessageTypeInbounds, MessageTypeOutbounds, MessageTypeNodes, MessageTypeClientStats, MessageTypeXrayState, MessageTypeInvalidate}
	for _, kind := range kinds {
		h.Broadcast(kind, "x")
	}
	pool := []MessageType{MessageTypeOutbounds, MessageTypeXrayState, MessageTypeInvalidate}
	for c, want := range map[*Client][]MessageType{
		admin: kinds, ownUsers: append([]MessageType{MessageTypeStatus}, pool...), poolOnly: pool, reseller: nil,
	} {
		got := received(t, c)
		if len(got) != len(want) {
			t.Fatalf("%s got %v, want %v", c.ID, got, want)
		}
		for _, kind := range want {
			if !got[kind] {
				t.Fatalf("%s got %v, want %v", c.ID, got, want)
			}
		}
	}
}

func TestALiveFrameReachesTheOneItWasWrittenFor(t *testing.T) {
	one, other := NewClient("one", Audience{UserID: 4, Users: true, OwnUsers: true}), NewClient("other", FullAudience)
	h := startHub(t, one, other)
	one.SetWatch(&LiveWatch{Emails: []string{"a"}})
	if got := h.LiveWatchers(); len(got) != 1 || got[0] != one {
		t.Fatalf("watchers = %v", got)
	}
	h.SendTo(one, MessageTypeLive, "x")
	if got := received(t, one); !got[MessageTypeLive] {
		t.Fatalf("the watcher got %v", got)
	}
	if got := received(t, other); len(got) != 0 {
		t.Fatalf("another connection got %v", got)
	}
	one.SetWatch(nil)
	if got := h.LiveWatchers(); len(got) != 0 {
		t.Fatalf("after the page left there are still %d watchers", len(got))
	}
}

// A page cannot ask for a frame of any size.
func TestAWatchIsBounded(t *testing.T) {
	c := NewClient("c", FullAudience)
	emails := make([]string, 4000)
	for i := range emails {
		emails[i] = fmt.Sprintf("u%d", i)
	}
	c.SetWatch(&LiveWatch{Emails: emails, Top: 1 << 20})
	if w := c.Watch(); len(w.Emails) != maxWatchedEmails || w.Top != maxWatchedTop {
		t.Fatalf("watch holds %d emails and a top of %d", len(w.Emails), w.Top)
	}
	c.SetWatch(&LiveWatch{Top: -5})
	if w := c.Watch(); w != nil {
		t.Fatalf("a watch for nothing keeps the sampler running: %+v", w)
	}
}
