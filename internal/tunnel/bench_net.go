package tunnel

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

// The tunnel test measures a candidate with a protocol of its own: the origin answers on
// one port, and the relay dials it through the tunnel, the way users' traffic travels.
const (
	benchMagic = "MFTB2"
	benchNonce = 16
	benchMAC   = 16
	benchFrame = 16
	benchChunk = 64 << 10
)

const (
	benchOpEcho     byte = 'E'
	benchOpUpload   byte = 'U'
	benchOpDownload byte = 'D'
)

// Phases of one measurement, as the test's progress names them.
const (
	BenchPhaseSetup     = "setup"
	BenchPhaseLatency   = "latency"
	BenchPhaseDownload  = "download"
	BenchPhaseUpload    = "upload"
	BenchPhaseLoad      = "load"
	BenchPhaseUDP       = "udp"
	BenchPhaseMTU       = "mtu"
	BenchPhaseSustain   = "sustain"
	BenchPhaseReconnect = "reconnect"
	BenchPhaseHelpers   = "helpers"
)

// benchStall is how long a stream may carry nothing before it counts as stopped, and
// benchQuiet that time once its phase is over: a dead one costs the others their time.
const (
	benchStall = 5 * time.Second
	benchQuiet = 2 * time.Second
)

// benchWait is until when a stream that carried something at last is waited for.
func benchWait(last, end time.Time) time.Time {
	until := last.Add(benchStall)
	if until.After(end) {
		until = end
	}
	if quiet := last.Add(benchQuiet); quiet.After(until) {
		until = quiet
	}
	return until
}

func errBenchQuiet(last time.Time) error {
	return fmt.Errorf("the stream stopped carrying data for %s", time.Since(last).Round(100*time.Millisecond))
}

const benchSlice = 50 * time.Millisecond

// rateMeter keeps what arrived in slices of benchSlice, so that a rate is read once a
// transfer has settled instead of from its slow start.
type rateMeter struct {
	first, last time.Time
	total       int64
	slices      []int64
}

func (m *rateMeter) add(n int, at time.Time) {
	if n <= 0 {
		return
	}
	if m.total == 0 {
		m.first = at
	}
	m.last = at
	m.total += int64(n)
	i := int(at.Sub(m.first) / benchSlice)
	for len(m.slices) <= i {
		m.slices = append(m.slices, 0)
	}
	m.slices[i] += int64(n)
}

// settled is the rate in Mbps over the later half of the transfer within its phase, or over
// all of it when it was too short to have halves. What trickles in later is not counted.
func (m *rateMeter) settled(phase time.Duration) float64 {
	took := min(m.last.Sub(m.first), phase)
	if took < 8*benchSlice {
		return mbps(m.total, took)
	}
	slices := m.slices[:min(len(m.slices), int((took+benchSlice-1)/benchSlice))]
	from := len(slices) / 2
	var n int64
	for _, b := range slices[from:] {
		n += b
	}
	return mbps(n, took-time.Duration(from)*benchSlice)
}

// between is the rate in Mbps from one moment of the transfer to another.
func (m *rateMeter) between(from, to time.Duration) float64 {
	var n int64
	for i := int(from / benchSlice); i < int(to/benchSlice) && i < len(m.slices); i++ {
		n += m.slices[i]
	}
	return mbps(n, to-from)
}

// fell says whether a stream that was fast at first was held to a fraction of that after some
// data, as a filter does that slows what grows long; early is its best fifth of a second.
func (m *rateMeter) fell(phase time.Duration) (early, late float64, fell bool) {
	const step = 4 * benchSlice
	took := min(m.last.Sub(m.first), phase)
	best := time.Duration(0)
	for at := time.Duration(0); at+step <= took/2; at += benchSlice {
		if v := m.between(at, at+step); v > early {
			early, best = v, at+step
		}
	}
	late = m.settled(phase)
	carried := int64(early * 1e6 / 8 * best.Seconds())
	return early, late, late < 0.4*early && carried >= 1<<20
}

func benchMACOf(key, nonce []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(benchMagic))
	m.Write(nonce)
	return m.Sum(nil)[:benchMAC]
}

// BenchServer answers the relay's measurements on the origin while a test runs, over
// TCP and over UDP on the same port.
type BenchServer struct {
	ln      net.Listener
	udp     *udpServer
	key     []byte
	allow   func(local, remote netip.Addr) bool
	payload []byte
	wg      sync.WaitGroup
	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	closed  bool
}

// ListenBench opens the origin's answering port. By the address a connection reached and its
// sender's, allow lets in what came through a test tunnel and the other server itself.
func ListenBench(port int, key []byte, allow func(local, remote netip.Addr) bool) (*BenchServer, error) {
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return nil, fmt.Errorf("tunnel: the test port %d cannot be opened: %w", port, err)
	}
	udp, err := startUDPServer(port, key, allow)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	payload := make([]byte, benchChunk)
	_, _ = rand.Read(payload)
	s := &BenchServer{ln: ln, udp: udp, key: key, allow: allow, payload: payload, conns: map[net.Conn]struct{}{}}
	s.wg.Go(s.serve)
	return s, nil
}

// Close stops answering and cuts the measurements under way.
func (s *BenchServer) Close() error {
	s.mu.Lock()
	s.closed = true
	err := s.ln.Close()
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
	s.udp.close()
	return err
}

func (s *BenchServer) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = c.Close()
			return
		}
		s.conns[c] = struct{}{}
		s.mu.Unlock()
		s.wg.Go(func() {
			s.handle(c)
			s.mu.Lock()
			delete(s.conns, c)
			s.mu.Unlock()
		})
	}
}

func addrOf(a net.Addr) netip.Addr {
	if tcp, ok := a.(*net.TCPAddr); ok {
		if ip, ok := netip.AddrFromSlice(tcp.IP); ok {
			return ip.Unmap()
		}
	}
	return netip.Addr{}
}

func (s *BenchServer) handle(c net.Conn) {
	defer c.Close()
	if s.allow != nil && !s.allow(addrOf(c.LocalAddr()), addrOf(c.RemoteAddr())) {
		return
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	nonce := make([]byte, benchNonce)
	_, _ = rand.Read(nonce)
	if _, err := c.Write(append([]byte(benchMagic), nonce...)); err != nil {
		return
	}
	var req [benchMAC + 9]byte
	if _, err := io.ReadFull(c, req[:]); err != nil || !hmac.Equal(req[:benchMAC], benchMACOf(s.key, nonce)) {
		return
	}
	arg := time.Duration(binary.BigEndian.Uint32(req[benchMAC+1:])) * time.Millisecond
	pace := float64(binary.BigEndian.Uint32(req[benchMAC+5:])) * 1000 / 8
	switch req[benchMAC] {
	case benchOpEcho:
		frame := make([]byte, benchFrame)
		for {
			_ = c.SetDeadline(time.Now().Add(benchIdleMax + 30*time.Second))
			if _, err := io.ReadFull(c, frame); err != nil {
				return
			}
			if _, err := c.Write(frame); err != nil {
				return
			}
		}
	case benchOpUpload:
		_ = c.SetDeadline(time.Now().Add(arg + 30*time.Second))
		m, err := readUploadFrames(c, arg)
		if err != nil {
			return
		}
		var report [24]byte
		binary.BigEndian.PutUint64(report[:8], uint64(m.total))
		binary.BigEndian.PutUint64(report[8:], uint64(m.last.Sub(m.first)))
		binary.BigEndian.PutUint64(report[16:], uint64(m.settled(arg)*1000))
		if _, err := c.Write(report[:]); err == nil {
			// Closing on data still arriving would take the report away before it is read.
			_, _ = io.Copy(io.Discard, c)
		}
	case benchOpDownload:
		s.sendDownload(c, arg, pace)
	}
}

// sendDownload sends for as long as asked, at pace bytes a second when one is given; a
// stream held up on the way does not make up for it in a burst afterwards.
func (s *BenchServer) sendDownload(c net.Conn, dur time.Duration, pace float64) {
	start := time.Now()
	end := start.Add(dur)
	_ = c.SetDeadline(end.Add(10 * time.Second))
	chunk := s.payload
	if pace > 0 {
		chunk = chunk[:min(max(int(pace/50), 1024), len(chunk))]
	}
	sent := 0.0
	for time.Now().Before(end) {
		if pace > 0 {
			allowed := pace * time.Since(start).Seconds()
			if behind := pace / 4; allowed-sent > behind {
				sent = allowed - behind
			}
			if sent > allowed {
				time.Sleep(time.Duration((sent - allowed) / pace * float64(time.Second)))
				continue
			}
		}
		if _, err := c.Write(chunk); err != nil {
			return
		}
		sent += float64(len(chunk))
	}
}

// benchLate is how much longer than its phase a stream is followed: behind a slow path the
// buffers on the way hold seconds of data, which nobody needs to see arrive.
const benchLate = 300 * time.Millisecond

// An upload is framed, a length before each chunk and a zero length at its end: a
// half-close would end it more simply, but muxed tunnels close both ways on it.
func readUploadFrames(c net.Conn, dur time.Duration) (*rateMeter, error) {
	buf := make([]byte, benchChunk)
	var header [4]byte
	m := &rateMeter{}
	for {
		if _, err := io.ReadFull(c, header[:]); err != nil {
			return nil, err
		}
		n := binary.BigEndian.Uint32(header[:])
		if n == 0 {
			return m, nil
		}
		if n > benchChunk {
			return nil, errors.New("an upload frame is larger than the test sends")
		}
		for left := buf[:n]; len(left) > 0; {
			got, err := c.Read(left)
			m.add(got, time.Now())
			left = left[got:]
			if err != nil {
				return nil, err
			}
			if m.last.Sub(m.first) > dur+benchLate {
				return m, nil
			}
		}
	}
}

func dialBench(ctx context.Context, addr string, key []byte, op byte, arg time.Duration) (net.Conn, error) {
	return dialBenchPaced(ctx, addr, key, op, arg, 0)
}

func dialBenchPaced(ctx context.Context, addr string, key []byte, op byte, arg time.Duration, paceMbps float64) (net.Conn, error) {
	dctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(dctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	// A server that opens a connection and says nothing would hold up a cancelled test.
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	_ = c.SetDeadline(time.Now().Add(6 * time.Second))
	hello := make([]byte, len(benchMagic)+benchNonce)
	if _, err := io.ReadFull(c, hello); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("no answer through the tunnel: %w", err)
	}
	if string(hello[:len(benchMagic)]) != benchMagic {
		_ = c.Close()
		return nil, errors.New("something other than the test answered through the tunnel")
	}
	req := append(benchMACOf(key, hello[len(benchMagic):]), op, 0, 0, 0, 0, 0, 0, 0, 0)
	binary.BigEndian.PutUint32(req[benchMAC+1:], uint32(arg/time.Millisecond))
	binary.BigEndian.PutUint32(req[benchMAC+5:], uint32(paceMbps*1000))
	if _, err := c.Write(req); err != nil {
		_ = c.Close()
		return nil, err
	}
	_ = c.SetDeadline(time.Time{})
	return c, nil
}

// BenchMetrics is what one measurement found; Error is set when the tunnel carried neither
// TCP nor UDP, Warning when one of them or a later phase broke off.
type BenchMetrics struct {
	TCP           bool    `json:"tcp" example:"true"`
	UDP           bool    `json:"udp" example:"true"`
	SetupMs       float64 `json:"setupMs" example:"850"`
	LatencyMs     float64 `json:"latencyMs" example:"42.1"`
	JitterMs      float64 `json:"jitterMs" example:"1.3"`
	Loss          float64 `json:"loss" example:"0"`
	DownMbps      float64 `json:"downMbps" example:"412.5"`
	UpMbps        float64 `json:"upMbps" example:"398.2"`
	LoadDownMbps  float64 `json:"loadDownMbps" example:"640.8"`
	LoadUpMbps    float64 `json:"loadUpMbps" example:"602.4"`
	LoadLatencyMs float64 `json:"loadLatencyMs" example:"61.7"`
	Streams       int     `json:"streams" example:"8"`
	StreamErrors  int     `json:"streamErrors" example:"0"`
	UDPLatencyMs  float64 `json:"udpLatencyMs" example:"41.8"`
	UDPJitterMs   float64 `json:"udpJitterMs" example:"0.9"`
	UDPLoss       float64 `json:"udpLoss" example:"0"`
	UDPDownMbps   float64 `json:"udpDownMbps" example:"380.2"`
	UDPDownLoss   float64 `json:"udpDownLoss" example:"0.4"`
	UDPUpMbps     float64 `json:"udpUpMbps" example:"371.5"`
	UDPUpLoss     float64 `json:"udpUpLoss" example:"0.2"`
	// PacketMTU is the largest packet that crossed an interface's tunnel whole; 0 when not looked for.
	PacketMTU int    `json:"packetMtu" example:"1420"`
	Bytes     int64  `json:"bytes" example:"268435456"`
	Error     string `json:"error,omitempty" example:""`
	Warning   string `json:"warning,omitempty" example:""`
}

const (
	benchPings    = 20
	benchUDPPings = 50
	// benchGrace is how long the other protocol may still come up once one has.
	benchGrace = 4 * time.Second
)

// waitEither waits for TCP and UDP to cross the tunnel at once; once one has, the other
// gets benchGrace, since a tunnel that carries only one should not cost the whole setup.
func waitEither(ctx context.Context, p BenchPlan) (setup time.Duration, tcpErr, udpErr error) {
	noTCP, noUDP := errors.New("no TCP connection crossed the tunnel"), errors.New("no UDP datagram crossed the tunnel")
	switch p.Carries {
	case ProtoTCP:
		setup, tcpErr = benchWaitUp(ctx, p)
		return setup, tcpErr, noUDP
	case ProtoUDP:
		setup, udpErr = udpWaitUp(ctx, p)
		return setup, noTCP, udpErr
	}
	tctx, tcancel := context.WithCancel(ctx)
	defer tcancel()
	uctx, ucancel := context.WithCancel(ctx)
	defer ucancel()
	type up struct {
		took time.Duration
		err  error
		udp  bool
	}
	ch := make(chan up, 2)
	go func() { d, err := benchWaitUp(tctx, p); ch <- up{d, err, false} }()
	go func() { d, err := udpWaitUp(uctx, p); ch <- up{d, err, true} }()
	for range 2 {
		r := <-ch
		if r.udp {
			udpErr = r.err
		} else {
			tcpErr = r.err
		}
		if r.err == nil && setup == 0 {
			setup = r.took
			other := tcancel
			if !r.udp {
				other = ucancel
			}
			stop := time.AfterFunc(benchGrace, other)
			defer stop.Stop()
		}
	}
	if errors.Is(tcpErr, context.Canceled) && ctx.Err() == nil {
		tcpErr = noTCP
	}
	if errors.Is(udpErr, context.Canceled) && ctx.Err() == nil {
		udpErr = noUDP
	}
	return setup, tcpErr, udpErr
}

// Await waits for the tunnel to carry TCP or UDP and, over an interface, finds the largest
// packet that crosses it whole: a tunnel that carries echoes may still swallow full ones.
func Await(ctx context.Context, p BenchPlan, phase func(string)) (m BenchMetrics, devMTU int) {
	phase = orSilent(phase)
	p = p.withDefaults()
	phase(BenchPhaseSetup)
	setup, tcpErr, udpErr := waitEither(ctx, p)
	m.TCP, m.UDP = tcpErr == nil, udpErr == nil
	if !m.TCP && !m.UDP {
		m.Error = tcpErr.Error()
		return m, 0
	}
	m.SetupMs = millis(setup)
	if !m.TCP {
		m.Warning = "TCP: " + tcpErr.Error()
	} else if !m.UDP {
		m.Warning = "UDP: " + udpErr.Error()
	}
	if m.UDP && p.Dev != "" {
		phase(BenchPhaseMTU)
		// Read once the tunnel is up: BackPack makes its interface only then.
		devMTU = deviceMTU(p.Dev)
		m.PacketMTU = probePacketMTU(ctx, p.Dial, p.Key, devMTU)
	}
	return m, devMTU
}

func orSilent(phase func(string)) func(string) {
	if phase == nil {
		return func(string) {}
	}
	return phase
}

// Measure waits for the tunnel to carry TCP or UDP, then measures what it carries: round
// trips, streams alone and under load with pings beside them, and UDP's loss and rate.
func Measure(ctx context.Context, p BenchPlan, phase func(string)) BenchMetrics {
	phase = orSilent(phase)
	p = p.withDefaults()
	var m BenchMetrics
	phase(BenchPhaseSetup)
	setup, tcpErr, udpErr := waitEither(ctx, p)
	m.TCP, m.UDP = tcpErr == nil, udpErr == nil
	if !m.TCP && !m.UDP {
		m.Error = tcpErr.Error()
		return m
	}
	m.SetupMs = millis(setup)
	if m.TCP {
		measureTCP(ctx, p, phase, &m)
	} else {
		m.Warning = "TCP: " + tcpErr.Error()
	}
	if m.UDP {
		measureUDP(ctx, p, phase, &m)
	} else if m.Warning == "" {
		m.Warning = "UDP: " + udpErr.Error()
	}
	if m.TCP && m.Throughput() == 0 {
		m.TCP = false
	}
	if m.UDP && m.UDPRate() == 0 {
		m.UDP = false
	}
	if !m.TCP && !m.UDP {
		m.Error = stalledPrefix + m.Warning
	}
	return m
}

// stalledPrefix starts the error of a tunnel that connected and then carried no data.
const stalledPrefix = "the tunnel connected but carried no data: "

func measureTCP(ctx context.Context, p BenchPlan, phase func(string), m *BenchMetrics) {
	phase(BenchPhaseLatency)
	icmpLoss := -1.0
	var pinger sync.WaitGroup
	if target, err := netip.ParseAddr(p.Echo); err == nil {
		pinger.Go(func() { icmpLoss = icmpBurstLoss(target, p.Pings, 60*time.Millisecond, 1500*time.Millisecond) })
	}
	rtts, lost := benchPingSeries(ctx, p, p.Pings, 60*time.Millisecond)
	pinger.Wait()
	if len(rtts) == 0 {
		m.TCP = false
		m.Warning = "TCP: the tunnel connected but stopped answering"
		return
	}
	m.LatencyMs, m.JitterMs = rttStats(rtts)
	m.Loss = math.Round(float64(lost)*1000/float64(p.Pings)) / 10
	if icmpLoss >= 0 {
		m.Loss = icmpLoss
	}

	warn := func(what string, err error) {
		m.StreamErrors++
		if m.Warning == "" {
			m.Warning = what + ": " + err.Error()
		}
	}
	phase(BenchPhaseDownload)
	down, errs := oneDownload(ctx, p)
	m.DownMbps, m.Bytes = down.settled(p.Phase), m.Bytes+down.total
	for _, err := range errs {
		warn("download", err)
	}
	phase(BenchPhaseUpload)
	n, rate, errs := oneUpload(ctx, p)
	m.UpMbps, m.Bytes = rate, m.Bytes+n
	for _, err := range errs {
		warn("upload", err)
	}
	if p.Streams > 0 {
		phase(BenchPhaseLoad)
		load := benchLoad(ctx, p)
		m.LoadDownMbps, m.LoadUpMbps, m.LoadLatencyMs = load.down, load.up, load.latency
		m.Streams, m.Bytes = p.Streams, m.Bytes+load.bytes
		m.StreamErrors += load.failed
		if load.err != nil {
			warn("load", load.err)
		}
	}
}

// oneDownload measures a stream alone. One that never carried a byte is opened once more: a
// lost first packet is a broken stream to count, not a tunnel without a rate.
func oneDownload(ctx context.Context, p BenchPlan) (*rateMeter, []error) {
	var errs []error
	for {
		m := &rateMeter{}
		err := benchDownload(ctx, p, p.Phase, 0, sharedCap(p.Cap), func(n int, at time.Time) { m.add(n, at) })
		if err != nil {
			errs = append(errs, err)
		}
		if m.total > 0 || err == nil || len(errs) > 1 || ctx.Err() != nil {
			return m, errs
		}
	}
}

func oneUpload(ctx context.Context, p BenchPlan) (n int64, rate float64, errs []error) {
	for {
		n, rate, err := benchUpload(ctx, p, p.Phase, sharedCap(p.Cap))
		if err != nil {
			errs = append(errs, err)
		}
		if n > 0 || err == nil || len(errs) > 1 || ctx.Err() != nil {
			return n, rate, errs
		}
	}
}

// udpStart is the rate UDP is first offered at: what the path carries, the same for every
// tunnel, but no more than one step of the ladder above what its TCP carried.
func udpStart(path, tcp float64) float64 {
	switch {
	case path > 0 && tcp > 0:
		return min(path, udpLadderStep*tcp)
	case path > 0:
		return path
	case tcp > 0:
		return tcp
	}
	return 50
}

func measureUDP(ctx context.Context, p BenchPlan, phase func(string), m *BenchMetrics) {
	phase(BenchPhaseUDP)
	rtts, lost := udpPings(ctx, p, p.UDPPings, 20*time.Millisecond)
	if lost == p.UDPPings && ctx.Err() == nil {
		// The packet that opens a flow was lost, and with it the flow: another tells how it does.
		m.Warning = cmp.Or(m.Warning, "UDP: a flow did not start")
		rtts, lost = udpPings(ctx, p, p.UDPPings, 20*time.Millisecond)
	}
	m.UDPLoss = math.Round(float64(lost)*1000/float64(p.UDPPings)) / 10
	if len(rtts) > 0 {
		m.UDPLatencyMs, m.UDPJitterMs = rttStats(rtts)
	}
	stepDur := max(p.Phase/time.Duration(p.UDPSteps), 500*time.Millisecond)
	budget := p.UDPCap
	start := func(tcp float64) float64 { return udpStart(p.UDPStart, tcp) }
	warn := func(what string, err error) {
		if m.Warning == "" {
			m.Warning = what + ": " + err.Error()
		}
	}
	up, used, err := udpLadder(ctx, start(m.UpMbps), budget, p.UDPSteps, stepDur, func(r float64, d time.Duration) (udpStep, error) {
		return udpUpload(ctx, p, r, d)
	})
	m.UDPUpMbps, m.UDPUpLoss, m.Bytes = up.mbps, up.loss, m.Bytes+used
	if err != nil {
		warn("UDP upload", err)
	}
	down, used, err := udpLadder(ctx, start(m.DownMbps), budget, p.UDPSteps, stepDur, func(r float64, d time.Duration) (udpStep, error) {
		return udpDownload(ctx, p, r, d)
	})
	m.UDPDownMbps, m.UDPDownLoss, m.Bytes = down.mbps, down.loss, m.Bytes+used
	if err != nil {
		warn("UDP download", err)
	}
}

func millis(d time.Duration) float64 { return math.Round(float64(d.Microseconds())/10) / 100 }

func mbps(n int64, d time.Duration) float64 {
	if n <= 0 || d < time.Microsecond {
		return 0
	}
	return math.Round(float64(n)*8/d.Seconds()/1e4) / 100
}

func rttStats(rtts []time.Duration) (mean, jitter float64) {
	var sum, diff time.Duration
	for i, r := range rtts {
		sum += r
		if i > 0 {
			diff += (r - rtts[i-1]).Abs()
		}
	}
	mean = millis(sum / time.Duration(len(rtts)))
	if len(rtts) > 1 {
		jitter = millis(diff / time.Duration(len(rtts)-1))
	}
	return mean, jitter
}

func benchWaitUp(ctx context.Context, p BenchPlan) (time.Duration, error) {
	start := time.Now()
	var last error
	for {
		if c, err := dialBench(ctx, p.Dial, p.Key, benchOpEcho, 0); err == nil {
			_, err = benchEcho(c, 0, 5*time.Second)
			_ = c.Close()
			if err == nil {
				return time.Since(start), nil
			}
			last = err
		} else {
			last = err
		}
		if time.Since(start) >= p.Setup {
			return 0, fmt.Errorf("the tunnel carried no connection within %s: %w", p.Setup.Round(time.Second), last)
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func benchEcho(c net.Conn, seq uint64, timeout time.Duration) (time.Duration, error) {
	var frame [benchFrame]byte
	binary.BigEndian.PutUint64(frame[:8], seq)
	sent := time.Now()
	binary.BigEndian.PutUint64(frame[8:], uint64(sent.UnixNano()))
	_ = c.SetDeadline(sent.Add(timeout))
	if _, err := c.Write(frame[:]); err != nil {
		return 0, err
	}
	var reply [benchFrame]byte
	if _, err := io.ReadFull(c, reply[:]); err != nil {
		return 0, err
	}
	if reply != frame {
		return 0, errors.New("the tunnel changed an echo")
	}
	return time.Since(sent), nil
}

// benchPingSeries sends count echoes; one that times out counts as lost and the
// connection is opened again, since a stalled stream holds every echo behind it.
func benchPingSeries(ctx context.Context, p BenchPlan, count int, gap time.Duration) ([]time.Duration, int) {
	var rtts []time.Duration
	lost := 0
	var c net.Conn
	defer func() {
		if c != nil {
			_ = c.Close()
		}
	}()
	for i := range count {
		if ctx.Err() != nil {
			return rtts, lost + count - i
		}
		if c == nil {
			var err error
			if c, err = dialBench(ctx, p.Dial, p.Key, benchOpEcho, 0); err != nil {
				lost++
				continue
			}
		}
		rtt, err := benchEcho(c, uint64(i), 2*time.Second)
		if err != nil {
			lost++
			_ = c.Close()
			c = nil
			continue
		}
		rtts = append(rtts, rtt)
		time.Sleep(gap)
	}
	return rtts, lost
}

// sharedCap is a data budget that several streams draw on together, so they all end at
// once and none runs on alone after the others; nil is no budget.
func sharedCap(limit int64) *atomic.Int64 {
	if limit <= 0 {
		return nil
	}
	left := &atomic.Int64{}
	left.Store(limit)
	return left
}

func spend(left *atomic.Int64, n int) bool {
	return left == nil || left.Add(-int64(n)) > 0
}

// benchDownload reads one stream until the origin ends it or the budget is spent; got sees
// each piece as it arrives, and a stream that stops before its end is an error.
func benchDownload(ctx context.Context, p BenchPlan, dur time.Duration, paceMbps float64, left *atomic.Int64, got func(int, time.Time)) error {
	c, err := dialBenchPaced(ctx, p.Dial, p.Key, benchOpDownload, dur, paceMbps)
	if err != nil {
		return err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	defer dropUnsent(c)
	buf := make([]byte, benchChunk)
	start := time.Now()
	last, end := start, start.Add(benchStall)
	var first time.Time
	for {
		_ = c.SetReadDeadline(benchWait(last, end))
		n, err := c.Read(buf)
		if now := time.Now(); n > 0 {
			if first.IsZero() {
				first, end = now, now.Add(dur+benchLate)
			}
			last = now
			got(n, now)
			if !spend(left, n) || now.Sub(first) > dur+benchLate {
				return nil
			}
		}
		switch {
		case errors.Is(err, io.EOF) && time.Since(start) >= dur-dur/4:
			return nil
		case errors.Is(err, io.EOF):
			return errors.New("the stream was closed on the way")
		case errors.Is(err, os.ErrDeadlineExceeded):
			return errBenchQuiet(last)
		case err != nil:
			return err
		}
	}
}

// benchDownloads runs n streams at once on one budget into one meter. When the budget is
// spent all of them end: a straggler would stretch the phase and drag its rate down.
func benchDownloads(ctx context.Context, p BenchPlan, n int, m *rateMeter) []error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var errs []error
	var wg sync.WaitGroup
	left := sharedCap(p.Cap)
	for range n {
		wg.Go(func() {
			err := benchDownload(ctx, p, p.Phase, 0, left, func(n int, at time.Time) {
				mu.Lock()
				m.add(n, at)
				mu.Unlock()
			})
			spent := left != nil && left.Load() <= 0
			if spent {
				cancel()
			}
			if err != nil && !spent {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return errs
}

// dropUnsent has closing a connection throw away what is still queued on it, which would
// otherwise go on through the tunnel into the next measurement.
func dropUnsent(c net.Conn) {
	if tcp, ok := c.(*net.TCPConn); ok {
		_ = tcp.SetLinger(0)
	}
}

// benchUpload sends one stream and returns what the origin received and at what settled rate.
func benchUpload(ctx context.Context, p BenchPlan, dur time.Duration, left *atomic.Int64) (int64, float64, error) {
	c, err := dialBench(ctx, p.Dial, p.Key, benchOpUpload, dur)
	if err != nil {
		return 0, 0, err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	frame := make([]byte, 4+benchChunk)
	binary.BigEndian.PutUint32(frame, benchChunk)
	_, _ = rand.Read(frame[4:])
	type answer struct {
		report [24]byte
		err    error
	}
	// The origin reports once the phase is over on its side, whatever is still being sent.
	answered := make(chan answer, 1)
	var reported atomic.Bool
	go func() {
		var a answer
		_, a.err = io.ReadFull(c, a.report[:])
		reported.Store(true)
		_ = c.SetWriteDeadline(time.Now())
		answered <- a
	}()
	last := time.Now()
	end := last.Add(dur)
	send := func(b []byte) error {
		_ = c.SetWriteDeadline(benchWait(last, end))
		if reported.Load() {
			return os.ErrDeadlineExceeded
		}
		_, err := c.Write(b)
		if err == nil {
			last = time.Now()
		}
		return err
	}
	var sendErr error
	for more := true; more && sendErr == nil && time.Now().Before(end); more = spend(left, benchChunk) {
		sendErr = send(frame)
	}
	if sendErr == nil {
		sendErr = send(make([]byte, 4))
	}
	defer dropUnsent(c)
	_ = c.SetReadDeadline(time.Now().Add(benchQuiet + benchLate))
	a := <-answered
	if a.err != nil {
		switch {
		case errors.Is(sendErr, os.ErrDeadlineExceeded):
			return 0, 0, errBenchQuiet(last)
		case sendErr != nil:
			return 0, 0, sendErr
		}
		return 0, 0, fmt.Errorf("the origin did not report what it received: %w", a.err)
	}
	report := a.report
	return int64(binary.BigEndian.Uint64(report[:8])), float64(binary.BigEndian.Uint64(report[16:])) / 1000, nil
}

type loadResult struct {
	down, up, latency float64
	bytes             int64
	failed            int
	err               error
}

// benchLoad runs half the streams each way at once and pings beside them; the streams of a
// direction share its budget, so a test of many candidates moves a bounded amount of data.
func benchLoad(ctx context.Context, p BenchPlan) loadResult {
	downs := max(p.Streams/2, 1)
	ups := max(p.Streams-downs, 1)
	lctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var res loadResult
	var down rateMeter
	var wg sync.WaitGroup
	failed := func(err error) {
		if err == nil {
			return
		}
		res.failed++
		if res.err == nil {
			res.err = err
		}
	}
	upCap := sharedCap(p.Cap)
	wg.Go(func() {
		errs := benchDownloads(lctx, p, downs, &down)
		mu.Lock()
		defer mu.Unlock()
		for _, err := range errs {
			failed(err)
		}
	})
	for range ups {
		wg.Go(func() {
			n, rate, err := benchUpload(lctx, p, p.Phase, upCap)
			mu.Lock()
			res.bytes, res.up = res.bytes+n, res.up+rate
			failed(err)
			mu.Unlock()
		})
	}
	done := make(chan struct{})
	var rtts []time.Duration
	go func() {
		defer close(done)
		time.Sleep(300 * time.Millisecond)
		c, err := dialBench(lctx, p.Dial, p.Key, benchOpEcho, 0)
		if err != nil {
			return
		}
		defer c.Close()
		stop := context.AfterFunc(lctx, func() { _ = c.Close() })
		defer stop()
		for seq := uint64(0); lctx.Err() == nil; seq++ {
			rtt, err := benchEcho(c, seq, 3*time.Second)
			if err != nil {
				return
			}
			rtts = append(rtts, rtt)
			time.Sleep(100 * time.Millisecond)
		}
	}()
	wg.Wait()
	cancel()
	<-done
	res.down, res.bytes = down.settled(p.Phase), res.bytes+down.total
	if len(rtts) > 0 {
		res.latency, _ = rttStats(rtts)
	}
	return res
}

// icmpBurstLoss pings the far tunnel address count times and returns the share lost, or
// -1 when this host cannot send ICMP at all.
func icmpBurstLoss(target netip.Addr, count int, gap, wait time.Duration) float64 {
	conn, datagram, err := listen(target)
	if err != nil {
		return -1
	}
	defer conn.Close()
	var idRaw [2]byte
	_, _ = rand.Read(idRaw[:])
	id := int(binary.BigEndian.Uint16(idRaw[:]))
	var kind icmp.Type = ipv4.ICMPTypeEcho
	reply, proto := icmp.Type(ipv4.ICMPTypeEchoReply), 1
	if target.Is6() {
		kind, reply, proto = ipv6.ICMPTypeEchoRequest, ipv6.ICMPTypeEchoReply, 58
	}
	var dst net.Addr = &net.IPAddr{IP: target.AsSlice()}
	if datagram {
		dst = &net.UDPAddr{IP: target.AsSlice()}
	}
	seen := map[int]bool{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 1500)
		_ = conn.SetReadDeadline(time.Now().Add(time.Duration(count)*gap + wait))
		for len(seen) < count {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			parsed, err := icmp.ParseMessage(proto, buf[:n])
			if err != nil || parsed.Type != reply || !sameHost(from, target) {
				continue
			}
			if echo, ok := parsed.Body.(*icmp.Echo); ok && (datagram || echo.ID == id) && echo.Seq >= 1 && echo.Seq <= count {
				seen[echo.Seq] = true
			}
		}
	}()
	sent := 0
	for seq := 1; seq <= count; seq++ {
		msg := icmp.Message{Type: kind, Body: &icmp.Echo{ID: id, Seq: seq, Data: []byte("manifold-tunnel-test")}}
		if wire, err := msg.Marshal(nil); err == nil {
			if _, err := conn.WriteTo(wire, dst); err == nil {
				sent++
			}
		}
		time.Sleep(gap)
	}
	<-done
	if sent == 0 {
		return -1
	}
	return math.Round(float64(count-len(seen))*1000/float64(count)) / 10
}
