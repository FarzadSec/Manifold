//go:build linux

// Command pathimpair joins two network namespaces by a path with the faults of a filtered
// one, in user space, for hosts without netem: the tunnel test's end-to-end runs use it.
package main

import (
	"container/heap"
	"context"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type faults struct {
	delay     time.Duration
	loss      float64
	rate      float64
	flowRate  float64
	cutBytes  int64
	cutAfter  time.Duration
	slowBytes int64
	slowRate  float64
	mtu       int
	drop      []int
}

type packet struct {
	due  time.Time
	seq  uint64
	data []byte
}

type packetHeap []packet

func (h packetHeap) Len() int { return len(h) }
func (h packetHeap) Less(i, j int) bool {
	if h[i].due.Equal(h[j].due) {
		return h[i].seq < h[j].seq
	}
	return h[i].due.Before(h[j].due)
}
func (h packetHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *packetHeap) Push(x any)   { *h = append(*h, x.(packet)) }
func (h *packetHeap) Pop() any {
	old := *h
	p := old[len(old)-1]
	*h = old[:len(old)-1]
	return p
}

// flow is one connection as a filter on the path tells it: its addresses, ports and
// protocol, the same for both directions.
type flow struct {
	bytes int64
	since time.Time
	last  time.Time
	free  [2]time.Time
}

type path struct {
	faults
	mu    sync.Mutex
	flows map[string]*flow
	free  [2]time.Time
	cut   int
}

const maxQueue = 80 * time.Millisecond

func flowKey(p []byte) (string, int) {
	if len(p) < 20 || p[0]>>4 != 4 {
		return "other", -1
	}
	proto, head := int(p[9]), int(p[0]&0x0f)*4
	a, b := string(p[12:16]), string(p[16:20])
	if (proto == unix.IPPROTO_TCP || proto == unix.IPPROTO_UDP) && len(p) >= head+4 {
		a += string(p[head : head+2])
		b += string(p[head+2 : head+4])
	}
	if a > b {
		a, b = b, a
	}
	return a + b + strconv.Itoa(proto), proto
}

func occupy(free *time.Time, now time.Time, size int, mbps float64) (time.Time, bool) {
	start := now
	if free.After(now) {
		start = *free
	}
	if start.Sub(now) > maxQueue {
		return time.Time{}, false
	}
	*free = start.Add(time.Duration(float64(size*8) / mbps * 1000))
	return *free, true
}

// admit says when a packet leaves the path, or that it is lost on it.
func (p *path) admit(raw []byte, dir int, now time.Time) (time.Time, bool) {
	key, proto := flowKey(raw)
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case slices.Contains(p.drop, proto), p.mtu > 0 && len(raw) > p.mtu, p.loss > 0 && rand.Float64() < p.loss:
		return time.Time{}, false
	}
	f := p.flows[key]
	if f == nil || now.Sub(f.last) > time.Minute {
		f = &flow{since: now}
		p.flows[key] = f
	}
	f.last = now
	f.bytes += int64(len(raw))
	if (p.cutBytes > 0 && f.bytes > p.cutBytes) || (p.cutAfter > 0 && now.Sub(f.since) > p.cutAfter && f.bytes > 1<<20) {
		p.cut++
		return time.Time{}, false
	}
	out := now
	limit := p.flowRate
	if p.slowBytes > 0 && f.bytes > p.slowBytes {
		limit = p.slowRate
	}
	if limit > 0 {
		at, ok := occupy(&f.free[dir], now, len(raw), limit)
		if !ok {
			return time.Time{}, false
		}
		out = at
	}
	if p.rate > 0 {
		at, ok := occupy(&p.free[dir], now, len(raw), p.rate)
		if !ok {
			return time.Time{}, false
		}
		if at.After(out) {
			out = at
		}
	}
	return out.Add(p.delay), true
}

func (p *path) carry(from, to *os.File, dir int) {
	in := make(chan packet, 4096)
	go func() {
		var seq uint64
		buf := make([]byte, 65536)
		for {
			n, err := from.Read(buf)
			if err != nil {
				close(in)
				return
			}
			if due, ok := p.admit(buf[:n], dir, time.Now()); ok {
				seq++
				in <- packet{due: due, seq: seq, data: slices.Clone(buf[:n])}
			}
		}
	}()
	var queue packetHeap
	timer := time.NewTimer(time.Hour)
	for {
		for len(queue) > 0 && time.Until(queue[0].due) <= 0 {
			_, _ = to.Write(heap.Pop(&queue).(packet).data)
		}
		wait := time.Hour
		if len(queue) > 0 {
			wait = time.Until(queue[0].due)
		}
		timer.Reset(wait)
		select {
		case pkt, ok := <-in:
			if !ok {
				return
			}
			heap.Push(&queue, pkt)
		case <-timer.C:
		}
	}
}

// openTun makes a TUN device with an address inside a named network namespace.
func openTun(ns, dev, addr string) (*os.File, error) {
	type opened struct {
		f   *os.File
		err error
	}
	ch := make(chan opened)
	go func() {
		// The thread stays in the other namespace, so it is never given back to the runtime.
		runtime.LockOSThread()
		f, err := func() (*os.File, error) {
			nsFile, err := os.Open(filepath.Join("/run/netns", ns))
			if err != nil {
				return nil, err
			}
			defer nsFile.Close()
			if err := unix.Setns(int(nsFile.Fd()), unix.CLONE_NEWNET); err != nil {
				return nil, fmt.Errorf("entering %s: %w", ns, err)
			}
			fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC, 0)
			if err != nil {
				return nil, err
			}
			req, err := unix.NewIfreq(dev)
			if err != nil {
				return nil, err
			}
			req.SetUint16(unix.IFF_TUN | unix.IFF_NO_PI)
			if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, req); err != nil {
				return nil, fmt.Errorf("making %s: %w", dev, err)
			}
			for _, args := range [][]string{{"addr", "add", addr, "dev", dev}, {"link", "set", dev, "txqueuelen", "2000", "up"}} {
				if out, err := exec.CommandContext(context.Background(), "ip", args...).CombinedOutput(); err != nil {
					return nil, fmt.Errorf("ip %s: %w (%s)", strings.Join(args, " "), err, out)
				}
			}
			if err := unix.SetNonblock(fd, true); err != nil {
				return nil, err
			}
			return os.NewFile(uintptr(fd), dev), nil
		}()
		ch <- opened{f, err}
		select {}
	}()
	o := <-ch
	return o.f, o.err
}

func main() {
	var p path
	var drop string
	var cutMB, slowMB float64
	nsA, nsB := flag.String("a", "", "first namespace"), flag.String("b", "", "second namespace")
	addrA, addrB := flag.String("addr-a", "", "address in a, with a prefix"), flag.String("addr-b", "", "address in b, with a prefix")
	dev := flag.String("dev", "wan0", "device name in both")
	flag.DurationVar(&p.delay, "delay", 0, "one-way delay")
	flag.Float64Var(&p.loss, "loss", 0, "share of packets lost each way, 0 to 1")
	flag.Float64Var(&p.rate, "rate", 0, "Mbps each way for the whole path")
	flag.Float64Var(&p.flowRate, "flow-rate", 0, "Mbps each way for each flow")
	flag.Float64Var(&cutMB, "cut-mb", 0, "a flow is dropped after this many MB")
	flag.DurationVar(&p.cutAfter, "cut-after", 0, "a flow that carried over 1 MB is dropped after this long")
	flag.Float64Var(&slowMB, "slow-mb", 0, "a flow is slowed to slow-rate after this many MB")
	flag.Float64Var(&p.slowRate, "slow-rate", 1, "Mbps of a slowed flow")
	flag.IntVar(&p.mtu, "mtu", 0, "larger packets are dropped without a word")
	flag.StringVar(&drop, "drop", "", "IP protocol numbers dropped, such as 17,47")
	flag.Parse()
	p.cutBytes, p.slowBytes = int64(cutMB*1e6), int64(slowMB*1e6)
	p.flows = map[string]*flow{}
	for _, f := range strings.FieldsFunc(drop, func(r rune) bool { return r == ',' }) {
		n, err := strconv.Atoi(f)
		if err != nil {
			log.Fatalf("-drop: %v", err)
		}
		p.drop = append(p.drop, n)
	}
	a, err := openTun(*nsA, *dev, *addrA)
	if err != nil {
		log.Fatal(err)
	}
	b, err := openTun(*nsB, *dev, *addrB)
	if err != nil {
		log.Fatal(err)
	}
	go p.carry(a, b, 0)
	go p.carry(b, a, 1)
	fmt.Println("ready")
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Printf("%d flows, %d packets dropped from cut ones\n", len(p.flows), p.cut)
}
