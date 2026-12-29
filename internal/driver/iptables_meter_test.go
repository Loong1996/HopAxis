package driver

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestIPTMeterCapabilityAndUnits(t *testing.T) {
	m := &Manager{ipt: &iptTable{}}
	s := rule(t, "entry", "192.0.2.10:80")
	s.Driver = "iptables"
	if slices.Contains(m.Capabilities(), "ipt-meter-v1") {
		t.Fatal("advertised unsupported iptables meter")
	}
	if _, err := m.prepare(s); err == nil || !strings.Contains(err.Error(), "ipt-meter-v1") {
		t.Fatal(err)
	}
	m.ipt.meterSupported = true
	if !slices.Contains(m.Capabilities(), "ipt-meter-v1") {
		t.Fatal("did not advertise supported iptables meter")
	}
	c := &config{Listener: s}
	ip := m.counterFor(c)
	m.counters = map[string]*counter{s.ID: ip}
	for _, driver := range []string{"iptables", "nftables"} {
		c.Driver = driver
		if m.counterFor(c) != ip {
			t.Fatal("lost IP counter", driver)
		}
	}
	c.Driver = "native"
	if m.counterFor(c).epoch == ip.epoch {
		t.Fatal("mixed IP and payload bytes")
	}
	c.Driver, c.Role, c.ServiceID = "iptables", "transit", ""
	if m.counterFor(c).epoch == ip.epoch {
		t.Fatal("mixed entry and shared transit bytes")
	}
}

func TestIPTMeterRulesAndSnapshot(t *testing.T) {
	tab := &iptTable{prefix: "HA123"}
	entry, transit := &counter{}, &counter{}
	m := iptMeter{chain: tab.prefix + "A", rules: natMeters{}}
	m.add("192.0.2.1", 8000, "both", "192.0.2.2:80", entry)
	m.add("192.0.2.1", 8001, "udp", "192.0.2.2:80", transit)
	if len(m.rules) != 6 {
		t.Fatal("wrong number of transport/direction rules", m.rules)
	}
	const exact = uint64(9007199254740993)
	snapshot := func(first uint64) string {
		var b strings.Builder
		fmt.Fprintf(&b, "-N %s\n", m.chain)
		for _, rule := range slices.Sorted(maps.Keys(m.rules)) {
			bytes := uint64(11)
			if strings.Contains(rule, " -p tcp ") && strings.Contains(rule, " ORIGINAL ") {
				bytes = first
			}
			b.WriteString(strings.Replace(rule, " -j ", fmt.Sprintf(" -c 1 %d -j ", bytes), 1) + "\n")
		}
		return b.String()
	}
	for range 2 {
		if err := m.update(snapshot(exact)); err != nil {
			t.Fatal(err)
		}
		if entry.rx.Load() != exact+11 || entry.tx.Load() != 22 || transit.rx.Load() != 11 || transit.tx.Load() != 11 {
			t.Fatal("wrong attribution", entry.rx.Load(), entry.tx.Load(), transit.rx.Load(), transit.tx.Load())
		}
	}
	bad := snapshot(exact + 1)
	lines := strings.Split(strings.TrimSpace(bad), "\n")
	for _, invalid := range []string{
		strings.Replace(bad, "HA123A", "other", 1),
		strings.Join(lines[:len(lines)-1], "\n"),
		bad + lines[1] + "\n",
		strings.Replace(bad, "192.0.2.2", "192.0.2.3", 1),
		strings.Replace(bad, "--ctorigdstport 8000", "--ctorigdstport 8001", 1),
		strings.Replace(bad, " -c 1 ", " -c -1 ", 1),
		strings.Replace(bad, " -c 1 11 ", " -c 1 -1 ", 1),
		strings.Replace(bad, " -c 1 11 ", " -c 1 18446744073709551616 ", 1),
		strings.Replace(bad, " -c 1 11 ", " ", 1),
	} {
		if err := m.update(invalid); err == nil || entry.rx.Load() != exact+11 || transit.rx.Load() != 11 {
			t.Fatal("accepted invalid or partial snapshot", invalid)
		}
	}
	if err := m.update(snapshot(4)); err != nil || entry.rx.Load() != exact+15 ||
		entry.incompleteDay != time.Now().UTC().Format(time.DateOnly) || transit.incompleteDay != "" {
		t.Fatal("reset attribution", err, entry.rx.Load(), entry.incompleteDay, transit.incompleteDay)
	}
}

func TestIPTMeterSwitch(t *testing.T) {
	tab := &iptTable{prefix: "HA123", meter: iptMeter{chain: "HA123A"}}
	c := &config{Listener: spec.Listener{ID: "service", Bind: "192.0.2.1", Port: 8080, Protocol: "udp", Target: "192.0.2.2:80", Meter: true}}
	set := map[string]*config{c.ID: c}
	next := tab.newMeter(set, map[string]*counter{c.ID: {}})
	existing := "-N HA123A\n-N OTHER\n-A FORWARD -j HA123A\n-A FORWARD -j OTHER\n"
	closed := tab.program("mangle", existing, iptUpdate{set: set, block: true})
	if strings.Contains(closed, "FORWARD") || !strings.Contains(closed, "-j DROP") {
		t.Fatal("closed guard touched active counters", closed)
	}
	swap := tab.program("mangle", existing, iptUpdate{set: set, next: next, keep: tab.meter.chain})
	for _, match := range []string{"-D FORWARD -j HA123A", "-I FORWARD 1 -j HA123B", "-N HA123B", "--ctstate DNAT", "--ctdir ORIGINAL", "--ctdir REPLY"} {
		if !strings.Contains(swap, match) {
			t.Fatal("missing", match, swap)
		}
	}
	for _, forbidden := range []string{"-F HA123A", "-X HA123A", "OTHER", "service", "-F FORWARD"} {
		if strings.Contains(swap, forbidden) {
			t.Fatal("unsafe swap", swap)
		}
	}
	if strings.Count(swap, "COMMIT") != 1 {
		t.Fatal("non-atomic meter swap", swap)
	}
}

// The remaining helpers are used only by TestIsolatedNAT inside its router.
func breakIPTMeter(t *testing.T, m *Manager) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	tab := m.ipt
	for _, args := range [][]string{
		{"-t", "mangle", "-N", "HA_UNRELATED"},
		{"-t", "mangle", "-A", "FORWARD", "-j", "HA_UNRELATED"},
		{"-t", "nat", "-F", tab.prefix + "P"},
		{"-t", "mangle", "-D", tab.meter.chain, "1"},
	} {
		if _, err := tab.run(tab.tool, "", args...); err != nil {
			t.Fatal(err)
		}
	}
	if tab.sample(tab.meter) == nil || tab.rulesHealth() == nil {
		t.Fatal("accepted incomplete counters or drifted rules")
	}
}

func checkIPTMeterRollback(t *testing.T, m *Manager, l spec.Listener) {
	t.Helper()
	wrapper := t.TempDir() + "/iptables"
	m.mu.Lock()
	tool, old := m.ipt.tool, m.ipt.meter.chain
	// Fail once, only on the final read of the detached chain. The earlier
	// preflight read must succeed, and the failed revision must be undone.
	script := fmt.Sprintf(`#!/bin/sh
if [ "$4" = "%[2]s" ] && [ "$5" = "-v" ] && [ ! -f "$0.done" ]; then
    if ! "%[1]s" -t mangle -S FORWARD | grep -q "%[2]s"; then
        touch "$0.done"
        exit 1
    fi
fi
exec "%[1]s" "$@"
`, tool, old)
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		m.mu.Unlock()
		t.Fatal(err)
	}
	m.ipt.tool = wrapper
	m.mu.Unlock()
	err := m.Apply(t.Context(), []spec.Listener{l})
	m.mu.Lock()
	m.ipt.tool = tool
	ok := m.ipt.meter.chain == old && len(m.ipt.active) == 2
	m.mu.Unlock()
	if _, e := os.Stat(wrapper + ".done"); e != nil || err == nil || !ok || m.Health() != nil {
		t.Fatal("meter read failure not rolled back", e, err, ok, m.Health())
	}
}

func checkIPTMeterClose(t *testing.T, m *Manager, l spec.Listener) {
	t.Helper()
	if data, err := m.ipt.inspect("mangle"); err != nil || data != "" {
		t.Fatal("leaked rules after normal removal", data, err)
	}
	l.Meter = true
	apply(t, m, l)
	wrapper := t.TempDir() + "/iptables"
	m.mu.Lock()
	tool := m.ipt.tool
	script := fmt.Sprintf("#!/bin/sh\nif [ \"$5\" = \"-v\" ]; then exit 1; fi\nexec %q \"$@\"\n", tool)
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		m.mu.Unlock()
		t.Fatal(err)
	}
	m.ipt.tool = wrapper
	m.mu.Unlock()
	err := m.Close()
	m.ipt.tool = tool
	if err == nil {
		t.Fatal("lost final read failure")
	}
	if data, e := m.ipt.run(tool, "", "-t", "mangle", "-S", "FORWARD"); e != nil || !strings.Contains(data, "-A FORWARD -j HA_UNRELATED") {
		t.Fatal("unrelated chain lost", data, e)
	}
}
