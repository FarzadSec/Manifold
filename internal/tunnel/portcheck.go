package tunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/egress"
)

// PortCheck is whether what a forward leads to answers, as seen from one end.
type PortCheck struct {
	Listen string `json:"listen" example:"443"`
	Proto  string `json:"proto" example:"tcp"`
	// State is open, refused, silent, or, over UDP that nobody has to answer, unknown.
	State string `json:"state" example:"open"`
	// Program is who listens there, where this end is the one with the service.
	Program string `json:"program,omitempty" example:"xray-linux-amd64"`
}

const (
	portOpen    = "open"
	portRefused = "refused"
	portSilent  = "silent"
	portUnknown = "unknown"
	// portCheckMost bounds one check: a list of ranges names thousands of ports, and the first of
	// each range tells what there is to tell.
	portCheckMost = 64
)

const portCheckWait = 3 * time.Second

// checkEach runs look for each forward, a few at a time.
func checkEach(forwards []PortForward, look func(f PortForward, proto string, port int) PortCheck) []PortCheck {
	type job struct {
		f     PortForward
		proto string
	}
	var jobs []job
	for _, f := range switchedOn(forwards) {
		if f.Proto == ProtoESP {
			continue
		}
		for _, proto := range protosOf(f) {
			if len(jobs) < portCheckMost {
				jobs = append(jobs, job{f, proto})
			}
		}
	}
	out := make([]PortCheck, len(jobs))
	slots := make(chan struct{}, 16)
	var wg sync.WaitGroup
	for i, j := range jobs {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			listen, _ := parsePorts(j.f.Listen)
			out[i] = look(j.f, j.proto, listen.low)
			out[i].Listen, out[i].Proto = j.f.Listen, j.proto
		})
	}
	wg.Wait()
	return out
}

func targetOf(f PortForward) int {
	text := f.Target
	if text == "" {
		text = f.Listen
	}
	r, _ := parsePorts(text)
	return r.low
}

// CheckExposed tries, from the end that has the ports, whether each leads to something that answers
// behind the tunnel.
func CheckExposed(t Tunnel) []PortCheck {
	return checkEach(t.Exposed(), func(f PortForward, proto string, listen int) PortCheck {
		if t.MapsPorts() {
			at := net.JoinHostPort("127.0.0.1", strconv.Itoa(listen))
			if proto == ProtoUDP {
				return PortCheck{State: askUDP(at)}
			}
			return PortCheck{State: dialThroughProxy(at)}
		}
		port := targetOf(f)
		if f.Host != "" {
			port = listen
		}
		at := net.JoinHostPort(t.Settings.PeerIP, strconv.Itoa(port))
		if proto == ProtoUDP {
			return PortCheck{State: askUDP(at)}
		}
		return PortCheck{State: dialTCP(at)}
	})
}

// CheckServed looks, at the end the ports lead to, for a program that listens on each target.
func CheckServed(t Tunnel) []PortCheck {
	other := t
	other.Role = Opposite(t.Role)
	here := Listeners()
	local, _ := netip.ParsePrefix(t.Settings.LocalIP)
	return checkEach(other.Exposed(), func(f PortForward, proto string, _ int) PortCheck {
		port := targetOf(f)
		if f.Host != "" {
			if proto == ProtoUDP {
				return PortCheck{State: askUDP(net.JoinHostPort(f.Host, strconv.Itoa(port)))}
			}
			return PortCheck{State: dialTCP(net.JoinHostPort(f.Host, strconv.Itoa(port)))}
		}
		for _, l := range here {
			reached := l.Addr.IsUnspecified() || l.Addr == local.Addr()
			if t.MapsPorts() {
				reached = l.Addr.IsUnspecified() || l.Addr == netip.AddrFrom4([4]byte{127, 0, 0, 1})
			}
			if l.Port == port && l.Proto == proto && reached {
				return PortCheck{State: portOpen, Program: l.Program()}
			}
		}
		return PortCheck{State: portRefused}
	})
}

func dialTCP(at string) string {
	c, err := (&net.Dialer{Timeout: portCheckWait}).DialContext(context.Background(), "tcp", at)
	switch {
	case err == nil:
		_ = c.Close()
		return portOpen
	case errors.Is(err, syscall.ECONNREFUSED):
		return portRefused
	}
	return portSilent
}

// dialThroughProxy asks a port BackPack listens on: it takes every connection, and hangs up at once
// when the far end's service refused, where a service waits for the first word or speaks itself.
func dialThroughProxy(at string) string {
	c, err := (&net.Dialer{Timeout: portCheckWait}).DialContext(context.Background(), "tcp", at)
	if errors.Is(err, syscall.ECONNREFUSED) {
		return portRefused
	}
	if err != nil {
		return portSilent
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(portCheckWait))
	_, err = c.Read(make([]byte, 1))
	var slow net.Error
	switch {
	case err == nil, errors.As(err, &slow) && slow.Timeout():
		return portOpen
	case errors.Is(err, io.EOF), errors.Is(err, syscall.ECONNRESET):
		return portRefused
	}
	return portSilent
}

// askUDP learns only what comes back: an answer, or the far end's word that nothing listens. A
// WireGuard or OpenVPN server says nothing to a stranger, so silence is not a fault.
func askUDP(at string) string {
	c, err := (&net.Dialer{}).DialContext(context.Background(), "udp", at)
	if err != nil {
		return portSilent
	}
	defer c.Close()
	buf := make([]byte, 1)
	for range 2 {
		if _, err = c.Write([]byte{0}); err != nil {
			break
		}
		_ = c.SetReadDeadline(time.Now().Add(portCheckWait / 3))
		if _, err = c.Read(buf); err == nil {
			return portOpen
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			break
		}
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return portRefused
	}
	return portUnknown
}

// PortsInUse is what each forward an end exposes carried since its rules were made, and who is on
// it now; it needs only what the kernel holds, so the command line can ask too.
func PortsInUse(t Tunnel) []PortUse {
	exposed := t.Exposed()
	if len(exposed) == 0 {
		return []PortUse{}
	}
	if IsKernel(t.Kind) {
		peer := mustAddr(t.Settings.PeerIP)
		flows := trackedFlows.read(peer.Is6())
		family := "ip"
		if peer.Is6() {
			family = "ip6"
		}
		rows, _ := portUse(forwardOwner(t.ID), family, exposed, func(r egress.PortForward) int {
			n := 0
			for _, f := range flows {
				if f.ReplySrc == peer && egress.Covers(r, f) {
					n++
				}
			}
			return n
		})
		return rows
	}
	open := openConnections()
	rows, _ := portUse(countOwner(t.ID), "inet", exposed, func(r egress.PortForward) int {
		n := 0
		if r.Proto == ProtoTCP {
			for p := r.Low; p <= r.High; p++ {
				n += open[p]
			}
		}
		return n
	})
	return rows
}
