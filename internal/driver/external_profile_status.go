package driver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// An opaque per-process version lets an administrator's confirmation expire
// after local edits without publishing an enumerable hash of a loopback port.
var externalVersionSalt = rand.Text()

func (p externalProfile) status() spec.ExternalServiceStatus {
	grant := spec.ExternalServiceGrant(p.name, p.protocol, p.target)
	digest := sha256.Sum256([]byte(externalVersionSalt + grant + p.local + "\x00" + p.health))
	return spec.ExternalServiceStatus{
		Name: p.name, Protocol: p.protocol, Grant: grant,
		Version: hex.EncodeToString(digest[:]), Health: "unchecked",
	}
}

// ExternalServices takes no endpoint or profile selection from the caller.
// A single private manifest controls both forwarding and opt-in handshakes.
// Keep the manager locked across the bounded checks so a replacement listener
// cannot capture a checked address between the conflict test and connect.
func (m *Manager) ExternalServices(ctx context.Context) *spec.ExternalServiceReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	profiles, err := selectedProfiles(m.nodeSettings)
	if err != nil || m.closed {
		return &spec.ExternalServiceReport{Invalid: true}
	}

	byPort := map[int][]*config{}
	active := map[string][]*config{}
	for _, c := range m.desired {
		byPort[c.Port] = append(byPort[c.Port], c)
		if c.Driver == "external" {
			active[c.ExternalProfile] = append(active[c.ExternalProfile], c)
		}
	}

	report := &spec.ExternalServiceReport{}
	var pending []int
	for _, name := range slices.Sorted(maps.Keys(profiles)) {
		p := profiles[name]
		row := p.status()
		for _, c := range active[name] {
			if !p.matches(c) {
				row.Changed = true
			}
			if w := m.running[c.ID]; w != nil && w.health() == nil {
				row.Active++
			}
		}
		peer := p.endpoint()
		if slices.ContainsFunc(byPort[peer.Port], peer.conflicts) {
			row.Health = "conflict"
		} else if p.health == "tcp" && !m.nodeSettings.NoHealth && (len(m.nodeSettings.Transports) == 0 || row.Active > 0) {
			row.Health = "unknown"
			pending = append(pending, len(report.Profiles))
		}
		report.Profiles = append(report.Profiles, row)
	}
	if len(pending) == 0 {
		return report
	}

	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	var workers sync.WaitGroup
	const parallel = 8
	for i := 0; i < min(parallel, len(pending)); i++ {
		workers.Go(func() {
			dialer := net.Dialer{Timeout: 80 * time.Millisecond}
			for j := i; j < len(pending) && ctx.Err() == nil; j += parallel {
				row := &report.Profiles[pending[j]]
				conn, err := dialer.DialContext(ctx, "tcp", profiles[row.Name].local)
				if err == nil {
					_ = conn.Close()
					row.Health = "tcp_open"
				} else if ctx.Err() == nil {
					row.Health = "tcp_failed"
				}
			}
		})
	}
	workers.Wait()
	return report
}
