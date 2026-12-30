package driver

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// All NAT state is protected by Manager.mu. Values are kernel totals since
// object creation. Do not reset them on reads or mutate a shared ruleset.
type natReading struct {
	total *atomic.Uint64
	last  uint64
	owner *counter
}

type natMeters map[string]*natReading

// Keep the flag for the affected UTC day, even if a local DB write fails
// after sampling. Never mark unrelated user-space or host counters.
func (m natMeters) markGap() {
	day := time.Now().UTC().Format(time.DateOnly)
	for _, r := range m {
		r.owner.incompleteDay = day
	}
}

func (n *natTable) probeMeter() bool {
	// Dry-run the same packet hook and named object expressions as production.
	// Check that this nft build actually emits JSON (a build-time option).
	probe := fmt.Sprintf("add table ip %[1]s\nadd counter ip %[1]s hx_test\nadd chain ip %[1]s hxbytes { type filter hook forward priority 110; policy accept; }\nadd rule ip %[1]s hxbytes ct status dnat ct original ip daddr 192.0.2.10 ct original protocol tcp ct original proto-dst 80 ct direction reply ip saddr 192.0.2.11 tcp sport 81 counter name hx_test return\n", n.name)
	if _, err := n.run(context.Background(), probe, "-s", "-c", "-f", "-"); err != nil {
		return false
	}
	data, err := n.run(context.Background(), "", "-j", "list", "tables")
	var doc struct {
		NFTables []json.RawMessage `json:"nftables"`
	}
	return err == nil && json.Unmarshal(data, &doc) == nil && doc.NFTables != nil
}

func (n *natTable) declareMeters(b *strings.Builder, meters natMeters, c *counter) (string, string) {
	if len(meters) == 0 {
		fmt.Fprintf(b, "add chain ip %s hxbytes { type filter hook forward priority 110; policy accept; }\n", n.name)
	}
	// Avoid interpolating names or IDs provided by an administrator. A fresh
	// listener instance never inherits another service's traffic.
	sum := sha256.Sum256([]byte(c.epoch))
	rx, tx := fmt.Sprintf("rx_%x", sum[:16]), fmt.Sprintf("tx_%x", sum[:16])
	for _, name := range []string{rx, tx} {
		fmt.Fprintf(b, "add counter ip %s %s\n", n.name, name)
		dst := &c.rx
		if name == tx {
			dst = &c.tx
		}
		meters[name] = n.meters[name]
		if meters[name] == nil {
			meters[name] = &natReading{total: dst, owner: c}
		}
	}
	return rx, tx
}

func (n *natTable) sample(meters natMeters) error {
	if len(meters) == 0 {
		return nil
	}
	raw, err := n.run(context.Background(), "", "-j", "list", "counters", "table", "ip", n.name)
	if err == nil {
		err = meters.update(n.name, raw)
	}
	if err != nil {
		meters.markGap()
	}
	return err
}

// Validate the entire snapshot before committing any deltas. JSON numbers
// decode directly into uint64, including values above the precision of float64.
func (m natMeters) update(table string, data []byte) error {
	var doc struct {
		NFTables []struct {
			Counter *struct {
				Family, Table, Name string
				Bytes               *uint64
			}
		} `json:"nftables"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("nft counter snapshot: %w", err)
	}
	values := make(map[string]uint64, len(m))
	for _, item := range doc.NFTables {
		c := item.Counter
		if c == nil || c.Family != "ip" || c.Table != table || m[c.Name] == nil {
			continue
		}
		if _, dup := values[c.Name]; dup || c.Bytes == nil {
			return errors.New("invalid nft counter value")
		}
		values[c.Name] = *c.Bytes
	}
	if len(values) != len(m) {
		return errors.New("incomplete nft counter snapshot")
	}
	m.accumulate(values)
	return nil
}

// Both NAT drivers commit only complete, validated snapshots. Multiple
// per-protocol rules may add to one logical listener direction.
func (m natMeters) accumulate(values map[string]uint64) {
	for name, raw := range values {
		r := m[name]
		if raw < r.last {
			r.owner.incompleteDay = time.Now().UTC().Format(time.DateOnly)
			r.last = 0
		}
		r.total.Add(raw - r.last)
		r.last = raw
	}
}

// Cut over the rules in one transaction. A flush of this private table
// detaches old rules but retains named objects. Settle the old generation
// after the cutover and only then remove counters no longer referenced.
func (n *natTable) install(program string, next natMeters, reuse bool) error {
	reset := fmt.Sprintf("add table ip %s\ndelete table ip %s\n", n.name, n.name)
	prefix := reset
	if reuse {
		prefix = fmt.Sprintf("flush table ip %s\n", n.name)
	}
	if _, err := n.run(context.Background(), prefix+program, "-f", "-"); err != nil {
		return err
	}
	before := n.meters
	n.rules, n.meters = program, next
	n.snapshot = [32]byte{}
	n.sampleErr = nil
	all := next
	if reuse {
		all = maps.Clone(before)
		maps.Copy(all, next)
	} else {
		for _, r := range next {
			r.last = 0
		}
	}
	if err := n.sample(all); err != nil {
		return err
	}
	if reuse {
		var cleanup strings.Builder
		if program == "" {
			cleanup.WriteString(reset)
		} else {
			for _, name := range slices.Sorted(maps.Keys(before)) {
				if next[name] == nil {
					fmt.Fprintf(&cleanup, "delete counter ip %s %s\n", n.name, name)
				}
			}
			if len(next) == 0 {
				fmt.Fprintf(&cleanup, "delete chain ip %s hxbytes\n", n.name)
			}
		}
		if cleanup.Len() > 0 {
			if _, err := n.run(context.Background(), cleanup.String(), "-f", "-"); err != nil {
				return err
			}
		}
	}
	if program != "" {
		sum, err := n.inspect()
		if err != nil {
			return err
		}
		n.snapshot = sum
	}
	return nil
}
