package driver

import (
	"bufio"
	"io"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The only supported source of kernel counters is the local read-only
// conntrack accounting table. Never run an external tool or change sysctls.
type kernelTuple struct {
	proto          string
	front, backend netip.AddrPort
}
type kernelFlow struct {
	listener   string
	src, reply netip.AddrPort
	tuple      kernelTuple
}
type kernelSnapshot struct {
	grant string
	rows  map[kernelFlow]sourceCounts
}

func kernelTupleIndex(entries []spec.Listener) map[kernelTuple]string {
	index := map[kernelTuple]string{}
	for _, l := range entries {
		if l.Role != "entry" || l.Driver != "iptables" && l.Driver != "nftables" || l.ID == "" || l.Port <= 0 || l.Port > 65535 {
			continue
		}
		ip, e := netip.ParseAddr(l.Bind)
		dst, err := netip.ParseAddrPort(l.Target)
		if e != nil || err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || !dst.Addr().Is4() || dst.Port() == 0 {
			continue
		}
		for _, proto := range []string{"tcp", "udp"} {
			if proto != l.Protocol && l.Protocol != "both" {
				continue
			}
			k := kernelTuple{proto, netip.AddrPortFrom(ip, uint16(l.Port)), dst}
			if _, dup := index[k]; dup {
				index[k] = ""
			} else {
				index[k] = l.ID
			}
		}
	}
	return index
}

// Match both the original destination and the reply source so that unrelated
// host traffic, stale DNAT mappings and other ports cannot be attributed.
func kernelLine(line string, index map[kernelTuple]string) (kernelFlow, sourceCounts, bool) {
	var k kernelFlow
	var v sourceCounts
	f := strings.Fields(line)
	if len(f) < 13 || f[0] != "ipv4" || f[1] != "2" || f[2] != "tcp" && f[2] != "udp" {
		return k, v, false
	}
	var fields [2][5]string
	n := -1
	for _, field := range f[5:] {
		if field == "[UNREPLIED]" {
			return k, v, false
		}
		tag, s, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		i := -1
		switch tag {
		case "src":
			n++
			i = 0
		case "dst":
			i = 1
		case "sport":
			i = 2
		case "dport":
			i = 3
		case "bytes":
			i = 4
		case "zone":
			if s != "0" {
				return k, v, false
			}
		}
		if i < 0 {
			continue
		}
		if n < 0 || n > 1 || fields[n][i] != "" || s == "" {
			return k, v, false
		}
		fields[n][i] = s
	}
	endpoint := func(dir, pos int) netip.AddrPort {
		a, e := netip.ParseAddrPort(fields[dir][pos] + ":" + fields[dir][pos+2])
		if e != nil || !a.Addr().Is4() || a.Port() == 0 {
			return netip.AddrPort{}
		}
		return a
	}
	k.tuple = kernelTuple{f[2], endpoint(0, 1), endpoint(1, 0)}
	k.listener = index[k.tuple]
	k.src, k.reply = endpoint(0, 0), endpoint(1, 1)
	if k.listener == "" || !k.src.IsValid() || !k.reply.IsValid() {
		return k, v, false
	}
	var e1, e2 error
	v.rx, e1 = strconv.ParseUint(fields[0][4], 10, 64)
	v.tx, e2 = strconv.ParseUint(fields[1][4], 10, 64)
	return k, v, e1 == nil && e2 == nil
}

func readKernelSources(r io.Reader, index map[kernelTuple]string) (map[kernelFlow]sourceCounts, bool) {
	rows := map[kernelFlow]sourceCounts{}
	limit := &io.LimitedReader{R: r, N: 4 << 20}
	scanner := bufio.NewScanner(limit)
	gap := false
	for scanner.Scan() {
		k, v, ok := kernelLine(scanner.Text(), index)
		if !ok {
			if k.listener != "" {
				gap = true
			}
			continue
		}
		if len(rows) >= 8192 {
			return rows, true
		}
		rows[k] = v
	}
	return rows, gap || scanner.Err() != nil || limit.N == 0
}

func (m *sourceMeter) kernelMerge(grant string, rows map[kernelFlow]sourceCounts, gap bool) {
	before := m.kernel
	m.kernel = kernelSnapshot{grant, rows}
	m.limited = m.limited || gap
	if before.grant != grant {
		return
	}
	for k, v := range rows {
		old, found := before.rows[k]
		if !found {
			continue
		}
		if v.rx < old.rx || v.tx < old.tx {
			m.limited = true
			continue
		}
		if v == old {
			continue
		}
		key := sourceKey{k.src.Addr(), k.listener}
		counter, exists := m.rows[key]
		if !exists && len(m.rows) >= spec.MaxSourceRows {
			m.limited = true
			continue
		}
		rx, tx := v.rx-old.rx, v.tx-old.tx
		if rx > 1<<48 || tx > 1<<48 || counter.rx > 1<<48-rx || counter.tx > 1<<48-tx {
			m.limited = true
			continue
		}
		m.rows[key] = sourceCounts{counter.rx + rx, counter.tx + tx}
	}
}

func (d *Manager) KernelSources(entries []spec.Listener, grant string, expires time.Time) {
	m := &d.slots.sources
	m.mu.Lock()
	if grant == "" || runtime.GOOS != "linux" || !m.active.Load() || m.policy.Ticket == "" || !time.Now().Before(m.until) || !time.Now().Before(expires) {
		m.kernel = kernelSnapshot{}
		m.mu.Unlock()
		return
	}
	ticket := m.policy.Ticket
	m.mu.Unlock()
	index := kernelTupleIndex(entries)
	var rows map[kernelFlow]sourceCounts
	gap := false
	if len(index) > 0 {
		f, err := os.Open("/proc/net/nf_conntrack")
		if err == nil {
			rows, gap = readKernelSources(f, index)
			f.Close()
		} else {
			gap = true
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if ticket != m.policy.Ticket || !time.Now().Before(m.until) || !time.Now().Before(expires) {
		m.kernel = kernelSnapshot{}
		return
	}
	m.kernelMerge(grant, rows, gap)
}
