package wgquick

import (
	"crypto/ecdh"
	"crypto/hmac"
	"encoding/base64"
	"encoding/binary"
	"hash"
	"net/netip"

	"golang.org/x/crypto/blake2s"
	"golang.org/x/crypto/chacha20poly1305"
)

// WireGuard drops a handshake from a key it does not hold without a word to anyone, so a peer
// kept off an interface could knock for ever unseen. The first message of a handshake names
// the sender's key, sealed to the server's: the panel, which has that key too, reads it there.

const (
	initiationSize = 148
	// Offsets in the initiation: type and reserved, sender index, ephemeral key, sealed static key.
	initiationEphemeral = 8
	initiationStatic    = 40
	initiationTimestamp = 88
)

// knock is a handshake initiation seen arriving, before WireGuard or a filter saw it.
type knock struct {
	from   netip.AddrPort
	port   int
	packet [initiationSize]byte
}

// parseKnock reads an IP packet; false for anything but a handshake initiation.
func parseKnock(ip []byte) (knock, bool) {
	var k knock
	var src netip.Addr
	var udp []byte
	switch {
	case len(ip) >= 20 && ip[0]>>4 == 4:
		head := int(ip[0]&0x0f) * 4
		// The offset bits: a later fragment has no UDP header.
		if ip[9] != 17 || head < 20 || len(ip) < head || binary.BigEndian.Uint16(ip[6:])&0x1fff != 0 {
			return k, false
		}
		src, udp = netip.AddrFrom4([4]byte(ip[12:16])), ip[head:]
	case len(ip) >= 40 && ip[0]>>4 == 6 && ip[6] == 17:
		src, udp = netip.AddrFrom16([16]byte(ip[8:24])), ip[40:]
	default:
		return k, false
	}
	if len(udp) < 8+initiationSize || binary.BigEndian.Uint16(udp[4:]) != 8+initiationSize || binary.LittleEndian.Uint32(udp[8:]) != 1 {
		return k, false
	}
	k.from = netip.AddrPortFrom(src, binary.BigEndian.Uint16(udp))
	k.port = int(binary.BigEndian.Uint16(udp[2:]))
	copy(k.packet[:], udp[8:])
	return k, true
}

// senderOf returns the public key a handshake initiation carries, opened with the key of the
// server it was sent to; false when it was sealed to another key or tampered with.
func senderOf(serverPrivate string, packet []byte) (string, bool) {
	raw, err := base64.StdEncoding.DecodeString(serverPrivate)
	if err != nil || len(packet) != initiationSize {
		return "", false
	}
	private, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return "", false
	}
	sealed := packet[initiationStatic:initiationTimestamp]
	ephemeral, err := ecdh.X25519().NewPublicKey(packet[initiationEphemeral:initiationStatic])
	if err != nil {
		return "", false
	}
	shared, err := private.ECDH(ephemeral)
	if err != nil {
		return "", false
	}

	// Noise IKpsk2 up to the initiator's static key, section 5.4.2 of the WireGuard paper.
	chain := blake2s.Sum256([]byte("Noise_IKpsk2_25519_ChaChaPoly_BLAKE2s"))
	transcript := digest(chain[:], []byte("WireGuard v1 zx2c4 Jason@zx2c4.com"))
	transcript = digest(transcript, private.PublicKey().Bytes())
	transcript = digest(transcript, ephemeral.Bytes())
	next := mac(mac(chain[:], ephemeral.Bytes()), []byte{1})
	secret := mac(next, shared)
	key := mac(secret, append(mac(secret, []byte{1}), 2))
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return "", false
	}
	static, err := aead.Open(nil, make([]byte, chacha20poly1305.NonceSize), sealed, transcript)
	if err != nil {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(static), true
}

func digest(parts ...[]byte) []byte {
	h, _ := blake2s.New256(nil)
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

func mac(key, message []byte) []byte {
	h := hmac.New(func() hash.Hash {
		h, _ := blake2s.New256(nil)
		return h
	}, key)
	h.Write(message)
	return h.Sum(nil)
}
