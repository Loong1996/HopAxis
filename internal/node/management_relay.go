package node

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/managementrelay"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const managementRelayClientKey = "management-relay/client-v1"

type managementRouteState struct {
	Paths  []spec.ManagementEndpoint `json:"paths"`
	Active string                    `json:"active"`
	Direct string                    `json:"direct"`
}

type managementRelayState struct {
	client      managementRouteState
	fronts      map[string]*managementrelay.Service
	routes      []spec.ManagementRelayRoute
	revision    int64
	probe       int64
	reportError string
	clientError string
	request     time.Time
	retry       time.Time
	latency     int64
}

func (n *Node) closeManagementRelay() {
	for _, service := range n.managementRelay.fronts {
		service.Close()
	}
}

// Only previously authenticated client routes survive a restart. Front
// listeners must obtain a fresh lease from the pinned controller first.
func (n *Node) loadManagementRelay() {
	var c managementRouteState
	if persist.Load(n.db, managementRelayClientKey, &c) == nil && validManagementPaths(c.Paths, c.Direct) {
		n.managementRelay.client = c
	}
}

func validManagementPaths(paths []spec.ManagementEndpoint, direct string) bool {
	if len(paths) > 2 || direct != "" && !spec.ValidManagementEndpoint(direct) || len(paths) > 0 && direct != "" {
		return false
	}
	for i, p := range paths {
		if !spec.ValidManagementRelayID(p.ID) || !spec.ValidManagementEndpoint(p.Endpoint) || i > 0 && (paths[0].ID == p.ID || paths[0].Endpoint == p.Endpoint) {
			return false
		}
	}
	return true
}

func (n *Node) managementRelayReport(r *spec.Report) {
	if len(r.Status.Drivers) < spec.MaxNodeCapabilities {
		r.Status.Drivers = append(r.Status.Drivers, spec.ManagementRelayFeature)
	}
	if n.o.AllowManagementRelays && len(r.Status.Drivers) < spec.MaxNodeCapabilities {
		r.Status.Drivers = append(r.Status.Drivers, spec.ManagementRelayFrontFeature)
	}
	m := &n.managementRelay
	if !slices.Contains(n.features, spec.ManagementRelayFeature) || (m.revision == 0 && m.client.Active == "" && m.reportError == "") {
		return
	}
	report := &spec.ManagementRelayReport{Revision: m.revision, Active: m.client.Active, LatencyMS: m.latency, Error: m.reportError}
	if report.Error == "" {
		report.Error = m.clientError
	}
	for _, route := range m.routes {
		if service := m.fronts[route.ID]; service != nil {
			report.Routes = append(report.Routes, service.Status())
		}
	}
	r.ManagementRelay = report
}

func (n *Node) relayKey(id string) (ed25519.PrivateKey, error) {
	key := "management-relay/key-v1/" + id
	var seed []byte
	err := persist.Load(n.db, key, &seed)
	if errors.Is(err, sql.ErrNoRows) {
		seed = make([]byte, ed25519.SeedSize)
		if _, err := rand.Read(seed); err != nil {
			return nil, err
		}
		err = persist.Save(n.db, key, seed)
	}
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("无法读取中继专用密钥")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func (n *Node) managementRelayReply(ctx context.Context, reply spec.Reply) {
	cfg := reply.ManagementRelay
	if cfg == nil || !slices.Contains(reply.Features, spec.ManagementRelayFeature) || reply.Diverged {
		return
	}
	m := &n.managementRelay
	if cfg.Revision <= 0 || len(cfg.Routes) > spec.MaxManagementRelays || !validManagementPaths(cfg.Paths, cfg.Direct) || len(cfg.Routes) > 0 && len(cfg.Paths) > 0 {
		m.reportError = "invalid"
		return
	}
	seen := make(map[string]bool, len(cfg.Routes))
	for _, route := range cfg.Routes {
		if route.Validate() != nil || route.Front != n.o.ID || seen[route.ID] {
			m.reportError = "invalid"
			return
		}
		seen[route.ID] = true
	}
	m.reportError = ""
	probe := m.probe != cfg.Probe
	m.probe = cfg.Probe
	m.revision = cfg.Revision
	if m.fronts == nil {
		m.fronts = map[string]*managementrelay.Service{}
	}
	for _, route := range m.routes {
		service := m.fronts[route.ID]
		if service != nil && (!slices.Contains(cfg.Routes, route) || !n.o.AllowManagementRelays || !service.Renew(probe)) {
			service.Close()
			delete(m.fronts, route.ID)
			if !seen[route.ID] && route.Mode == "reverse_ssh" {
				_, _ = n.db.Exec("DELETE FROM kv WHERE k=?", "management-relay/key-v1/"+route.ID)
			}
		}
	}
	m.routes = slices.Clone(cfg.Routes)
	for _, route := range cfg.Routes {
		if len(m.client.Paths) > 0 {
			m.reportError = "invalid"
			break
		}
		if !n.o.AllowManagementRelays {
			m.reportError = "disabled"
			break
		}
		if m.fronts[route.ID] != nil {
			continue
		}
		var key ed25519.PrivateKey
		var err error
		if route.Mode == "reverse_ssh" {
			key, err = n.relayKey(route.ID)
			if err != nil {
				m.reportError = "key"
				continue
			}
		}
		service, err := managementrelay.Start(ctx, route, n.managementOrigin(), n.auth.Pin, key)
		if err != nil {
			m.reportError = "invalid"
			continue
		}
		m.fronts[route.ID] = service
	}
	if len(cfg.Routes) > 0 {
		return
	}
	if slices.Equal(cfg.Paths, m.client.Paths) && cfg.Direct == m.client.Direct && !probe && m.clientError == "" {
		return
	}
	if !probe && time.Now().Before(m.retry) {
		return
	}
	m.retry = time.Now().Add(8 * time.Second)
	next := managementRouteState{Paths: slices.Clone(cfg.Paths), Direct: cfg.Direct}
	targets := cfg.Paths
	if len(targets) == 0 {
		// An absent or withdrawn grant is not permission for the IX to
		// contact its old direct origin. Require the explicit direct policy.
		if len(m.client.Paths) > 0 && cfg.Direct == "" {
			m.clientError = "unreachable"
			return
		}
		origin := cfg.Direct
		if origin == "" {
			origin = n.o.Controller
		}
		targets = []spec.ManagementEndpoint{{Endpoint: origin}}
	}
	// Verify end-to-end TLS and a complete request before replacing a
	// working path. Failed management updates never touch driver state.
	for _, target := range targets {
		// Relay transport is always direct to its approved endpoint. Never
		// ask an unrelated system proxy to connect to the IX loopback port.
		proxy := n.proxy
		detach := len(m.client.Paths) > 0 && target.ID == ""
		if target.ID != "" || detach {
			proxy = "direct"
		}
		candidate := n.probeManagementOrigin(ctx, target.Endpoint, proxy)
		if candidate != nil && target.ID == "" && slices.Contains(reply.Features, spec.LifecycleFeature) && !n.verifyDirect(ctx, candidate, target.Endpoint, cfg.Revision) {
			candidate.CloseIdleConnections()
			candidate = nil
		}
		if candidate == nil {
			continue
		}
		next.Active = target.ID
		err := n.db.Update(func(tx *sql.Tx) error {
			if detach {
				if err := persist.Save(tx, "proxy", proxy); err != nil {
					return err
				}
			}
			return persist.Save(tx, managementRelayClientKey, next)
		})
		if err != nil {
			candidate.CloseIdleConnections()
			m.clientError = "storage"
			return
		}
		if detach {
			n.proxy = proxy
		}
		m.client = next
		m.clientError = ""
		m.retry = time.Time{}
		n.client.CloseIdleConnections()
		n.client = candidate
		return
	}
	m.clientError = "unreachable"
}

func (n *Node) probeManagementOrigin(ctx context.Context, origin, proxy string) *http.Client {
	if n.client == nil || !spec.ValidManagementEndpoint(origin) {
		return nil
	}
	transport, ok := n.client.Transport.(*http.Transport)
	if !ok {
		return nil
	}
	tr := transport.Clone()
	if err := n.routeTransport(tr, origin, proxy, n.channel); err != nil {
		return nil
	}
	client := *n.client
	client.Transport = tr
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(probe, http.MethodGet, origin+"/healthz", nil)
	if err != nil {
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		tr.CloseIdleConnections()
		return nil
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		tr.CloseIdleConnections()
		return nil
	}
	return &client
}

func (n *Node) managementProxy() string {
	if len(n.managementRelay.client.Paths) > 0 {
		return "direct"
	}
	return n.proxy
}

func (n *Node) managementOrigin() string {
	m := &n.managementRelay
	for _, target := range m.client.Paths {
		if target.ID == m.client.Active {
			return target.Endpoint
		}
	}
	if m.client.Direct != "" {
		return m.client.Direct
	}
	if len(m.client.Paths) > 0 {
		return m.client.Paths[0].Endpoint
	}
	return n.o.Controller
}

func (n *Node) managementResult(err error) {
	m := &n.managementRelay
	if err == nil {
		m.latency = time.Since(m.request).Milliseconds()
		if m.clientError == "switch" {
			if persist.Save(n.db, managementRelayClientKey, m.client) == nil {
				m.clientError = ""
			}
		}
		return
	}
	if len(m.client.Paths) != 2 {
		return
	}
	for _, target := range m.client.Paths {
		if target.ID != m.client.Active {
			m.client.Active = target.ID
			m.clientError = "switch"
			n.client.CloseIdleConnections()
			return
		}
	}
}
