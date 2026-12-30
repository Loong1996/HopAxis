package driver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Own only the private chains under this Node's random prefix. Never restore
// a whole table or base policy.
// The source restriction is present both in the pre-NAT mangle guard (every
// packet) and in DNAT (first packet). Install a closed guard while changing
// either table, including when restoring the previous generation.
type iptTable struct {
	tool, restore, prefix string
	snapshot              [32]byte
	active                map[string]*config
	meterSupported        bool
	meter                 iptMeter
	sampleErr             error
	dirty                 bool
}

func openIPTables(dir string) (*iptTable, error) {
	if runtime.GOOS != "linux" || dir == "" {
		return nil, errors.New("iptables requires Linux and a private data directory")
	}
	if e := forwardingEnabled(); e != nil {
		return nil, errors.New("iptables requires administrator-enabled IPv4 forwarding")
	}
	tool, e := exec.LookPath("iptables")
	if e != nil || !filepath.IsAbs(tool) {
		return nil, errors.New("iptables binary unavailable")
	}
	restore, e := exec.LookPath("iptables-restore")
	if e != nil || !filepath.IsAbs(restore) {
		return nil, errors.New("iptables-restore unavailable")
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	path := filepath.Join(dir, "iptables-chain.id")
	buf, e := os.ReadFile(path)
	if errors.Is(e, os.ErrNotExist) {
		buf = make([]byte, 10)
		if _, e = rand.Read(buf); e != nil {
			return nil, e
		}
		f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return nil, e
		}
		_, e = f.Write(buf)
		if e = errors.Join(e, f.Sync(), f.Close()); e != nil {
			return nil, e
		}
	} else if e != nil {
		return nil, e
	}
	if len(buf) != 10 {
		return nil, errors.New("invalid iptables ownership marker")
	}
	ipt := &iptTable{tool: tool, restore: restore, prefix: "HA" + hex.EncodeToString(buf)}
	if e := ipt.install(nil, iptMeter{}, false); e != nil {
		return nil, e
	}
	if e := ipt.probeMeter(); e != nil {
		return nil, e
	}
	return ipt, nil
}
func (t *iptTable) run(bin, input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	sandbox(cmd)
	cmd.Stdin = strings.NewReader(input)
	b, e := cmd.CombinedOutput()
	if e != nil {
		return "", fmt.Errorf("iptables: %w: %.300s", e, b)
	}
	return string(b), nil
}
func (t *iptTable) inspect(table string) (string, error) {
	all, e := t.run(t.tool, "", "-t", table, "-S")
	if e != nil {
		return "", e
	}
	var b strings.Builder
	for line := range strings.SplitSeq(all, "\n") {
		if strings.Contains(line, t.prefix) {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String(), nil
}

type iptUpdate struct {
	set   map[string]*config
	block bool
	next  iptMeter
	keep  string
}

func (t *iptTable) program(table, existing string, update iptUpdate) string {
	set := update.set
	var body strings.Builder
	fmt.Fprintf(&body, "*%s\n", table)
	type chain struct{ base, suffix string }
	chains := []chain{{"PREROUTING", "P"}, {"POSTROUTING", "Q"}}
	if table == "mangle" {
		chains = []chain{{"PREROUTING", "G"}}
		if strings.Contains(existing, "-N "+t.prefix+"I\n") || hasNetfilterGate(set) {
			chains = append(chains, chain{"INPUT", "I"}, chain{"FORWARD", "F"})
		}
	}
	for _, ch := range chains {
		name := t.prefix + ch.suffix
		jump := ch.base + " -j " + name
		if strings.Contains(existing, "-N "+name+"\n") {
			for i := 0; i < strings.Count(existing, "-A "+jump+"\n"); i++ {
				fmt.Fprintf(&body, "-D %s\n", jump)
			}
			fmt.Fprintf(&body, "-F %s\n", name)
			if len(set) == 0 {
				fmt.Fprintf(&body, "-X %s\n", name)
			}
		} else if len(set) > 0 {
			fmt.Fprintf(&body, "-N %s\n", name)
		}
		if len(set) > 0 {
			fmt.Fprintf(&body, "-I %s 1 -j %s\n", ch.base, name)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(set)) {
		c := set[key]
		if c.managedNAT() {
			c.managedIPTRules(&body, t.prefix, table, update.block)
			continue
		}
		target, _ := netip.ParseAddrPort(c.Target)
		for _, p := range []string{"tcp", "udp"} {
			if c.Protocol != "both" && c.Protocol != p {
				continue
			}
			match := fmt.Sprintf("-p %s -d %s --dport %d", p, c.Bind, c.Port)
			if table == "mangle" {
				if !update.block {
					for _, cidr := range c.Allow {
						fmt.Fprintf(&body, "-A %sG %s -s %s -j RETURN\n", t.prefix, match, cidr)
					}
				}
				fmt.Fprintf(&body, "-A %sG %s -j DROP\n", t.prefix, match)
			} else {
				for _, cidr := range c.Allow {
					fmt.Fprintf(&body, "-A %sP %s -s %s -j DNAT --to-destination %s\n", t.prefix, match, cidr, target)
				}
				fmt.Fprintf(&body, "-A %sQ -p %s -d %s --dport %d -m conntrack --ctdir ORIGINAL --ctorigdst %s --ctorigdstport %d -j MASQUERADE\n", t.prefix, p, target.Addr(), target.Port(), c.Bind, c.Port)
			}
		}
	}
	if table == "mangle" && !update.block {
		t.switchMeters(&body, existing, update.next, update.keep)
	}
	body.WriteString("COMMIT\n")
	return body.String()
}
func (t *iptTable) write(table string, update iptUpdate) error {
	existing, e := t.inspect(table)
	if e != nil {
		return e
	}
	if existing == "" && len(update.set) == 0 {
		return nil
	}
	_, e = t.run(t.restore, t.program(table, existing, update), "--noflush")
	return e
}
func (t *iptTable) fingerprint() ([32]byte, error) {
	m, e := t.inspect("mangle")
	if e != nil {
		return [32]byte{}, e
	}
	n, e := t.inspect("nat")
	return sha256.Sum256([]byte(m + n)), e
}
func (t *iptTable) health() error {
	return errors.Join(t.sampleErr, t.rulesHealth())
}
func (t *iptTable) rulesHealth() error {
	if t.dirty {
		return errors.New("iptables update incomplete")
	}
	if len(t.active) == 0 {
		return nil
	}
	if e := forwardingEnabled(); e != nil {
		return errors.New("iptables requires IPv4 forwarding")
	}
	got, e := t.fingerprint()
	if e != nil {
		return e
	}
	if t.snapshot != got {
		return errors.New("managed iptables rules changed")
	}
	return nil
}
func (t *iptTable) install(set map[string]*config, next iptMeter, settle bool) error {
	if len(set) > 0 {
		if e := forwardingEnabled(); e != nil {
			return errors.New("iptables requires IPv4 forwarding")
		}
	}
	t.dirty = true
	if len(set) > 0 || len(t.active) > 0 {
		block := make(map[string]*config, len(set)+len(t.active))
		maps.Copy(block, set)
		for k, c := range t.active {
			block["\x00"+k] = c
		}
		if e := t.write("mangle", iptUpdate{set: block, block: true}); e != nil {
			return e
		}
	}
	if e := t.write("nat", iptUpdate{set: set}); e != nil {
		return e
	}
	old := t.meter
	update := iptUpdate{set: set, next: next}
	if settle {
		update.keep = old.chain
	}
	if e := t.write("mangle", update); e != nil {
		return e
	}
	// After COMMIT the old chain is unreachable. Read its last increment
	// before deleting it. All newly inserted rules start at zero, including
	// a previous generation recreated during rollback.
	t.active, t.meter, t.sampleErr = set, next, nil
	for _, r := range next.rules {
		r.last = 0
	}
	if settle && old.chain != "" {
		if e := t.sample(old); e != nil {
			return e
		}
		if e := t.removeMeter(old.chain); e != nil {
			return e
		}
	}
	if e := t.sample(next); e != nil {
		return e
	}
	if len(set) > 0 {
		sum, e := t.fingerprint()
		if e != nil {
			return e
		}
		t.snapshot = sum
	}
	t.dirty = false
	return nil
}
func (t *iptTable) replace(ctx context.Context, set map[string]*config, counters map[string]*counter) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	next := map[string]*config{}
	for key, c := range set {
		if c.Driver == "iptables" || c.Driver == "iptables-managed" {
			next[key] = c
		}
	}
	healthy := t.rulesHealth() == nil
	if healthy && maps.EqualFunc(next, t.active, func(a, b *config) bool { return a.servicePorts == b.servicePorts && a.canKeep(b) }) {
		if t.sampleErr != nil {
			t.sampleErr = t.sample(t.meter)
		}
		return t.sampleErr
	}
	prior, old := t.active, t.meter
	if !healthy {
		old.rules.markGap()
		_ = t.sample(old)
	} else if t.sampleErr = t.sample(old); t.sampleErr != nil {
		// A read failure on intact rules must not destroy the last baseline.
		return t.sampleErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if e := t.install(next, t.newMeter(next, counters), healthy); e != nil {
		if !t.dirty {
			return e
		}
		old.rules.markGap()
		_ = t.sample(old)
		return errors.Join(e, t.install(prior, old, false))
	}
	return nil
}

func (t *iptTable) close() error {
	// Even after drift or a final read error, tear down every owned hook,
	// including any detached generation interrupted during a previous swap.
	healthy := t.rulesHealth() == nil
	if !healthy {
		t.meter.rules.markGap()
		_ = t.sample(t.meter)
	}
	if err := t.install(nil, iptMeter{}, healthy); err != nil {
		return errors.Join(err, t.install(nil, iptMeter{}, false))
	}
	return nil
}
