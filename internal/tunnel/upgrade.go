package tunnel

import (
	"errors"
	"fmt"
	"slices"
)

// What moving a tunnel to BackPack v2 changes beyond the release, for the admin to read first.
const (
	// UpgradeOtherProtocol says v2 no longer has the tunnel's own kind and the nearest one takes its place.
	UpgradeOtherProtocol = "protocol"
	// UpgradeNoInterface says the tunnel addresses go: ports then reach the other end's 127.0.0.1.
	UpgradeNoInterface = "noInterface"
	// UpgradeSharedBuffers says that phones which stop reading can hold up everyone: direct pck has two
	// sessions of 8 MiB for all its users, up to half of one for a single user, and no setting for it.
	UpgradeSharedBuffers = "sharedBuffers"
	// UpgradeNewToken says the secret is too short for v2 and is replaced.
	UpgradeNewToken = "newToken"
)

// Protocol names what carries a tunnel: a kernel kind, reverse:<transport> or l3:<carrier>.
func (t Tunnel) Protocol() string {
	switch t.Kind {
	case KindReverse:
		return KindReverse + ":" + t.Settings.Transport
	case KindL3:
		return KindL3 + ":" + t.Settings.Carrier
	}
	return t.Kind
}

// OnV1 reports whether an end runs on BackPack v1, which a move to v2 is for.
func (t Tunnel) OnV1() bool { return isBackPack(t.Kind) && !t.onV2() }

// OnV2 reports whether an end runs on BackPack v2.
func (t Tunnel) OnV2() bool { return t.onV2() }

// UpgradeV2 is the end t would be on BackPack v2, with the same pair, ports and port number, and what
// that changes. Both ends have to be moved: the two releases do not speak to each other. publicAddr is
// how the other end reaches this server, since some kinds take only an address of one sort.
func UpgradeV2(t Tunnel, publicAddr string) (Tunnel, []string, error) {
	if !t.OnV1() {
		return t, nil, errors.New("tunnel: this tunnel does not run on BackPack 1")
	}
	// Rows saved before either side could dial name no dialler, and v2's usual one may differ.
	t.Settings.Dialer = dialerOf(t)
	s := t.Settings
	s.Engine, s.Preset = EngineV2, PresetTurbo
	var changes []string
	if len(s.Token) < derivedTokenMin {
		s.Token = NewToken()
		changes = append(changes, UpgradeNewToken)
	}
	var err error
	for _, near := range nearestV2(t) {
		moved := t
		moved.Kind, moved.Settings = near.kind, s
		moved.Settings.Transport, moved.Settings.Carrier = near.transport, near.carrier
		if c := carrierV2(near.carrier); s.MTU != 0 && (s.MTU < c.mtuRange[0] || s.MTU > c.mtuRange[1]) {
			moved.Settings.MTU = 0
		}
		if moved, err = Normalize(moved); err != nil {
			continue
		}
		if _, err = Normalize(Mirror(moved, publicAddr)); err != nil {
			continue
		}
		if moved.Protocol() != t.Protocol() {
			changes = append(changes, UpgradeOtherProtocol)
		}
		if t.HasInterface() && !moved.HasInterface() {
			changes = append(changes, UpgradeNoInterface)
		}
		if moved.Settings.Carrier == CarrierPCK {
			changes = append(changes, UpgradeSharedBuffers)
		}
		return moved, changes, nil
	}
	return t, nil, fmt.Errorf("tunnel: BackPack 2 has nothing close to %s that fits this tunnel (%w); make a new tunnel instead", t.Protocol(), err)
}

type protocolChoice struct{ kind, transport, carrier string }

// nearestV2 lists what may take a v1 tunnel's place, nearest first: the same protocol where v2 has it,
// else one the same side dials over the same IP protocol.
func nearestV2(t Tunnel) []protocolChoice {
	s := t.Settings
	direct := func(names ...string) (out []protocolChoice) {
		for _, name := range names {
			out = append(out, protocolChoice{kind: KindL3, carrier: name})
		}
		return out
	}
	relayDials := dialerOf(t) == RoleServer
	switch {
	case t.Kind == KindReverse && relayDials:
		return direct(CarrierPCK)
	case t.Kind == KindReverse:
		return []protocolChoice{{kind: KindReverse, transport: s.Transport}}
	case s.Carrier == CarrierPCK && !relayDials:
		return []protocolChoice{{kind: KindReverse, transport: "pck"}}
	case s.Carrier == "quic" && !relayDials:
		return direct(CarrierMASQUE, CarrierAWG, CarrierXDI)
	case slices.Contains([]string{"udp", "quic"}, s.Carrier):
		return direct(CarrierAWG, CarrierXDI)
	}
	return direct(s.Carrier)
}
