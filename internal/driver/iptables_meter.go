package driver

import (
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// An iptables counter belongs to a rule, not to the NAT connection. Alternate
// two private FORWARD chains so the detached rules can still be sampled.
type iptMeter struct {
	chain string
	rules natMeters
}

func (t *iptTable) newMeter(set map[string]*config, counters map[string]*counter) iptMeter {
	var m iptMeter
	for id, c := range set {
		if !c.Meter || c.managedNAT() {
			continue
		}
		if m.chain == "" {
			m.chain = t.prefix + "A"
			if m.chain == t.meter.chain {
				m.chain = t.prefix + "B"
			}
			m.rules = natMeters{}
		}
		m.add(c.Bind, c.Port, c.Protocol, c.Target, counters[id])
	}
	return m
}

func (m iptMeter) add(bind string, port int, protocol, target string, owner *counter) {
	dst, _ := netip.ParseAddrPort(target)
	for _, p := range []string{"tcp", "udp"} {
		if protocol != "both" && protocol != p {
			continue
		}
		// Use the complete canonical -S rule as the key. This verifies the
		// original tuple, current backend and direction on every read, even
		// when two listeners share a backend. No service IDs enter the rules.
		match := fmt.Sprintf("-m conntrack --ctstate DNAT --ctorigdst %s --ctorigdstport %d --ctdir", bind, port)
		rx := fmt.Sprintf("-A %s -d %s/32 -p %s -m %s --dport %d %s ORIGINAL -j RETURN", m.chain, dst.Addr(), p, p, dst.Port(), match)
		tx := fmt.Sprintf("-A %s -s %s/32 -p %s -m %s --sport %d %s REPLY -j RETURN", m.chain, dst.Addr(), p, p, dst.Port(), match)
		m.rules[rx] = &natReading{total: &owner.rx, owner: owner}
		m.rules[tx] = &natReading{total: &owner.tx, owner: owner}
	}
}

func (m iptMeter) writeRules(b *strings.Builder) {
	for _, rule := range slices.Sorted(maps.Keys(m.rules)) {
		b.WriteString(rule)
		b.WriteByte('\n')
	}
}

// The probe chain has no jump from any hook. Verify the exact conntrack
// matches and per-rule readback supported by this iptables/restore pair.
func (t *iptTable) probeMeter() error {
	probe := iptMeter{chain: t.prefix + "A", rules: natMeters{}}
	probe.add("192.0.2.10", 80, "both", "192.0.2.11:81", &counter{})
	var b strings.Builder
	fmt.Fprintf(&b, "*mangle\n-N %s\n", probe.chain)
	probe.writeRules(&b)
	b.WriteString("COMMIT\n")
	if _, err := t.run(t.restore, b.String(), "--noflush"); err != nil {
		// Unsupported match extensions must not disable unmetered NAT.
		return nil
	}
	t.meterSupported = t.sample(probe) == nil
	return t.removeMeter(probe.chain)
}

func (t *iptTable) removeMeter(chain string) error {
	_, err := t.run(t.restore, fmt.Sprintf("*mangle\n-F %s\n-X %s\nCOMMIT\n", chain, chain), "--noflush")
	return err
}

// This is part of the same mangle transaction that reopens the source
// guard. Neither the old nor the new rules can count a packet twice.
func (t *iptTable) switchMeters(b *strings.Builder, existing string, next iptMeter, keep string) {
	for _, name := range []string{t.prefix + "A", t.prefix + "B"} {
		if !strings.Contains(existing, "-N "+name+"\n") {
			continue
		}
		for range strings.Count(existing, "-A FORWARD -j "+name+"\n") {
			fmt.Fprintf(b, "-D FORWARD -j %s\n", name)
		}
		if name != keep {
			fmt.Fprintf(b, "-F %s\n", name)
			if name != next.chain {
				fmt.Fprintf(b, "-X %s\n", name)
			}
		}
	}
	if next.chain != "" {
		if !strings.Contains(existing, "-N "+next.chain+"\n") {
			fmt.Fprintf(b, "-N %s\n", next.chain)
		}
		next.writeRules(b)
		fmt.Fprintf(b, "-I FORWARD 1 -j %s\n", next.chain)
	}
}

func (t *iptTable) sample(m iptMeter) error {
	if m.chain == "" {
		return nil
	}
	raw, err := t.run(t.tool, "", "-t", "mangle", "-S", m.chain, "-v")
	if err == nil {
		err = m.update(raw)
	}
	if err != nil {
		m.rules.markGap()
	}
	return err
}

// -S -v emits the exact uint64 packet/byte pair as "-c packets bytes".
// Reject unknown, duplicate or missing rules before touching any baseline.
func (m iptMeter) update(raw string) error {
	raw, ok := strings.CutPrefix(raw, "-N "+m.chain+"\n")
	if !ok {
		return errors.New("unexpected iptables counter chain")
	}
	values := make(map[string]uint64, len(m.rules))
	for line := range strings.SplitSeq(raw, "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		i := slices.Index(fields, "-c")
		if i < 0 || i+2 >= len(fields) {
			return errors.New("missing iptables counters")
		}
		_, pktsErr := strconv.ParseUint(fields[i+1], 10, 64)
		bytes, err := strconv.ParseUint(fields[i+2], 10, 64)
		if pktsErr != nil || err != nil {
			return errors.New("invalid iptables counters")
		}
		rule := strings.Join(slices.Delete(fields, i, i+3), " ")
		if _, dup := values[rule]; dup || m.rules[rule] == nil {
			return errors.New("unexpected iptables counter rule")
		}
		values[rule] = bytes
	}
	if len(values) != len(m.rules) {
		return errors.New("incomplete iptables counter snapshot")
	}
	m.rules.accumulate(values)
	return nil
}
