package driver

import (
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestNATMeterCapabilityAndUnits(t *testing.T) {
	m := &Manager{nft: &natTable{}}
	l := rule(t, "nft", "192.0.2.1:80")
	l.Driver, l.Meter = "nftables", true
	if slices.Contains(m.Capabilities(), "nft-meter-v1") {
		t.Fatal("advertised unsupported meter")
	}
	if _, err := m.prepare(l); err == nil || !strings.Contains(err.Error(), "nft-meter-v1") {
		t.Fatal(err)
	}
	cfg := &config{Listener: l}
	ip := m.counterFor(cfg)
	m.counters = map[string]*counter{cfg.ID: ip}
	if m.counterFor(cfg) != ip {
		t.Fatal("new epoch for unchanged units")
	}
	cfg.Driver = "native"
	if m.counterFor(cfg).epoch == ip.epoch {
		t.Fatal("merged IP bytes into payload counter")
	}
}

func TestNATSelfServiceTuple(t *testing.T) {
	// A customer's local port and remote port are independent. The two
	// protocols and both directions must remain distinct after retargeting.
	l := spec.Listener{ID: "entry", ServiceID: "ss-local", Driver: "nftables",
		Bind: "198.18.0.1", Port: 22002, Protocol: "both", Allow: []string{"198.18.0.2/32"}}
	n := &natTable{name: "hopaxis_test"}
	for _, target := range []string{"192.0.2.3:8443", "192.0.2.4:443"} {
		for _, meter := range []bool{false, true} {
			l.Target, l.Meter = target, meter
			c := &config{Listener: l, address: netip.MustParseAddrPort("198.18.0.1:22002")}
			rules, _ := n.program(map[string]*config{l.ID: c}, map[string]*counter{l.ID: {epoch: "one"}})
			dst := netip.MustParseAddrPort(target)
			for _, p := range []string{"tcp", "udp"} {
				orig := "ct original ip daddr 198.18.0.1 ct original protocol " + p + " ct original proto-dst 22002"
				count := 1
				if meter {
					count = 3
				}
				if strings.Count(rules, orig) != count ||
					!strings.Contains(rules, fmt.Sprintf("%s ip daddr %s %s dport %d masquerade", orig, dst.Addr(), p, dst.Port())) {
					t.Fatalf("invalid %s tuple for %s (meter %v)\n%s", p, target, meter, rules)
				}
			}
		}
	}
}

func TestNATMeterSnapshots(t *testing.T) {
	c := &counter{}
	m := natMeters{"a": {total: &c.rx, owner: c}, "b": {total: &c.tx, owner: c}}
	snap := func(rx, tx string) string {
		return fmt.Sprintf(`{"nftables":[{"counter":{"family":"ip","table":"our","name":"a","bytes":%s}},{"counter":{"family":"ip","table":"our","name":"b","bytes":%s}}]}`, rx, tx)
	}
	const exact = uint64(9007199254740993)
	first := snap("9007199254740993", "84")
	for range 2 {
		if e := m.update("our", []byte(first)); e != nil || c.rx.Load() != exact || c.tx.Load() != 84 || c.incompleteDay != "" {
			t.Fatal(e, c.rx.Load(), c.tx.Load())
		}
	}
	for _, bad := range []string{snap("9007199254740995", "null"), snap("9007199254740995", "-1"), strings.Replace(first, `"b"`, `"a"`, 1), strings.Replace(first, "our", "other", 1), first[:len(first)-1]} {
		if m.update("our", []byte(bad)) == nil || c.rx.Load() != exact || c.tx.Load() != 84 {
			t.Fatal("accepted partial or invalid counter", bad)
		}
	}
	if e := m.update("our", []byte(snap("2", "91"))); e != nil || c.rx.Load() != exact+2 || c.tx.Load() != 91 || c.incompleteDay == "" {
		t.Fatal("reset not recorded", e)
	}
}

// Only invoked inside the disposable router container by TestIsolatedNAT.
// Fail exactly one JSON read after a successful ruleset replacement.
func checkMeterRollback(t *testing.T, m *Manager, l spec.Listener) {
	t.Helper()
	wrapper := t.TempDir() + "/nft"
	m.mu.Lock()
	nft := m.nft.binary
	prior := m.nft.rules
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "-f" ] && [ ! -f "$0.done" ]; then
    "%[1]s" "$@" || exit 1
    touch "$0.fail"
    exit 0
fi
if [ "$1" = "-j" ] && [ -f "$0.fail" ]; then
    mv "$0.fail" "$0.done"
    exit 1
fi
exec "%[1]s" "$@"
`, nft)
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		m.mu.Unlock()
		t.Fatal(err)
	}
	m.nft.binary = wrapper
	m.mu.Unlock()
	err := m.Apply(t.Context(), []spec.Listener{l})
	m.mu.Lock()
	m.nft.binary = nft
	ok := m.nft.rules == prior
	m.mu.Unlock()
	if _, e := os.Stat(wrapper + ".done"); e != nil || err == nil || !ok || m.Health() != nil {
		t.Fatal("meter read failure not rolled back", e, err, ok, m.Health())
	}
}
