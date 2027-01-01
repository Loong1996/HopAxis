// Package observe samples local system counters and measures existing routes.
// No network request is issued for resource discovery.
package observe

import (
	"math"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/sys/unix"
)

type Sampler struct {
	last        *spec.Resources
	total, idle uint64
}

func pct(n, d uint64) *float64 {
	if d == 0 || n > d {
		return nil
	}
	f := math.Round(1000*float64(n)/float64(d)) / 10
	return &f
}

func (s *Sampler) cpu(line string) *float64 {
	fields := strings.Fields(strings.SplitN(line, "\n", 2)[0])
	if len(fields) < 5 || fields[0] != "cpu" {
		return nil
	}
	var total, idle uint64
	// Do not double count guest / guest_nice, already included in user/nice.
	for i, part := range fields[1:min(9, len(fields))] {
		v, e := strconv.ParseUint(part, 10, 64)
		if e != nil {
			return nil
		}
		total += v
		if i == 3 || i == 4 {
			idle += v
		}
	}
	prev, old := s.total, s.idle
	s.total, s.idle = total, idle
	if prev == 0 || total <= prev || idle < old || idle-old > total-prev {
		return nil
	}
	return pct((total-prev)-(idle-old), total-prev)
}

func memory(doc string) (uint64, *float64) {
	var all, avail uint64
	var found bool
	for line := range strings.SplitSeq(doc, "\n") {
		parts := strings.Fields(line)
		if len(parts) < 3 || parts[2] != "kB" {
			continue
		}
		switch parts[0] {
		case "MemTotal:", "MemAvailable:":
			v, e := strconv.ParseUint(parts[1], 10, 54)
			if e != nil {
				continue
			}
			if parts[0] == "MemTotal:" {
				all = v * 1024
			} else {
				avail = v * 1024
				found = true
			}
		}
	}
	if !found || avail > all {
		return all, nil
	}
	return all, pct(all-avail, all)
}

func field(text, group, name string) *uint64 {
	for l := range strings.SplitSeq(text, "\n") {
		words := strings.Fields(l)
		if len(words) == 0 || words[0] != group+":" {
			continue
		}
		for i := 1; i+1 < len(words); i += 2 {
			if words[i] != name {
				continue
			}
			v, e := strconv.ParseUint(words[i+1], 10, 64)
			if e == nil {
				return &v
			}
		}
	}
	return nil
}

func established(text string) *uint64 {
	idx := -1
	for line := range strings.SplitSeq(text, "\n") {
		words := strings.Fields(line)
		if len(words) == 0 || words[0] != "Tcp:" {
			continue
		}
		if idx > 0 && idx < len(words) {
			v, e := strconv.ParseUint(words[idx], 10, 64)
			if e == nil {
				return &v
			}
		}
		idx = slices.Index(words, "CurrEstab")
	}
	return nil
}

func read(file string) string { data, _ := os.ReadFile("/proc/" + file); return string(data) }

// Only reserve the temporary socket when a signed-in administrator starts a
// test. The automatic range never replaces a configured business listener.
const DefaultProbePort = 19001

// An explicit listener setting is a local ceiling, never overridden by a panel.
func AutomaticProbePort() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("HOPAXIS_OBSERVE_PORT"))) {
	case "", "1", "auto", "true", "on":
		return true
	}
	return false
}
func ProbePort() int { return ProbePortFor("", nil) }

// EffectiveProbePort intersects a per-node choice with local provisioning.
func EffectiveProbePort(node string, listeners []spec.Listener, choice *int) int {
	if choice == nil {
		return ProbePortFor(node, listeners)
	}
	if *choice < 1024 || *choice > 65535 || !AutomaticProbePort() && ProbePort() != *choice {
		return 0
	}
	for _, l := range listeners {
		if l.NodeID == node && l.Port == *choice {
			return 0
		}
	}
	return *choice
}
func ProbePortFor(node string, listeners []spec.Listener) int {
	raw := strings.TrimSpace(os.Getenv("HOPAXIS_OBSERVE_PORT"))
	if AutomaticProbePort() {
		var used [16]bool
		for _, l := range listeners {
			i := l.Port - DefaultProbePort
			if (l.NodeID == node || node == "") && i >= 0 && i < len(used) {
				used[i] = true
			}
		}
		for i, busy := range used {
			if !busy {
				return DefaultProbePort + i
			}
		}
		return 0
	}
	port, e := strconv.Atoi(raw)
	if e != nil || port < 1024 || port > 65535 {
		return 0
	}
	return port
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("2001:db8::/32"),
}

func public(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
func localTools(platform string) *spec.LinuxTools {
	if platform != "linux" {
		return nil
	}
	_, tracerouteErr := exec.LookPath("traceroute")
	_, mtrErr := exec.LookPath("mtr")
	return &spec.LinuxTools{Traceroute: tracerouteErr == nil, MTR: mtrErr == nil, TraceEnabled: traceEnabled()}
}

func (s *Sampler) Read(dir string) *spec.Resources {
	return s.ReadSince(dir, 5*time.Second)
}

// ReadSince reuses the latest local sample until an active subscriber needs
// a fresher one. The original timestamp remains attached on a cache hit.
func (s *Sampler) ReadSince(dir string, age time.Duration) *spec.Resources {
	if s.last != nil && time.Since(s.last.SampledAt) < max(time.Second, age) {
		return s.last
	}
	m := &spec.Resources{SampledAt: time.Now().UTC(), ProbePort: ProbePort(), Chain: true}
	m.LinuxTools = localTools(runtime.GOOS)
	m.CPU = s.cpu(read("stat"))
	m.MemoryBytes, m.Memory = memory(read("meminfo"))
	var fs unix.Statfs_t
	if unix.Statfs(dir, &fs) == nil && fs.Bsize > 0 && fs.Blocks > 0 && fs.Bfree <= fs.Blocks {
		m.DiskBytes = uint64(fs.Blocks) * uint64(fs.Bsize)
		m.Disk = pct(uint64(fs.Blocks-fs.Bfree), uint64(fs.Blocks))
	}
	if parts := strings.Fields(read("loadavg")); len(parts) >= 3 {
		m.HasLoad = true
		for i := range 3 {
			v, e := strconv.ParseFloat(parts[i], 64)
			if e != nil || math.IsNaN(v) || math.IsInf(v, 0) {
				m.HasLoad = false
				break
			}
			m.Load[i] = v
		}
	}
	if parts := strings.Fields(read("uptime")); len(parts) > 0 {
		if t, e := strconv.ParseFloat(parts[0], 64); e == nil && t > 0 {
			m.Uptime = uint64(t)
		}
	}
	m.TCP = established(read("net/snmp"))
	m.UDP = field(read("net/sockstat"), "UDP", "inuse")
	if v := field(read("net/sockstat6"), "UDP6", "inuse"); v != nil && m.UDP != nil {
		*m.UDP += *v
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		p, err := netip.ParsePrefix(a.String())
		if err != nil {
			continue
		}
		ip := p.Addr().Unmap()
		if !ip.IsGlobalUnicast() {
			continue
		}
		m.Addresses = append(m.Addresses, ip.String())
		if public(ip) {
			m.Public = append(m.Public, ip.String())
		}
		if len(m.Addresses) >= 64 {
			break
		}
	}
	slices.Sort(m.Addresses)
	slices.Sort(m.Public)
	m.Addresses = slices.Compact(m.Addresses)
	m.Public = slices.Compact(m.Public)
	s.last = m
	return m
}
