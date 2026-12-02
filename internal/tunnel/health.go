package tunnel

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// HealthPort is where every panel answers its tunnels' TCP and UDP probes: on loopback for
// the client end of a reverse tunnel, on its tunnel address for an end with an interface.
const HealthPort = 61990

const (
	// echoMaxBytes bounds what one probe gets back, so an answer is never larger than its question.
	echoMaxBytes = 256
	echoRate     = 100
	echoMaxConns = 32
	echoIdle     = 3 * time.Second
)

// healthListenAddr is where a reverse relay end takes the probes it carries to the client end:
// a loopback address of its own, so each end binds HealthPort beside the panel's echo.
func healthListenAddr(id int) netip.Addr {
	return netip.AddrFrom4([4]byte{127, 77, byte(id >> 8), byte(id)})
}

// healthMapping is the BackPack port mapping of that path: loopback only on both ends.
func healthMapping(id int) string {
	return netip.AddrPortFrom(healthListenAddr(id), HealthPort).String() + "=127.0.0.1:" + strconv.Itoa(HealthPort)
}

// tokenBucket caps the answers of the echo, all sources together.
type tokenBucket struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
}

func (b *tokenBucket) take(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.last.IsZero() {
		b.tokens = echoRate
	} else {
		b.tokens = min(echoRate, b.tokens+now.Sub(b.last).Seconds()*echoRate)
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// echoResponder answers the probes of the far ends of this panel's tunnels. It binds only
// loopback and tunnel addresses, and answers only loopback and tunnel sources.
type echoResponder struct {
	port   int
	mu     sync.Mutex
	allow  []netip.Prefix
	tcp    map[netip.Addr]net.Listener
	udp    map[netip.Addr]*net.UDPConn
	failed map[netip.Addr]string
	bucket tokenBucket
	conns  chan struct{}
	wg     sync.WaitGroup
}

func newEchoResponder(port int) *echoResponder {
	return &echoResponder{
		port: port, tcp: map[netip.Addr]net.Listener{}, udp: map[netip.Addr]*net.UDPConn{},
		failed: map[netip.Addr]string{}, conns: make(chan struct{}, echoMaxConns),
	}
}

func (r *echoResponder) permits(src netip.Addr) bool {
	src = src.Unmap()
	if src.IsLoopback() {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.allow {
		if p.Contains(src) {
			return true
		}
	}
	return false
}

// serve answers on addrs from loopback and the tunnel subnets in allow, and stops answering
// on any other address; an address that cannot be bound now is tried again on the next call.
func (r *echoResponder) serve(addrs []netip.Addr, allow []netip.Prefix) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.allow = slices.Clone(allow)
	for addr, l := range r.tcp {
		if !slices.Contains(addrs, addr) {
			_ = l.Close()
			delete(r.tcp, addr)
		}
	}
	for addr, c := range r.udp {
		if !slices.Contains(addrs, addr) {
			_ = c.Close()
			delete(r.udp, addr)
		}
	}
	for _, addr := range addrs {
		err := errors.Join(r.bindTCP(addr), r.bindUDP(addr))
		switch {
		case err != nil && r.failed[addr] != err.Error():
			r.failed[addr] = err.Error()
			logger.Warning("tunnel: the health check cannot answer on ", addr, ": ", err)
		case err == nil:
			delete(r.failed, addr)
		}
	}
}

func (r *echoResponder) bindTCP(addr netip.Addr) error {
	if r.tcp[addr] != nil {
		return nil
	}
	lc := net.ListenConfig{Control: freeBind}
	l, err := lc.Listen(context.Background(), "tcp", netip.AddrPortFrom(addr, uint16(r.port)).String())
	if err != nil {
		return err
	}
	r.tcp[addr] = l
	r.wg.Add(1)
	go r.acceptTCP(l)
	return nil
}

func (r *echoResponder) bindUDP(addr netip.Addr) error {
	if r.udp[addr] != nil {
		return nil
	}
	lc := net.ListenConfig{Control: freeBind}
	pc, err := lc.ListenPacket(context.Background(), "udp", netip.AddrPortFrom(addr, uint16(r.port)).String())
	if err != nil {
		return err
	}
	c := pc.(*net.UDPConn)
	r.udp[addr] = c
	r.wg.Add(1)
	go r.answerUDP(c)
	return nil
}

func (r *echoResponder) acceptTCP(l net.Listener) {
	defer r.wg.Done()
	for {
		c, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		src, _ := netip.ParseAddrPort(c.RemoteAddr().String())
		if !r.permits(src.Addr()) || !r.bucket.take(time.Now()) {
			_ = c.Close()
			continue
		}
		select {
		case r.conns <- struct{}{}:
		default:
			_ = c.Close()
			continue
		}
		r.wg.Add(1)
		go r.echoTCP(c)
	}
}

// echoTCP sends back what arrives, a PROXY protocol header BackPack puts first included.
func (r *echoResponder) echoTCP(c net.Conn) {
	defer r.wg.Done()
	defer func() { <-r.conns }()
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(echoIdle))
	buf := make([]byte, echoMaxBytes)
	for total := 0; total < echoMaxBytes; {
		n, err := c.Read(buf[:echoMaxBytes-total])
		if n > 0 {
			if _, werr := c.Write(buf[:n]); werr != nil {
				return
			}
			total += n
		}
		if err != nil {
			return
		}
	}
}

func (r *echoResponder) answerUDP(c *net.UDPConn) {
	defer r.wg.Done()
	buf := make([]byte, echoMaxBytes+1)
	for {
		n, src, err := c.ReadFromUDPAddrPort(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil || n > echoMaxBytes || !r.permits(src.Addr()) || !r.bucket.take(time.Now()) {
			continue
		}
		_, _ = c.WriteToUDPAddrPort(buf[:n], src)
	}
}

// close stops answering and waits for every connection being answered.
func (r *echoResponder) close() {
	r.serve(nil, nil)
	r.wg.Wait()
}
