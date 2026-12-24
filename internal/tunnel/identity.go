package tunnel

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"strconv"
	"time"
)

// derive makes n bytes for one purpose out of a tunnel's token. Both ends hold the token, so both
// make the same keys, names and passwords, and none of them is stored, shown or sent.
func derive(token, purpose string, n int) []byte {
	out, err := hkdf.Key(sha256.New, []byte(token), []byte("manifold backpack v2"), purpose, n)
	if err != nil {
		panic("tunnel: deriving " + purpose + ": " + err.Error())
	}
	return out
}

// derivedLoopback is where v2 joins BackPack to a helper program: an address of this tunnel's own, on
// both ends alike. The tunnel port is in it because an admin may give several tunnels one secret.
func derivedLoopback(token string, port int) string {
	b := derive(token, "loopback "+strconv.Itoa(port), 3)
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 128 | b[0], b[1], b[2]}), HealthPort).String()
}

func derivedUUID(token string) string {
	b := derive(token, "uuid", 16)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// derivedName stands in for a domain when none is given: the name need not point anywhere,
// since the client end dials the address and checks the certificate against its own copy.
func derivedName(token string) string {
	b := derive(token, "name", 8)
	for i := range b {
		b[i] = 'a' + b[i]%26
	}
	return "cdn-" + string(b) + ".com"
}

// tlsName is the name a tunnel's certificate carries.
func tlsName(s TunnelSettings) string {
	if s.SNI != "" {
		return s.SNI
	}
	return derivedName(s.Token)
}

func x25519Key(token, purpose string) *ecdh.PrivateKey {
	key, err := ecdh.X25519().NewPrivateKey(derive(token, purpose, 32))
	if err != nil {
		panic("tunnel: " + purpose + ": " + err.Error())
	}
	return key
}

// Certificates are dated once and for all, so both ends make the same bytes on any day.
var (
	certNotBefore = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	certNotAfter  = time.Date(2046, 1, 1, 0, 0, 0, 0, time.UTC)
)

// derivedCertificate makes the certificate a tunnel's TLS shows for name, and its key. The two ends
// need no exchange: the one that dials trusts exactly this certificate and nothing else.
func derivedCertificate(token, name string) (certPEM, keyPEM []byte, err error) {
	curve := elliptic.P256()
	// 48 bytes reduced modulo the group order leave no bias worth naming (FIPS 186-5, A.2.1).
	d := new(big.Int).SetBytes(derive(token, "certificate key", 48))
	d.Mod(d, new(big.Int).Sub(curve.Params().N, big.NewInt(1))).Add(d, big.NewInt(1))
	key, err := ecdsa.ParseRawPrivateKey(curve, d.FillBytes(make([]byte, 32)))
	if err != nil {
		return nil, nil, fmt.Errorf("tunnel: certificate key: %w", err)
	}
	serial := new(big.Int).SetBytes(derive(token, "certificate serial "+name, 16))
	serial.SetBit(serial, 127, 0).SetBit(serial, 126, 1)
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: name}, NotBefore: certNotBefore, NotAfter: certNotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, SignatureAlgorithm: x509.ECDSAWithSHA256,
	}
	if ip := net.ParseIP(name); ip != nil {
		template.IPAddresses = []net.IP{ip}
	} else {
		template.DNSNames = []string{name}
	}
	// No random source makes ECDSA sign as RFC 6979 says: the same bytes every time.
	der, err := x509.CreateCertificate(nil, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("tunnel: certificate: %w", err)
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}), nil
}

// awgIdentity is what an AmneziaWG pair shares and each end's own keys, BackPack's own pair maker's
// shape with every random value drawn from the token instead.
type awgIdentity struct {
	private, peerPublic, preshared, headerKey string
	headers                                   [4]string
}

func deriveAWG(token, role string) awgIdentity {
	enc := base64.StdEncoding.EncodeToString
	id := awgIdentity{
		private:    enc(x25519Key(token, "awg "+role).Bytes()),
		peerPublic: enc(x25519Key(token, "awg "+Opposite(role)).PublicKey().Bytes()),
		preshared:  enc(derive(token, "awg preshared", 32)),
		headerKey:  enc(derive(token, "awg header key", 32)),
	}
	b := derive(token, "awg headers", 16)
	for i := range id.headers {
		low := uint64(binary.LittleEndian.Uint32(b[i*4:]))%0x10000000 + uint64(i+1)*0x20000000
		id.headers[i] = strconv.FormatUint(low, 10) + "-" + strconv.FormatUint(low+1023, 10)
	}
	return id
}
