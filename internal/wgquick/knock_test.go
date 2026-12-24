package wgquick

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"
)

// silentTun is a tunnel device nothing is ever sent through.
type silentTun struct {
	events chan tun.Event
	closed chan struct{}
}

func (s *silentTun) File() *os.File { return nil }
func (s *silentTun) Read([][]byte, []int, int) (int, error) {
	<-s.closed
	return 0, os.ErrClosed
}
func (s *silentTun) Write(b [][]byte, _ int) (int, error) { return len(b), nil }
func (s *silentTun) MTU() (int, error)                    { return 1420, nil }
func (s *silentTun) Name() (string, error)                { return "silent", nil }
func (s *silentTun) Events() <-chan tun.Event             { return s.events }
func (s *silentTun) BatchSize() int                       { return 1 }
func (s *silentTun) Close() error {
	close(s.closed)
	close(s.events)
	return nil
}

// realInitiation has WireGuard's own Go implementation open a handshake towards a server and
// returns the message it sends, with the client's public key.
func realInitiation(t *testing.T, serverPublic []byte) (packet []byte, clientPublic string) {
	t.Helper()
	server, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	private, public := newKeypair(t)
	dev := device.NewDevice(&silentTun{events: make(chan tun.Event), closed: make(chan struct{})}, conn.NewDefaultBind(), device.NewLogger(device.LogLevelSilent, ""))
	defer dev.Close()
	config := "private_key=" + hex.EncodeToString(private) + "\npublic_key=" + hex.EncodeToString(serverPublic) + "\nendpoint=" + server.LocalAddr().String() +
		"\npersistent_keepalive_interval=1\nallowed_ip=0.0.0.0/0\n"
	if err := dev.IpcSet(config); err != nil {
		t.Fatal(err)
	}
	if err := dev.Up(); err != nil {
		t.Fatal(err)
	}
	_ = server.SetReadDeadline(time.Now().Add(10 * time.Second))
	buffer := make([]byte, 2048)
	n, _, err := server.ReadFrom(buffer)
	if err != nil {
		t.Fatalf("the client sent nothing: %v", err)
	}
	return buffer[:n], public
}

func TestHandshakeNamesItsSender(t *testing.T) {
	serverPrivate, serverPublic := newKeypair(t)
	rawPublic, _ := base64.StdEncoding.DecodeString(serverPublic)
	packet, client := realInitiation(t, rawPublic)
	private := base64.StdEncoding.EncodeToString(serverPrivate)

	if got, ok := senderOf(private, packet); !ok || got != client {
		t.Fatalf("sender = %q, %v; want %q", got, ok, client)
	}
	other, _ := newKeypair(t)
	if got, ok := senderOf(base64.StdEncoding.EncodeToString(other), packet); ok {
		t.Fatalf("another server's key opened the handshake as %q", got)
	}
	packet[initiationStatic+3] ^= 1
	if got, ok := senderOf(private, packet); ok {
		t.Fatalf("a tampered handshake was read as %q", got)
	}
}

func udp4(from, to netip.AddrPort, payload []byte) []byte {
	ip := make([]byte, 28+len(payload))
	ip[0], ip[9] = 0x45, 17
	src, dst := from.Addr().As4(), to.Addr().As4()
	copy(ip[12:], src[:])
	copy(ip[16:], dst[:])
	binary.BigEndian.PutUint16(ip[20:], from.Port())
	binary.BigEndian.PutUint16(ip[22:], to.Port())
	binary.BigEndian.PutUint16(ip[24:], uint16(8+len(payload)))
	copy(ip[28:], payload)
	return ip
}

func TestOnlyHandshakeInitiationsAreKnocks(t *testing.T) {
	from, to := netip.MustParseAddrPort("203.0.113.9:4000"), netip.MustParseAddrPort("192.0.2.1:51820")
	initiation := append([]byte{1, 0, 0, 0}, make([]byte, initiationSize-4)...)
	k, ok := parseKnock(udp4(from, to, initiation))
	if !ok || k.from != from || k.port != 51820 {
		t.Fatalf("knock = %v at %d, %v", k.from, k.port, ok)
	}

	v6 := make([]byte, 48+initiationSize)
	v6[0], v6[6] = 0x60, 17
	from6 := netip.MustParseAddrPort("[2001:db8::9]:4000")
	src6 := from6.Addr().As16()
	copy(v6[8:], src6[:])
	copy(v6[40:], udp4(from, to, initiation)[20:])
	if k, ok := parseKnock(v6); !ok || k.from != from6 || k.port != 51820 {
		t.Fatalf("over IPv6: knock = %v at %d, %v", k.from, k.port, ok)
	}

	fragment := udp4(from, to, initiation)
	fragment[7] = 1
	response := udp4(from, to, append([]byte{2, 0, 0, 0}, make([]byte, initiationSize-4)...))
	tcp := udp4(from, to, initiation)
	tcp[9] = 6
	for name, packet := range map[string][]byte{
		"a later fragment": fragment, "another message type": response, "TCP": tcp,
		"a longer datagram": udp4(from, to, append(initiation, 0)), "cut short": udp4(from, to, initiation)[:100], "nothing": nil,
	} {
		if k, ok := parseKnock(packet); ok {
			t.Errorf("%s was taken for a knock from %s", name, k.from)
		}
	}
}

func newKeypair(t *testing.T) (private []byte, public string) {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key.Bytes(), base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
}
