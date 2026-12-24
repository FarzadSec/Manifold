package tunnel

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// tuningV2 are the numbers BackPack's own Setup writes for a preset; the preset itself is only a
// label to its engine, so a file without them runs on other values than the preset promises.
type tuningV2 struct {
	keepalive, heartbeat, channel  int
	pool                           int
	aggressive                     bool
	rcvbuf, sndbuf                 int
	muxCon, muxVersion, muxFrame   int
	muxReceive, muxStream          int
	kcpWindow, kcpTick, fecD, fecP int
	kcpAckNow, retries             bool
}

const mib = 1 << 20

// tuningOf is what Setup writes at one end for a transport and preset. tcp, ws and their kin run on
// another engine than the rest, with defaults of its own that the presets move around. The client end
// of a transport BackPack only names, such as ledger or xhttp, is made from a setup link there, which
// gives it the numbers of the other engine but the relay's mux version.
func tuningOf(tr transportV2, preset string, relay bool) tuningV2 {
	named := tr.engine != ""
	if (named && relay) || (!named && tr.proof && tr.name != "udp") {
		t := tuningV2{
			keepalive: 75, heartbeat: 40, channel: 2048, pool: 8, retries: true,
			muxCon: 8, muxVersion: 1, muxFrame: 32768, muxReceive: 4 * mib, muxStream: 65536,
		}
		switch preset {
		case PresetBalance:
			t.channel = 1024
			if !tr.muxed() {
				t.pool = 4
			}
		case PresetAggressive:
			t.pool, t.aggressive, t.heartbeat, t.channel, t.muxCon = 32, true, 20, 4096, 4
		}
		return t
	}
	t := tuningV2{
		keepalive: 75, heartbeat: 40, channel: 4096, pool: 16, rcvbuf: 8 * mib, sndbuf: 8 * mib,
		muxCon: 8, muxVersion: 2, muxFrame: 32768, muxReceive: 16 * mib, muxStream: 2 * mib,
		kcpWindow: 1024, kcpTick: 10, kcpAckNow: true, fecD: 10, fecP: 3,
	}
	switch preset {
	case PresetBalance:
		t.channel, t.pool, t.rcvbuf, t.sndbuf = 2048, 4, 4*mib, 4*mib
		t.muxCon, t.muxReceive, t.muxStream = 4, 4*mib, mib/4
		t.kcpWindow, t.fecP = 512, 2
	case PresetAggressive:
		t.keepalive, t.heartbeat, t.channel, t.pool, t.aggressive = 60, 25, 8192, 32, true
		t.rcvbuf, t.sndbuf = 32*mib, 32*mib
		t.muxCon, t.muxFrame, t.muxReceive, t.muxStream = 16, 65535, 32*mib, 16*mib
		t.kcpWindow, t.fecP = 2048, 4
	case PresetThroughput:
		t.channel, t.rcvbuf, t.sndbuf = 8192, 32*mib, 32*mib
		t.muxFrame, t.muxReceive, t.muxStream = 65535, 64*mib, 32*mib
		t.kcpWindow, t.kcpTick, t.kcpAckNow, t.fecP = 4096, 20, false, 1
	}
	// A pooled connection of a muxed transport carries many of the users', so half as many do.
	if tr.muxed() && !named && preset != PresetBalance && preset != PresetThroughput {
		t.pool /= 2
	}
	if named {
		t.muxVersion = 1
	}
	return t
}

// files are what an end's BackPack configuration names beside it, by file name.
type files map[string][]byte

// endFiles is where one end's files lie: an absolute path without its extension, since BackPack
// runs in its configuration's folder.
type endFiles struct{ base string }

func (f endFiles) path(suffix string) string { return f.base + suffix }

// certificateFiles are the certificate, and on the end that shows it the key, a tunnel's TLS needs.
func certificateFiles(t Tunnel) (files, error) {
	s := t.Settings
	tr, _ := transportOfV2(s.Transport)
	shown := tr.tls || s.Transport == TransportNative || s.Transport == TransportXHTTP || s.Carrier == CarrierMASQUE
	if !t.onV2() || !shown {
		return nil, nil
	}
	shows := dialerOf(t) != t.Role
	if tr.tls && !shows {
		return nil, nil
	}
	cert, key, err := derivedCertificate(s.Token, tlsName(s))
	if err != nil {
		return nil, err
	}
	out := files{".crt": cert}
	if shows {
		out[".key"] = key
	}
	return out, nil
}

// protocolV2 is what a tunnel's forwarded ports carry; BackPack knows one answer for all of them.
func protocolV2(tcp, udp bool) string {
	switch {
	case tcp && udp:
		return ProtoBoth
	case udp:
		return ProtoUDP
	}
	return ProtoTCP
}

// carriesOf says which protocols forwards need; none at all counts as TCP.
func carriesOf(forwards []PortForward) (tcp, udp bool) {
	for _, f := range switchedOn(forwards) {
		tcp = tcp || f.Proto == ProtoTCP || f.Proto == ProtoBoth
		udp = udp || f.Proto == ProtoUDP || f.Proto == ProtoBoth
	}
	return tcp || !udp, udp
}

// exposure is the ports one end of a BackPack process serves, and what they carry.
type exposure struct {
	mappings []string
	tcp, udp bool
	// hosts says a port goes to another machine than the far end itself.
	hosts bool
}

func exposureOf(t Tunnel, forwards []PortForward, extra extraPorts, loopback bool) exposure {
	x := exposure{mappings: append(mappings(forwards, loopback), extra.mappings...), hosts: reachesMachines(forwards)}
	x.tcp, x.udp = carriesOf(forwards)
	x.tcp = x.tcp || extra.tcp
	x.udp = x.udp || extra.udp
	if t.Kind == KindReverse && t.Settings.Transport == "udp" {
		x.tcp, x.udp = false, true
	}
	return x
}

func (b *tomlWriter) text(key, value string) { b.line(key, tomlString(value)) }
func (b *tomlWriter) number(key string, value int) {
	b.line(key, strconv.Itoa(value))
}
func (b *tomlWriter) flag(key string, value bool) { b.line(key, strconv.FormatBool(value)) }

func (b *tomlWriter) ports(x exposure) {
	b.line("ports", tomlList(x.mappings))
	b.flag("accept_udp", x.udp)
	b.text("port_protocol", protocolV2(x.tcp, x.udp))
}

func anyAddr(port int) string { return "0.0.0.0:" + strconv.Itoa(port) }

// renderV2 writes the configuration of one end for BackPack v2.
func renderV2(t Tunnel, extra extraPorts, at endFiles) string {
	if t.Kind == KindReverse {
		tr, _ := transportOfV2(t.Settings.Transport)
		return renderReverseV2(t, tr, t.Role == RoleServer, t.Settings.Port, t.Settings.Token, exposureOf(t, t.Settings.Forwards, extra, true), at)
	}
	switch c := carrierV2(t.Settings.Carrier); {
	case c.name == CarrierPCK:
		return renderPckV2(t, t.Role == RoleServer, t.Settings.Port, t.Settings.Token, exposureOf(t, t.Settings.Forwards, extra, true))
	case c.name == CarrierAWG:
		return renderAWG(t)
	case c.kernel():
		return renderKernelCarrier(t)
	}
	return renderL3V2(t, at)
}

// renderReturnV2 writes the return tunnel, dialled by the end that dials the main one, since that is
// the way known to be open: pck when the client end dials, whose direct engine exposes ports on the
// side that dials, and the pck transport when the relay does, which exposes them on the other.
func renderReturnV2(t Tunnel) string {
	s := t.Settings
	port, token, exposes := ReturnPort(s.Port), returnToken(s.Token), t.Role == RoleClient
	x := exposureOf(Tunnel{}, s.ReverseForwards, extraPorts{}, true)
	if dialerOf(t) == RoleClient {
		return renderPckV2(t, exposes, port, token, x)
	}
	tr, _ := transportOfV2("pck")
	return renderReverseV2(t, tr, exposes, port, token, x, endFiles{})
}

// renderReverseV2 writes a [server] or [client] table with the keys, and the values, BackPack's
// own Setup gives it.
func renderReverseV2(t Tunnel, tr transportV2, exposes bool, port int, token string, x exposure, at endFiles) string {
	s := t.Settings
	own := port == s.Port
	tune := tuningOf(tr, s.Preset, exposes)
	b := header(t, port)
	if exposes {
		b.WriteString("[server]\n")
		if tr.managed() {
			b.text("bind_addr", derivedLoopback(token, port))
		} else {
			b.text("bind_addr", anyAddr(port))
		}
	} else {
		b.WriteString("[client]\n")
		if tr.managed() {
			b.text("remote_addr", derivedLoopback(token, port))
		} else {
			b.text("remote_addr", net.JoinHostPort(s.RemoteAddr, strconv.Itoa(port)))
		}
	}
	b.text("transport", tr.fileTransport())
	b.text("preset", s.Preset)
	b.text("token", token)
	if tr.proof {
		// Setup asks it of the client end alone; here both ends are v2, so neither takes the handshake
		// that sends the token as it is.
		b.text("peer_auth", "required")
	}
	b.number("keepalive_period", tune.keepalive)
	b.flag("nodelay", true)
	if exposes {
		b.number("channel_size", tune.channel)
		b.number("heartbeat", tune.heartbeat)
	} else {
		b.number("connection_pool", tune.pool)
		b.flag("aggressive_pool", tune.aggressive)
		if tune.retries {
			b.number("retry_interval", 3)
			b.number("dial_timeout", 10)
		}
	}
	b.text("log_level", "info")
	// The panel owns the host's tuning, and the unit forbids most of it anyway.
	b.flag("skip_optz", true)
	if tune.rcvbuf > 0 {
		b.number("so_rcvbuf", tune.rcvbuf)
		b.number("so_sndbuf", tune.sndbuf)
	}
	if tr.kcp() {
		b.kcp(tune, s)
	}
	if own {
		b.wrapping(tr, s)
	}
	if exposes && tr.tls {
		b.text("tls_cert", at.path(".crt"))
		b.text("tls_key", at.path(".key"))
	}
	if tr.muxed() {
		key := "mux_session"
		if exposes {
			key = "mux_con"
		}
		b.number(key, tune.muxCon)
		b.number("mux_version", tune.muxVersion)
		b.number("mux_framesize", tune.muxFrame)
		b.number("mux_recievebuffer", tune.muxReceive)
		b.number("mux_streambuffer", tune.muxStream)
	}
	if exposes {
		if tr.proxy {
			b.flag("proxy_protocol", own && s.ProxyProtocol)
		}
		b.ports(x)
	}
	b.flag("sniffer", false)
	b.number("web_port", 0)
	if tr.managed() {
		b.helper(t, tr, exposes, at)
	}
	return b.String()
}

func (b *tomlWriter) kcp(tune tuningV2, s TunnelSettings) {
	data, parity := tune.fecD, tune.fecP
	if s.FECData > 0 {
		data, parity = s.FECData, s.FECParity
	}
	b.number("kcp_mtu", 1250)
	b.number("kcp_interval", tune.kcpTick)
	b.number("kcp_resend", 2)
	b.number("kcp_nodelay", 1)
	b.number("kcp_nocongestion", 1)
	b.number("kcp_sndwnd", tune.kcpWindow)
	b.number("kcp_rcvwnd", tune.kcpWindow)
	b.flag("kcp_acknodelay", tune.kcpAckNow)
	b.number("kcp_datashards", data)
	b.number("kcp_parityshards", parity)
}

// coversWithPorts are the covers of chameleon that may take a port of their own, in the order of
// TunnelSettings.CoverPorts; ledger keeps the tunnel port, which carries the control channel.
var coversWithPorts = []string{"sudoku", "entropy", "stealth+"}

// wrapping writes what the two ends agree on beyond the transport: encryption, padding and stripe.
func (b *tomlWriter) wrapping(tr transportV2, s TunnelSettings) {
	mode := s.Encryption
	if tr.mode != "" {
		mode = tr.mode
	}
	if mode != "" {
		b.text("encryption", mode)
	}
	if s.Splash {
		b.flag("splash", true)
	}
	if tr.name == TransportChameleon && len(s.CoverPorts) == len(coversWithPorts) {
		covers := []string{"ledger"}
		for i, name := range coversWithPorts {
			covers = append(covers, name+":"+strconv.Itoa(s.CoverPorts[i]))
		}
		b.line("chameleon", tomlList(covers))
	}
	if s.Stripe > 0 {
		b.text("speed", "stripe")
		b.number("stripe_conns", s.Stripe)
	}
}

// helper writes the table of the program that carries the tunnel's connections: only the relay's end
// names a private key, and both name the identity the token gives them.
func (b *tomlWriter) helper(t Tunnel, tr transportV2, exposes bool, at endFiles) {
	s := t.Settings
	side, end := "client", 1
	if exposes {
		side, end = "server", 0
	}
	table := "xray"
	if tr.name == TransportNative {
		table = "naive"
	}
	fmt.Fprintf(b, "\n[%s.%s]\n", side, table)
	b.text("binary", helpers.path(tr.helpers[end]))
	if exposes {
		b.text("listen", anyAddr(s.Port))
	} else {
		b.text("server", net.JoinHostPort(s.RemoteAddr, strconv.Itoa(s.Port)))
	}
	switch tr.name {
	case TransportNative:
		b.text("username", "backpack")
		b.text("password", fmt.Sprintf("%x", derive(s.Token, "proxy password", 16)))
	case TransportXHTTP:
		b.text("mode", "xhttp")
		b.text("uuid", derivedUUID(s.Token))
		b.text("server_name", tlsName(s))
		b.text("path", "/"+fmt.Sprintf("%x", derive(s.Token, "xhttp path", 12)))
	case TransportVision:
		b.text("mode", "vision")
		b.text("uuid", derivedUUID(s.Token))
		b.text("server_name", s.SNI)
		b.text("short_id", fmt.Sprintf("%x", derive(s.Token, "vision short id", 8)))
		key := x25519Key(s.Token, "vision key")
		if exposes {
			b.text("private_key", base64URL(key.Bytes()))
			b.text("target", s.SNI+":443")
		} else {
			b.text("public_key", base64URL(key.PublicKey().Bytes()))
		}
		return
	}
	if exposes {
		b.text("certificate", at.path(".crt"))
		b.text("key", at.path(".key"))
	} else {
		b.text("ca_file", at.path(".crt"))
	}
}

// renderPckV2 is BackPack's direct pck: the side with the ports dials, and the other one dials each
// connection's target on its own loopback. It has no interface and no tunnel addresses.
func renderPckV2(t Tunnel, exposes bool, port int, token string, x exposure) string {
	b := header(t, port)
	b.WriteString("[l3]\n")
	if exposes {
		b.text("mode", "dial")
		b.text("addr", net.JoinHostPort(t.Settings.RemoteAddr, strconv.Itoa(port)))
	} else {
		b.text("mode", "listen")
		b.text("addr", anyAddr(port))
	}
	b.text("token", token)
	b.text("carrier", CarrierPCK)
	b.text("preset", t.Settings.Preset)
	switch {
	case exposes:
		b.ports(x)
	case x.hosts:
		// Without it the far end serves only itself; the other side holds the tunnel's secret.
		b.flag("pck_remote_targets", true)
	}
	return b.String()
}

// queueV2 is what Setup writes for a carrier with an interface: how many packets the kernel may hold
// for it and the socket buffers behind it; fq_codel keeps the longer queues from becoming delay.
func queueV2(preset string) (queue, sockbuf int) {
	switch preset {
	case PresetBalance:
		return 1024, 4 * mib
	case PresetAggressive:
		return 16384, 32 * mib
	}
	return 4096, 8 * mib
}

func renderL3V2(t Tunnel, at endFiles) string {
	s := t.Settings
	b := header(t, s.Port)
	b.WriteString("[l3]\n")
	dials := s.Dialer == t.Role
	if dials {
		b.text("mode", "dial")
		b.text("addr", net.JoinHostPort(s.RemoteAddr, strconv.Itoa(s.Port)))
	} else {
		b.text("mode", "listen")
		b.text("addr", anyAddr(s.Port))
	}
	b.text("token", s.Token)
	b.text("carrier", s.Carrier)
	if s.Carrier == CarrierSNI && s.SNI != "" {
		b.text("sni_domain", s.SNI)
	}
	b.text("encap", "gre")
	b.text("iface", t.Device())
	b.text("local_ip", s.LocalIP)
	b.text("peer_ip", s.PeerIP)
	// BackPack measures the path once it is up and lowers this where it must.
	b.number("mtu", mtuV2(s))
	queue, sockbuf := queueV2(s.Preset)
	b.text("preset", s.Preset)
	b.number("txqueuelen", queue)
	b.text("qdisc", "fq_codel")
	b.number("sockbuf", sockbuf)
	if s.FECData > 0 {
		b.number("fec_data", s.FECData)
		b.number("fec_parity", s.FECParity)
		if s.FECAuth {
			b.flag("fec_auth", true)
		}
	}
	if t.rawDevice != "" {
		b.text("pck_interface", t.rawDevice)
	}
	if s.Carrier == CarrierSpoof {
		b.spoof(s)
	}
	if s.Carrier == CarrierMASQUE {
		b.text("masque_target", derivedLoopback(s.Token, s.Port))
		b.text("masque_server_name", tlsName(s))
		if dials {
			b.text("masque_ca", at.path(".crt"))
		} else {
			b.text("masque_cert", at.path(".crt"))
			b.text("masque_key", at.path(".key"))
		}
	}
	if exposed := t.Exposed(); len(exposed) > 0 {
		b.ports(exposureOf(t, exposed, extraPorts{}, false))
	}
	return b.String()
}

func mtuV2(s TunnelSettings) int {
	if s.MTU != 0 {
		return s.MTU
	}
	return carrierV2(s.Carrier).mtu
}

func (b *tomlWriter) spoof(s TunnelSettings) {
	sp := *s.Spoof
	b.text("spoof_profile", sp.Profile)
	b.text("spoof_peer_ip", s.RemoteAddr)
	if len(sp.Sources) > 0 {
		b.text("spoof_src_ip", sp.Sources[0])
	}
	if len(sp.Sources) > 1 {
		b.line("spoof_src_pool", tomlList(sp.Sources))
	}
	// A profile without ports or an identifier is told from strangers' packets by its source alone.
	if len(sp.PeerSources) == 1 {
		b.text("spoof_peer_src_ip", sp.PeerSources[0])
	}
	if sp.Stealth {
		b.flag("spoof_padding", true)
		b.number("spoof_padding_max", 64)
		b.flag("spoof_ttl_jitter", true)
		b.flag("spoof_random_dscp", true)
		b.flag("spoof_shuffle_port", true)
		b.number("spoof_port_min", 49152)
		b.number("spoof_port_max", 65535)
		if sp.Profile == "tcp" {
			b.flag("spoof_fake_tls", true)
		}
	}
}

// renderAWG writes BackPack's AmneziaWG pair: a listener with a port, and a dialler with an endpoint.
func renderAWG(t Tunnel) string {
	s := t.Settings
	id := deriveAWG(s.Token, t.Role)
	b := header(t, s.Port)
	b.WriteString("[awg]\n")
	b.text("interface", t.Device())
	b.text("address", hostPrefix(s.LocalIP))
	b.text("peer_address", hostPrefix(s.PeerIP))
	if s.Dialer == t.Role {
		b.number("listen_port", 0)
		b.text("endpoint", net.JoinHostPort(s.RemoteAddr, strconv.Itoa(s.Port)))
		b.number("keepalive", 20)
	} else {
		b.number("listen_port", s.Port)
		b.number("keepalive", 0)
	}
	b.text("private_key", id.private)
	b.text("peer_public_key", id.peerPublic)
	b.text("preshared_key", id.preshared)
	b.number("mtu", mtuV2(s))
	b.nativePorts(t)
	b.WriteString("\n[awg.obfuscation]\n")
	b.number("junk_count", 4)
	b.number("junk_min", 40)
	b.number("junk_max", 120)
	for _, key := range []string{"s1", "s2", "s3", "s4"} {
		b.number(key, 16)
	}
	for i, h := range id.headers {
		b.text("h"+strconv.Itoa(i+1), h)
	}
	b.text("header_protection_key", id.headerKey)
	b.number("content_padding", 16)
	return b.String()
}

// hostPrefix is an address alone, as a /32: an AmneziaWG pair routes its peer and nothing else.
func hostPrefix(addr string) string {
	ip, _, _ := strings.Cut(addr, "/")
	return ip + "/32"
}

// nativePorts writes the ports of the tables that have no port_protocol: TCP, and UDP beside it.
func (b *tomlWriter) nativePorts(t Tunnel) {
	if exposed := t.Exposed(); len(exposed) > 0 {
		b.line("ports", tomlList(mappings(exposed, false)))
		b.flag("accept_udp", acceptsUDP(exposed))
	}
}

// renderKernelCarrier writes one of the kernel links BackPack sets up with ip(8). Its role decides
// only who may list ports, so an end that has some calls itself iran.
func renderKernelCarrier(t Tunnel) string {
	s := t.Settings
	b := header(t, s.Port)
	b.WriteString("[kernel]\n")
	b.text("method", s.Carrier)
	role := "kharej"
	if t.Role == RoleServer || len(t.Exposed()) > 0 {
		role = "iran"
	}
	b.text("role", role)
	b.text("local_addr", s.LocalAddr)
	b.text("remote_addr", s.RemoteAddr)
	b.text("local_ip", s.LocalIP)
	b.text("peer_ip", s.PeerIP)
	b.text("interface", t.Device())
	b.text("token", s.Token)
	if carrierV2(s.Carrier).listens != "" {
		b.number("port", s.Port)
	}
	b.number("mtu", mtuV2(s))
	if s.Carrier == CarrierXGRE {
		b.flag("gre_ignore_df", t.Role == RoleServer)
	}
	if s.Key != 0 {
		b.line("id", strconv.FormatUint(uint64(s.Key), 10))
	}
	b.nativePorts(t)
	return b.String()
}

// onThisServer fills what a v2 end's file must name of the server it runs on: the address a kernel
// carrier's link leaves from, and the interface sni listens on where that is not the default route's.
func onThisServer(t Tunnel) (Tunnel, error) {
	s := &t.Settings
	switch {
	case !t.onV2():
	case carrierV2(s.Carrier).kernel() && s.LocalAddr == "":
		if s.LocalAddr = routeSource(s.RemoteAddr); s.LocalAddr == "" {
			return t, fmt.Errorf("tunnel: this server has no route to %s", s.RemoteAddr)
		}
	case s.Carrier == CarrierSNI && s.LocalAddr != "" && !t.namesPeer():
		if t.rawDevice = deviceWith(s.LocalAddr); t.rawDevice == "" {
			return t, fmt.Errorf("tunnel: this server has no address %s; correct this server's address in the tunnel", s.LocalAddr)
		}
	}
	return t, nil
}

// routeSource is the address this server reaches remote from.
func routeSource(remote string) string {
	out, err := host.run("ip", "-4", "route", "get", remote)
	if err != nil {
		return ""
	}
	fields := strings.Fields(out)
	if i := slices.Index(fields, "src"); i >= 0 && i+1 < len(fields) {
		return fields[i+1]
	}
	return ""
}

// deviceWith is the interface that holds an address of this server.
func deviceWith(addr string) string {
	out, err := host.run("ip", "-4", "-o", "addr", "show", "to", addr)
	if err != nil {
		return ""
	}
	if fields := strings.Fields(out); len(fields) > 1 {
		return fields[1]
	}
	return ""
}

// fingerprint is a comment that changes with the files, so a new certificate restarts BackPack.
func (f files) fingerprint() string {
	if len(f) == 0 {
		return ""
	}
	sum := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(f)) {
		sum.Write([]byte(name))
		sum.Write(f[name])
	}
	return fmt.Sprintf("# %x\n", sum.Sum(nil)[:8])
}

// write puts the files beside a configuration, readable by root alone.
func (f files) write(base string) error {
	for name, content := range f {
		if err := os.WriteFile(base+name, content, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// removeBeside removes what lies beside a configuration: its files, and what BackPack left there.
func removeBeside(base string) {
	dir, name := filepath.Split(base)
	for _, path := range []string{
		base + ".crt", base + ".key", base + ".metrics.json",
		filepath.Join(dir, "."+name+".peer"), filepath.Join(dir, "."+name+".compat"),
	} {
		_ = os.Remove(path)
	}
}

// backPackLinkAlias starts the alias BackPack gives a kernel link of its own, before the link's name.
const backPackLinkAlias = "backpack-kernel:"

// removeBackPackLink takes down a kernel link whose BackPack was killed before it could; the next
// start of the same tunnel does so by itself, a deleted one never starts again.
func removeBackPackLink(dev string) {
	if alias, err := host.read(sysNet(dev, "ifalias")); err == nil && alias == backPackLinkAlias+dev {
		_, _ = host.run("ip", "link", "del", "dev", dev)
	}
}

// checkFOU says what to do when the kernel's UDP encapsulation is not loaded: the service may not
// load modules, and BackPack's own try fails there without a word on how to help it.
func checkFOU(t Tunnel) error {
	if !t.onV2() || (t.Settings.Carrier != CarrierFOUGRE && t.Settings.Carrier != CarrierGUEIPIP) {
		return nil
	}
	if out, err := host.run("ip", "fou", "show"); err != nil {
		return fmt.Errorf("tunnel: %s needs the kernel module fou, which is not loaded on this server; run \"modprobe fou\", and where the kernel has none, as some cloud kernels, install linux-modules-extra-$(uname -r) or choose another protocol (%s)", t.Settings.Carrier, out)
	}
	return nil
}
