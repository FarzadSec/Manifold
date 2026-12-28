package xray

import (
	"context"
	"net"
	"testing"

	statsService "github.com/xtls/xray-core/app/stats/command"
	"google.golang.org/grpc"

	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
)

func fakeStatsPort(t *testing.T, rounds [][]*statsService.Stat) int {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	statsService.RegisterStatsServiceServer(srv, &fakeStatsServer{rounds: rounds, calls: map[string]int{}})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().(*net.TCPAddr).Port
}

// The core's uplink is what the user sent. An account may be called "online" or hold the name of
// another family, and a restarted core listens on another port.
func TestLiveReaderReadsUsersAndInbounds(t *testing.T) {
	first := fakeStatsPort(t, [][]*statsService.Stat{{
		stat("user>>>alice>>>traffic>>>uplink", 11), stat("user>>>alice>>>traffic>>>downlink", 2200),
		stat("user>>>inbound>>>traffic>>>downlink", 5), stat("user>>>alice>>>online", 1),
		stat("inbound>>>in-443>>>traffic>>>uplink", 13), stat("inbound>>>in-443>>>traffic>>>downlink", 2600),
		stat("outbound>>>direct>>>traffic>>>downlink", 9),
	}})
	second := fakeStatsPort(t, [][]*statsService.Stat{{stat("user>>>bob>>>traffic>>>uplink", 3)}})

	var reader LiveReader
	defer reader.Close()
	read := func(port int) map[string]livespeed.Counter {
		t.Helper()
		counters, err := reader.Counters(context.Background(), port)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]livespeed.Counter{}
		for _, c := range counters {
			if c.At.IsZero() {
				t.Fatalf("counter without a time: %+v", c)
			}
			c.At = livespeed.Counter{}.At
			out[c.Key] = c
		}
		return out
	}
	got := read(first)
	want := map[string]livespeed.Counter{
		"user>>>alice":     {Key: "user>>>alice", Email: "alice", Up: 11, Down: 2200},
		"user>>>inbound":   {Key: "user>>>inbound", Email: "inbound", Down: 5},
		"inbound>>>in-443": {Key: "inbound>>>in-443", Inbound: "in-443", Up: 13, Down: 2600},
	}
	if len(got) != len(want) {
		t.Fatalf("counters = %+v", got)
	}
	for key, c := range want {
		if got[key] != c {
			t.Fatalf("%s = %+v, want %+v", key, got[key], c)
		}
	}
	if after := read(second); len(after) != 1 || after["user>>>bob"].Up != 3 {
		t.Fatalf("after the core moved to another port: %+v", after)
	}
}

// A name holding the separator stays whole, and is not read as another account's counter.
func TestLiveReaderReadsANameHoldingTheSeparatorWhole(t *testing.T) {
	port := fakeStatsPort(t, [][]*statsService.Stat{{
		stat("user>>>bob>>>traffic>>>x>>>traffic>>>uplink", 40),
		stat("user>>>bob>>>traffic>>>uplink", 3),
	}})
	var reader LiveReader
	defer reader.Close()
	counters, err := reader.Counters(context.Background(), port)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]livespeed.Counter{}
	for _, c := range counters {
		c.At = livespeed.Counter{}.At
		got[c.Key] = c
	}
	want := map[string]livespeed.Counter{
		"user>>>bob":               {Key: "user>>>bob", Email: "bob", Up: 3},
		"user>>>bob>>>traffic>>>x": {Key: "user>>>bob>>>traffic>>>x", Email: "bob>>>traffic>>>x", Up: 40},
	}
	if len(got) != len(want) {
		t.Fatalf("counters = %+v, want %+v", got, want)
	}
	for key, w := range want {
		if got[key] != w {
			t.Fatalf("counter %s = %+v, want %+v", key, got[key], w)
		}
	}
}
