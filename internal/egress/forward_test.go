package egress

import (
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestApplyForwardsSendsThePortsThroughTheTunnel(t *testing.T) {
	relay, user := netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("198.51.100.9")
	f := &fakeSystem{
		commands: map[string]bool{"nft": true, "iptables": true}, own: []netip.Addr{relay},
		flows: []Flow{
			{Proto: "udp", Src: user, Dst: relay, DstPort: 2201, ReplySrc: relay, ReplyPort: 2201, Open: true},
			{Proto: "udp", Src: user, Dst: relay, DstPort: 2202, ReplySrc: relay, ReplyPort: 2202, Open: true},
			{Proto: "udp", Src: user, Dst: netip.MustParseAddr("1.1.1.1"), DstPort: 2201, ReplySrc: netip.MustParseAddr("1.1.1.1"), ReplyPort: 2201, Open: true},
		},
	}
	useFake(t, f)
	rules := []PortForward{
		{Proto: "tcp", Low: 443, High: 443, TargetLow: 443},
		{Proto: "udp", Low: 2201, High: 2201, TargetLow: 22},
		{Proto: "tcp", Low: 10000, High: 10009, TargetLow: 10000},
		{Proto: "udp", Low: 3000, High: 3002, TargetLow: 4000},
	}
	if err := ApplyForwards("tf3", "mft3", netip.MustParseAddr("10.80.0.2"), rules, true); err != nil {
		t.Fatal(err)
	}
	tx := f.written()
	if len(tx) != 1 {
		t.Fatalf("%d transactions, want one so that no packet meets half of it", len(tx))
	}
	for _, want := range []string{
		"add table ip6 manifold_tf3\ndelete table ip6 manifold_tf3\nadd table ip manifold_tf3\ndelete table ip manifold_tf3\ntable ip manifold_tf3 {\n",
		"\t\ttcp dport 443 dnat to 10.80.0.2:443\n",
		"\t\tudp dport 2201 dnat to 10.80.0.2:22\n",
		"\t\ttcp dport 10000-10009 dnat to 10.80.0.2\n",
		"\t\tudp dport 3000-3002 dnat to 10.80.0.2 : udp dport map { 3000 : 4000, 3001 : 4001, 3002 : 4002 }\n",
		"\t\tiifname != \"mft3\" fib daddr type local jump to_target\n",
		"\t\toifname \"mft3\" masquerade\n",
		"\t\tiifname \"mft3\" tcp flags & (syn | rst) == syn tcp option maxseg size set rt mtu\n",
		"\t\toifname \"mft3\" tcp flags & (syn | rst) == syn tcp option maxseg size set rt mtu\n",
	} {
		if !strings.Contains(tx[0], want) {
			t.Errorf("the transaction lacks %q:\n%s", want, tx[0])
		}
	}
	nftCheck(t, tx[0])
	if !f.forwarding {
		t.Fatal("IPv4 forwarding was not turned on")
	}
	if len(f.flows) != 2 || f.flows[0].DstPort != 2202 || f.flows[1].Dst == relay {
		t.Fatalf("tracked after the forward: %+v; want only the relay's own flow to 2201 forgotten", f.flows)
	}
	got := strings.Join(f.argvs(), "\n")
	if !strings.Contains(got, `iptables -w 5 -I FORWARD 1 -o mft3 -m comment --comment manifold:tf3 -j ACCEPT`) {
		t.Fatalf("no FORWARD accept for the tunnel:\n%s", got)
	}
}

// A table this version wrote is changed in place: its counters go on, and what the new list lacks is gone.
func TestChangedForwardsKeepTheTableAndItsCounters(t *testing.T) {
	relay, user, origin := netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("198.51.100.9"), netip.MustParseAddr("10.80.0.2")
	f := &fakeSystem{
		commands: map[string]bool{"nft": true, "iptables": true}, own: []netip.Addr{relay},
		forward: `-A FORWARD -i mft3 -m conntrack --ctstate RELATED,ESTABLISHED -m comment --comment "manifold:tf3" -j ACCEPT` + "\n" +
			`-A FORWARD -o mft3 -m comment --comment "manifold:tf3" -j ACCEPT`,
		table: "table ip manifold_tf3 {\n\tcounter f_tcp_443_443_up {\n\t\tpackets 10 bytes 5000\n\t}\n\tcounter f_tcp_80_80_up {\n\t\tpackets 1 bytes 60\n\t}\n" +
			"\tchain count_bytes {\n\t}\n\n\tchain to_target {\n\t\ttcp dport 443 dnat to 10.80.0.2:443\n\t}\n\n\tchain old {\n\t}\n}\n",
		flows: []Flow{
			{Proto: "tcp", Src: user, Dst: relay, DstPort: 443, ReplySrc: origin, ReplyPort: 443, Open: true},
			{Proto: "tcp", Src: user, Dst: relay, DstPort: 80, ReplySrc: origin, ReplyPort: 80, Open: true},
		},
	}
	useFake(t, f)
	if err := ApplyForwards("tf3", "mft3", origin, []PortForward{{Proto: "tcp", Low: 443, High: 443}, {Proto: "tcp", Low: 8443, High: 8443}}, false); err != nil {
		t.Fatal(err)
	}
	tx := f.written()
	if len(tx) != 1 || strings.Contains(tx[0], "delete table ip manifold_tf3\n") {
		t.Fatalf("the table was not changed in place:\n%s", strings.Join(tx, "\n--\n"))
	}
	for _, want := range []string{
		"flush chain ip manifold_tf3 to_target\n", "delete chain ip manifold_tf3 old\n", "delete counter ip manifold_tf3 f_tcp_80_80_up\n",
		"\t\ttcp dport 8443 dnat to 10.80.0.2:8443\n",
	} {
		if !strings.Contains(tx[0], want) {
			t.Errorf("the change lacks %q:\n%s", want, tx[0])
		}
	}
	if len(f.flows) != 1 || f.flows[0].DstPort != 443 {
		t.Fatalf("tracked after the change: %+v; want the removed port's connection cut and the other left", f.flows)
	}
	for _, argv := range f.argvs() {
		if strings.Contains(argv, " -I ") || strings.Contains(argv, " -D ") {
			t.Fatalf("the firewall was changed where nothing differed: %s", argv)
		}
	}
}

// Keeping the client's address means no masquerade on the relay: the client end
// routes its replies back through the tunnel instead.
func TestApplyForwardsWithoutMasqueradeKeepsTheSource(t *testing.T) {
	f := &fakeSystem{commands: map[string]bool{"nft": true}}
	useFake(t, f)
	if err := ApplyForwards("tf3", "mft3", netip.MustParseAddr("10.80.0.2"), []PortForward{{Proto: "tcp", Low: 443, High: 443}}, false); err != nil {
		t.Fatal(err)
	}
	ruleset := f.written()[0]
	if strings.Contains(ruleset, "masquerade") {
		t.Fatalf("masquerade installed:\n%s", ruleset)
	}
	// Without masquerade the client end advertises its uplink's MSS, so only the relay can fit it to the link.
	if !strings.Contains(ruleset, "\t\tiifname \"mft3\" tcp flags & (syn | rst) == syn tcp option maxseg size set rt mtu\n") {
		t.Fatalf("the replies' MSS is not clamped:\n%s", ruleset)
	}
	if err := ApplyReplyMark("tr3", "mft3", 0x4d460003); err != nil {
		t.Fatal(err)
	}
	mark := f.calls[len(f.calls)-1].stdin
	for _, want := range []string{`iifname "mft3" ct state new ct mark set 0x4d460003`, "ct mark 0x4d460003 meta mark set 0x4d460003", "type route hook output"} {
		if !strings.Contains(mark, want) {
			t.Errorf("reply marking lacks %q:\n%s", want, mark)
		}
	}
}

func TestApplyForwardsRefusesWhatNftCouldNotTake(t *testing.T) {
	useFake(t, &fakeSystem{commands: map[string]bool{"nft": true}})
	tests := []struct {
		rule    PortForward
		wantErr string
	}{
		{PortForward{Proto: "sctp", Low: 1, High: 1}, `protocol "sctp"`},
		{PortForward{Proto: "tcp", Low: 10, High: 5}, "is not a port range"},
		{PortForward{Proto: "tcp", Low: 10000, High: 14096, TargetLow: 30000}, "at most 4096 ports"},
		{PortForward{Proto: "tcp", Low: 10, High: 20, TargetLow: 65530}, "does not fit"},
	}
	for _, tt := range tests {
		err := ApplyForwards("tf1", "mft1", netip.MustParseAddr("10.0.0.2"), []PortForward{tt.rule}, true)
		if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
			t.Errorf("rule %+v: error %v, want %q", tt.rule, err, tt.wantErr)
		}
	}
}

func twoLinks() []Member {
	return []Member{
		{ID: 1, Target: Target{Device: "mft1", Addr: netip.MustParseAddr("10.80.0.2")}},
		{ID: 2, Target: Target{Device: "mft2", Addr: netip.MustParseAddr("10.81.0.2")}},
	}
}

func evenly(rules []PortForward, members []Member) map[string][]Share {
	picks := map[string][]Share{}
	for _, r := range rules {
		picks[r.Proto] = nil
		for _, m := range members {
			picks[r.Proto] = append(picks[r.Proto], Share{Member: m.ID, Weight: 1})
		}
	}
	return picks
}

func TestApplyBalanceSpreadsNewConnectionsOverTheTunnels(t *testing.T) {
	f := &fakeSystem{commands: map[string]bool{"nft": true, "iptables": true}}
	useFake(t, f)
	rules := []PortForward{
		{Proto: "tcp", Low: 443, High: 443, TargetLow: 443},
		{Proto: "udp", Low: 2201, High: 2201, TargetLow: 22},
		{Proto: "tcp", Low: 10000, High: 10009, TargetLow: 10000},
	}
	b := Balance{Owner: "tg7", Members: twoLinks(), Rules: rules, Picks: evenly(rules, twoLinks()), Masquerade: true}
	// UDP is down on the first tunnel, whose TCP still carries.
	b.Picks["udp"] = []Share{{Member: 2, Weight: 1}}
	if err := ApplyBalance(b); err != nil {
		t.Fatal(err)
	}
	tx := f.written()[0]
	for _, want := range []string{
		"\t\tiifname != { \"mft1\", \"mft2\" } fib daddr type local jump to_members\n",
		"\t\ttcp dport { 443, 10000-10009 } goto pick_tcp\n",
		"\t\tnumgen inc mod 2 vmap { 0 : goto m1_tcp, 1 : goto m2_tcp }\n",
		"\t\tudp dport { 2201 } goto pick_udp\n",
		"\tchain pick_udp {\n\t\tgoto m2_udp\n\t}\n",
		"\tchain m2_udp {\n\t\tcounter name \"m2_udp_new\"\n\t\tudp dport 2201 dnat to 10.81.0.2:22\n\t}\n",
		"\t\toifname { \"mft1\", \"mft2\" } masquerade\n",
	} {
		if !strings.Contains(tx, want) {
			t.Errorf("the transaction lacks %q:\n%s", want, tx)
		}
	}
	nftCheck(t, tx)
	got := strings.Join(f.argvs(), "\n")
	for _, want := range []string{"-I FORWARD 1 -o mft1 ", "-I FORWARD 1 -o mft2 "} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q: a member that takes nothing new still carries what it has:\n%s", want, got)
		}
	}
	b.Picks["tcp"] = []Share{{Member: 3, Weight: 1}}
	if err := ApplyBalance(b); err == nil {
		t.Fatal("a pick outside the set was taken")
	}
}

// Each member's share is spread over the turns, not given in one run that one tunnel takes alone.
func TestTurnsFollowTheWeightsWithoutRuns(t *testing.T) {
	for _, tc := range []struct {
		shares []Share
		want   []int
	}{
		{[]Share{{1, 50}, {2, 50}}, []int{1, 2}},
		{[]Share{{1, 60}, {2, 20}, {3, 20}}, []int{1, 2, 1, 3, 1}},
		{[]Share{{1, 10}, {2, 0}}, []int{1}},
		{nil, nil},
	} {
		if got := turns(tc.shares); !slices.Equal(got, tc.want) {
			t.Errorf("turns of %v = %v, want %v", tc.shares, got, tc.want)
		}
	}
}

// With a remainder of the member count, one tunnel leaving moved nearly every client.
func TestSlotsMoveOnlyWithTheMemberTheyLeave(t *testing.T) {
	all := []Share{{1, 100}, {2, 100}, {3, 100}, {4, 100}}
	before := slotOwners(all, stickySlots)
	without := slotOwners(append(slices.Clone(all[:2]), all[3]), stickySlots)
	held := map[int]int{}
	for i := range before {
		held[before[i]]++
		if before[i] != 3 && before[i] != without[i] {
			t.Fatalf("slot %d went from member %d to %d when member 3 left", i, before[i], without[i])
		}
	}
	for id, n := range held {
		if n < 215 || n > 297 {
			t.Errorf("member %d holds %d of %d slots at a quarter of the weight", id, n, stickySlots)
		}
	}
	heavier := slotOwners([]Share{{1, 100}, {2, 150}, {3, 100}, {4, 100}}, stickySlots)
	for i := range before {
		if before[i] != heavier[i] && heavier[i] != 2 {
			t.Fatalf("slot %d went to member %d when only member 2 gained weight", i, heavier[i])
		}
	}
}

func nftCheck(t *testing.T, ruleset string) {
	t.Helper()
	path, err := exec.LookPath("nft")
	if err != nil || os.Geteuid() != 0 {
		t.Log("nft is not available to check the ruleset")
		return
	}
	cmd := exec.CommandContext(t.Context(), path, "-c", "-f", "-")
	cmd.Stdin = strings.NewReader(ruleset)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("nft refused the ruleset: %v\n%s\n%s", err, out, ruleset)
	}
}

// L2TP/IPsec without NAT traversal sends ESP, IP protocol 50, which has no port.
func TestApplyForwardsCarriesESPThroughTheTunnel(t *testing.T) {
	f := &fakeSystem{commands: map[string]bool{"nft": true, "iptables": true}}
	useFake(t, f)
	rules := []PortForward{{Proto: "udp", Low: 500, High: 500}, {Proto: "udp", Low: 4500, High: 4500}, {Proto: "esp"}}
	if err := ApplyForwards("tf3", "mft3", netip.MustParseAddr("10.80.0.2"), rules, false); err != nil {
		t.Fatal(err)
	}
	ruleset := f.written()[0]
	if !strings.Contains(ruleset, "\t\tmeta l4proto esp dnat to 10.80.0.2\n") {
		t.Fatalf("no ESP forward:\n%s", ruleset)
	}
	nftCheck(t, ruleset)
}

// A BackPack reverse end has no device: the group sends its share to an address of this host
// where that end listens on the group's own ports, beside a kernel link's peer, and lets it in.
func TestBalancedForwardsMixALinkAndALocalListener(t *testing.T) {
	f := &fakeSystem{commands: map[string]bool{"nft": true, "iptables": true}}
	useFake(t, f)
	members := []Member{twoLinks()[0], {ID: 5, Target: Target{Addr: netip.MustParseAddr("169.254.64.5"), Local: true}}}
	rules := []PortForward{
		{Proto: "tcp", Low: 443, High: 443, TargetLow: 443},
		{Proto: "tcp", Low: 8443, High: 8443, TargetLow: 2096},
		{Proto: "udp", Low: 10000, High: 10002, TargetLow: 20000},
	}
	if err := ApplyBalance(Balance{Owner: "tg9", Members: members, Rules: rules, Picks: evenly(rules, members), Masquerade: true}); err != nil {
		t.Fatal(err)
	}
	ruleset := f.written()[0]
	for _, want := range []string{
		"\t\tiifname != \"mft1\" fib daddr type local jump to_members\n",
		"\t\ttcp dport 8443 dnat to 10.80.0.2:2096\n",
		"\t\ttcp dport 8443 dnat to 169.254.64.5:8443\n",
		"\t\tudp dport 10000-10002 dnat to 10.80.0.2 : udp dport map { 10000 : 20000, 10001 : 20001, 10002 : 20002 }\n",
		"\t\tudp dport 10000-10002 dnat to 169.254.64.5\n",
		"oifname \"mft1\" masquerade\n",
		"\t\tip daddr { 169.254.64.5 } jump count_bytes\n",
		"\t\tip saddr { 169.254.64.5 } jump count_bytes\n",
	} {
		if !strings.Contains(ruleset, want) {
			t.Fatalf("ruleset lacks %q:\n%s", want, ruleset)
		}
	}
	got := strings.Join(f.argvs(), "\n")
	if !strings.Contains(got, "-I INPUT 1 -d 169.254.64.5 -m comment --comment manifold:tg9 -j ACCEPT") {
		t.Fatalf("the local listener is not let in:\n%s", got)
	}
	nftCheck(t, ruleset)

	f.calls = nil
	alone := Balance{Owner: "tg9", Members: members[1:], Rules: rules[1:2], Picks: evenly(rules[1:2], members[1:]), Masquerade: true}
	if err := ApplyBalance(alone); err != nil {
		t.Fatal(err)
	}
	ruleset = f.written()[0]
	if !strings.Contains(ruleset, "\t\ttcp dport 8443 dnat to 169.254.64.5:8443\n") || strings.Contains(ruleset, "masquerade") || strings.Contains(ruleset, "clamp_mss") {
		t.Fatalf("a group of reverse ends alone is a plain DNAT to the listener, with nothing leaving by a device:\n%s", ruleset)
	}
	nftCheck(t, ruleset)
	alone.Members = []Member{{ID: 1, Target: Target{Device: "mft1", Addr: netip.MustParseAddr("169.254.64.6"), Local: true}}}
	if err := ApplyBalance(alone); err == nil {
		t.Fatal("a local target with a device was taken")
	}
}

// A SIT link, or IPv6 addresses inside a GRE link, forward to an IPv6 peer: the kernel routes
// that only with IPv6 forwarding on, and a FORWARD policy of DROP needs ip6tables' accept.
func TestApplyForwardsToAnIPv6PeerForwardsIPv6(t *testing.T) {
	f := &fakeSystem{commands: map[string]bool{"nft": true, "iptables": true, "ip6tables": true}}
	useFake(t, f)
	if err := ApplyForwards("tf4", "mft4", netip.MustParseAddr("fd4d::2"), []PortForward{{Proto: "tcp", Low: 443, High: 443}}, true); err != nil {
		t.Fatal(err)
	}
	if !f.forwarding6 {
		t.Fatal("IPv6 forwarding was not turned on")
	}
	got := strings.Join(f.argvs(), "\n")
	for _, want := range []string{
		"ip6tables -w 5 -I FORWARD 1 -o mft4 -m comment --comment manifold:tf4 -j ACCEPT",
		"ip6tables -w 5 -I FORWARD 1 -i mft4 -m conntrack --ctstate RELATED,ESTABLISHED -m comment --comment manifold:tf4 -j ACCEPT",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "iptables -w 5 -I FORWARD") && !strings.Contains(got, "ip6tables -w 5 -I FORWARD") {
		t.Fatalf("IPv4 accepts for an IPv6 peer:\n%s", got)
	}
}

// Turning IPv6 forwarding on makes the kernel drop router advertisements where accept_ra is 1,
// and with them a server's default IPv6 route; 2 keeps taking them.
func TestEnablingIPv6ForwardingKeepsRouterAdvertisements(t *testing.T) {
	conf := t.TempDir()
	files := map[string]string{"all/forwarding": "0", "all/accept_ra": "1", "default/accept_ra": "1", "eth0/accept_ra": "1", "lo/accept_ra": "0", "eth1/accept_ra": "2"}
	write := func(files map[string]string) {
		for name, v := range files {
			_ = os.MkdirAll(filepath.Join(conf, filepath.Dir(name)), 0o755)
			if err := os.WriteFile(filepath.Join(conf, name), []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func(name string) string {
		raw, _ := os.ReadFile(filepath.Join(conf, name))
		return strings.TrimSpace(string(raw))
	}
	write(files)
	if err := enableIPv6ForwardingIn(conf); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"all/forwarding": "1", "all/accept_ra": "2", "default/accept_ra": "2", "eth0/accept_ra": "2", "lo/accept_ra": "0", "eth1/accept_ra": "2"} {
		if got := read(name); got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
	// Where forwarding is on already, the admin chose what the interfaces take.
	write(map[string]string{"all/forwarding": "1", "eth0/accept_ra": "1"})
	if err := enableIPv6ForwardingIn(conf); err != nil {
		t.Fatal(err)
	}
	if got := read("eth0/accept_ra"); got != "1" {
		t.Fatalf("accept_ra changed on a host that forwarded already: %s", got)
	}
}

// A group of SIT links, or of links with IPv6 addresses inside, is written in the ip6 family throughout.
func TestBalanceOverIPv6Targets(t *testing.T) {
	f := &fakeSystem{commands: map[string]bool{"nft": true, "ip6tables": true}}
	useFake(t, f)
	members := []Member{
		{ID: 1, Target: Target{Device: "mft1", Addr: netip.MustParseAddr("fd4d::2")}},
		{ID: 2, Target: Target{Device: "mft2", Addr: netip.MustParseAddr("fd4e::2")}},
	}
	rules := []PortForward{{Proto: "tcp", Low: 443, High: 443, TargetLow: 2096}, {Proto: "udp", Low: 3000, High: 3001, TargetLow: 4000}, {Proto: ProtoESP}}
	if err := ApplyBalance(Balance{Owner: "tg6", Members: members, Rules: rules, Picks: evenly(rules, members), Masquerade: true, Sticky: true}); err != nil {
		t.Fatal(err)
	}
	ruleset := f.written()[0]
	for _, want := range []string{
		"table ip6 manifold_tg6 {", "jhash ip6 saddr mod 1024 seed 0x4d666c62 vmap", "\t\ttcp dport 443 dnat to [fd4d::2]:2096\n",
		"\t\tudp dport 3000-3001 dnat to [fd4e::2] : udp dport map { 3000 : 4000, 3001 : 4001 }\n", "counter name ct reply ip6 saddr map { fd4d::2 :",
	} {
		if !strings.Contains(ruleset, want) {
			t.Errorf("the ruleset lacks %q", want)
		}
	}
	nftCheck(t, ruleset)
}

// A kernel without nft_fib refused the whole table for the one match that needs it, and a relay that
// forwarded before the update would have forwarded nothing after it.
func TestForwardsGoOnWithoutTheFibModule(t *testing.T) {
	origin := netip.MustParseAddr("10.80.0.2")
	rules := []PortForward{{Proto: "tcp", Low: 443, High: 443}}
	f := &fakeSystem{commands: map[string]bool{"nft": true}, refuse: "fib "}
	useFake(t, f)
	if err := ApplyForwards("tf3", "mft3", origin, rules, true); err != nil {
		t.Fatal(err)
	}
	tx := f.written()
	last := tx[len(tx)-1]
	if !strings.Contains(last, "\t\tiifname != \"mft3\" jump to_target\n") || !strings.Contains(last, "\t\ttcp dport 443 dnat to 10.80.0.2:443\n") {
		t.Fatalf("the table that was taken:\n%s", last)
	}
	nftCheck(t, last)

	// Such a host changes its table in place as any other does, so its counters go on.
	f.table = "table ip manifold_tf3 {\n\tcounter f_tcp_443_443_up {\n\t\tpackets 10 bytes 5000\n\t}\n\tchain count_bytes {\n\t}\n}\n"
	if err := ApplyForwards("tf3", "mft3", origin, rules, true); err != nil {
		t.Fatal(err)
	}
	if tx = f.written(); strings.Contains(tx[len(tx)-1], "delete table ip manifold_tf3\n") {
		t.Fatalf("the table was made anew and its counters lost:\n%s", tx[len(tx)-1])
	}
}

func TestATableRefusedForAnotherReasonIsReported(t *testing.T) {
	f := &fakeSystem{commands: map[string]bool{"nft": true}, refuse: "dnat"}
	useFake(t, f)
	err := ApplyForwards("tf3", "mft3", netip.MustParseAddr("10.80.0.2"), []PortForward{{Proto: "tcp", Low: 443, High: 443}}, true)
	if err == nil || !strings.Contains(err.Error(), "No such file or directory") {
		t.Fatalf("error = %v, want what nft said", err)
	}
	if f.forwarding {
		t.Fatal("the host went on as if the table were in place")
	}
}
