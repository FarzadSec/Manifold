package egress

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// Counter is what a named nft counter has seen.
type Counter struct {
	Packets uint64
	Bytes   uint64
}

// chain is one nft chain: head is a base chain's type and hook, empty for one only jumped to. Its name
// has an underscore, since a plain word can be a keyword to some nft: "group" and "mss" are to 1.0.2.
type chain struct {
	name  string
	head  string
	rules []string
}

// table is a whole nft table as this package writes it.
type table struct {
	family   string
	name     string
	counters []string
	chains   []chain
}

// existing is what a table in the kernel holds: its chains, and its counters with their values.
type existing struct {
	chains   []string
	counters map[string]Counter
}

func (t *table) body() string {
	var b strings.Builder
	fmt.Fprintf(&b, "table %s %s {\n", t.family, t.name)
	for _, c := range t.counters {
		fmt.Fprintf(&b, "\tcounter %s {\n\t}\n", c)
	}
	for _, c := range t.chains {
		fmt.Fprintf(&b, "\tchain %s {\n", c.name)
		if c.head != "" {
			fmt.Fprintf(&b, "\t\t%s\n", c.head)
		}
		for _, r := range c.rules {
			fmt.Fprintf(&b, "\t\t%s\n", r)
		}
		b.WriteString("\t}\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// replace writes the table anew in one transaction; "add" first keeps the delete valid when it is absent.
func (t *table) replace() string {
	return dropTable(t.family, t.name) + t.body()
}

func dropTable(family, name string) string {
	return fmt.Sprintf("add table %[1]s %[2]s\ndelete table %[1]s %[2]s\n", family, name)
}

// update changes the rules of a table this package wrote in one transaction and keeps its counters.
func (t *table) update(have existing) string {
	var b strings.Builder
	for _, name := range have.chains {
		fmt.Fprintf(&b, "flush chain %s %s %s\n", t.family, t.name, name)
	}
	for _, name := range have.chains {
		if !slices.ContainsFunc(t.chains, func(c chain) bool { return c.name == name }) {
			fmt.Fprintf(&b, "delete chain %s %s %s\n", t.family, t.name, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(have.counters)) {
		if !slices.Contains(t.counters, name) {
			fmt.Fprintf(&b, "delete counter %s %s %s\n", t.family, t.name, name)
		}
	}
	return b.String() + t.body()
}

// readTable lists what a table in the kernel holds; ok is false when there is none.
func readTable(family, name string) (existing, bool) {
	out, err := host.run("", "nft", "list", "table", family, name)
	if err != nil || !strings.Contains(out, "table "+family+" "+name) {
		return existing{}, false
	}
	return parseTable(out), true
}

// parseTable reads the chains and counters out of nft's own listing.
func parseTable(listing string) existing {
	have := existing{counters: map[string]Counter{}}
	open := ""
	for _, line := range strings.Split(listing, "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 3 && f[0] == "chain" && f[2] == "{":
			have.chains = append(have.chains, f[1])
		case len(f) == 3 && f[0] == "counter" && f[2] == "{":
			open = f[1]
			have.counters[open] = Counter{}
		case open != "" && len(f) == 4 && f[0] == "packets" && f[2] == "bytes":
			packets, _ := strconv.ParseUint(f[1], 10, 64)
			bytes, _ := strconv.ParseUint(f[3], 10, 64)
			have.counters[open] = Counter{Packets: packets, Bytes: bytes}
		case len(f) == 1 && f[0] == "}":
			open = ""
		}
	}
	return have
}

// accountChain marks a table as one this version wrote, whose counters outlive a change of its rules.
const accountChain = "count_bytes"

// install puts the table in the kernel in one transaction, so no packet meets a half-written one, and
// returns the counters it found there.
func (t *table) install() (map[string]Counter, error) {
	have, there := readTable(t.family, t.name)
	other := "ip6"
	if t.family == "ip6" {
		other = "ip"
	}
	clear := dropTable(other, t.name)
	load := func(t *table) error {
		if there && slices.Contains(have.chains, accountChain) {
			if _, err := host.run(clear+t.update(have), "nft", "-f", "-"); err == nil {
				return nil
			}
		}
		if out, err := host.run(clear+t.replace(), "nft", "-f", "-"); err != nil {
			return fmt.Errorf("%w (%s)", err, out)
		}
		return nil
	}
	err := load(t)
	if err == nil {
		return have.counters, nil
	}
	// A kernel built without nft_fib refuses the whole table for that match: a relay that forwards as
	// widely as it did before the match is better than one that forwards nothing.
	if wider, changed := t.withoutLocalOnly(); changed && load(wider) == nil {
		warnNoFib.Do(func() {
			logger.Warning("egress: port forwards also take traffic this host only routes, as nftables cannot match its own addresses here: ", err)
		})
		return have.counters, nil
	}
	return have.counters, err
}

// warnNoFib keeps a host whose kernel lacks nft_fib from logging that at every change of a table.
var warnNoFib sync.Once

// withoutLocalOnly is the table with its forwards matched by port alone; changed is false when it has none.
func (t *table) withoutLocalOnly() (wider *table, changed bool) {
	w := *t
	w.chains = slices.Clone(t.chains)
	for i, c := range w.chains {
		w.chains[i].rules = make([]string, len(c.rules))
		for j, r := range c.rules {
			w.chains[i].rules[j] = strings.Replace(r, localOnly, "", 1)
			changed = changed || w.chains[i].rules[j] != r
		}
	}
	return &w, changed
}
