package control

import (
	"crypto/x509"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/managementrelay"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	managementPolicyKey = "management-relay/policy-v1"
	managementConfigKey = "management-relay/config-v1/"
	managementReportKey = "management-relay/report-v1/"
)

type managementPath struct {
	Node      string `json:"node"`
	Primary   string `json:"primary"`
	Backup    string `json:"backup"`
	Failback  bool   `json:"failback,omitempty"`
	DirectTCP bool   `json:"direct_tcp,omitempty"`
}

type managementPolicy struct {
	Cleanup  []managementCleanup         `json:"cleanup,omitempty"`
	Revision int64                       `json:"revision"`
	Routes   []spec.ManagementRelayRoute `json:"routes"`
	Paths    map[string]managementPath   `json:"paths"`
	Grants   map[string]string           `json:"grants"`
}

type managementAssignment struct {
	DirectKey string                     `json:"direct_key,omitempty"`
	Previous  string                     `json:"previous,omitempty"`
	FrontKey  string                     `json:"front_key,omitempty"`
	Config    spec.ManagementRelayConfig `json:"config"`
}

type managementReceipt struct {
	At     time.Time                  `json:"at"`
	Report spec.ManagementRelayReport `json:"report"`
}

type managementRouteView struct {
	spec.ManagementRelayRoute
	SSHUser       string    `json:"ssh_user,omitempty"`
	AuthorizedKey string    `json:"authorized_key,omitempty"`
	PublicKey     string    `json:"-"`
	Ready         bool      `json:"ready"`
	Error         string    `json:"error,omitempty"`
	LatencyMS     int64     `json:"latency_ms"`
	Connections   int       `json:"connections"`
	Accepted      int64     `json:"accepted"`
	Attempts      int64     `json:"attempts"`
	Updated       time.Time `json:"updated"`
}

type managementPathView struct {
	managementPath
	Active    string    `json:"active,omitempty"`
	LatencyMS int64     `json:"latency_ms"`
	Error     string    `json:"error,omitempty"`
	Updated   time.Time `json:"updated"`
}

type managementFront struct {
	TCP     bool   `json:"tcp,omitempty"`
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
	Online  bool   `json:"online"`
}

type managementView struct {
	TCPPort uint16                `json:"tcp_port,omitempty"`
	Cleanup []managementRouteView `json:"cleanup,omitempty"`
	Review  string                `json:"review"`
	Routes  []managementRouteView `json:"routes"`
	Paths   []managementPathView  `json:"paths"`
	Fronts  []managementFront     `json:"fronts"`
}

func managementPolicies(db persist.DB) (managementPolicy, error) {
	p := managementPolicy{Routes: []spec.ManagementRelayRoute{}, Paths: map[string]managementPath{}, Grants: map[string]string{}}
	err := persist.Load(db, managementPolicyKey, &p)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return p, err
}

func (p managementPolicy) route(id string) (spec.ManagementRelayRoute, bool) {
	for _, r := range p.Routes {
		if r.ID == id {
			return r, true
		}
	}
	return spec.ManagementRelayRoute{}, false
}

func managementNodeKey(db persist.DB, id string) (string, error) {
	var cert string
	if err := db.QueryRow("SELECT cert FROM nodes WHERE id=?", id).Scan(&cert); err != nil {
		return "", err
	}
	if cert == "" {
		return "", nil
	}
	c, err := parse(cert)
	if err != nil {
		return "", err
	}
	return identity.Fingerprint(c), nil
}

func managementReceiptFor(db persist.DB, node string) (managementReceipt, error) {
	var receipt managementReceipt
	err := persist.Load(db, managementReportKey+node, &receipt)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return receipt, err
}

// A policy write changes only affected nodes' assignment revisions. Keep
// prior public keys for cleanup, but do not treat their stale receipts as
// proof that a new route, direct connection or listener is working.
func currentManagementReceipt(db persist.DB, id string) (managementReceipt, bool, error) {
	receipt, err := managementReceiptFor(db, id)
	if err != nil || !recentNodeReport(receipt.At, time.Now()) {
		return receipt, false, err
	}
	var assignment managementAssignment
	err = persist.Load(db, managementConfigKey+id, &assignment)
	if errors.Is(err, sql.ErrNoRows) {
		return receipt, false, nil
	}
	if err != nil {
		return receipt, false, err
	}
	return receipt, validManagementReport(assignment.Config, receipt.Report), nil
}

func managementErrorCode(code string) bool {
	switch code {
	case "", "invalid", "disabled", "unreachable", "storage", "switch", "key", "bind", "controller", "host_changed", "ssh_connect", "ssh_lost", "ssh_auth", "ssh_listen", "listen_lost":
		return true
	}
	return false
}

func validManagementReport(cfg spec.ManagementRelayConfig, r spec.ManagementRelayReport) bool {
	if r.Revision != cfg.Revision || len(r.Routes) > len(cfg.Routes) || !managementErrorCode(r.Error) || r.LatencyMS < 0 || r.LatencyMS > 60000 {
		return false
	}
	if r.Active != "" && !spec.ValidManagementRelayID(r.Active) {
		return false
	}
	if r.Error == "" {
		if len(cfg.Paths) == 0 && r.Active != "" {
			return false
		}
		if len(cfg.Paths) > 0 && !slices.ContainsFunc(cfg.Paths, func(path spec.ManagementEndpoint) bool { return path.ID == r.Active }) {
			return false
		}
	}
	allowed := map[string]spec.ManagementRelayRoute{}
	for _, route := range cfg.Routes {
		allowed[route.ID] = route
	}
	for _, row := range r.Routes {
		route, ok := allowed[row.ID]
		if !ok || row.LatencyMS < 0 || row.LatencyMS > 60000 || row.Accepted < 0 || row.Attempts < 0 || row.Connections < 0 || row.Connections > 16 || !managementErrorCode(row.Error) || row.Ready && row.Error != "" {
			return false
		}
		if route.Mode == "reverse_ssh" {
			if !managementrelay.ValidPublicKey(row.PublicKey) {
				return false
			}
		} else if row.PublicKey != "" {
			return false
		}
		delete(allowed, row.ID)
	}
	return true
}

// Protected by Server.mu. A nil assignment is a negative lookup, so a
// normal node with no relay incurs no additional steady-state KV operations.
type managementRelayCache map[string]*managementCacheEntry
type managementCacheEntry struct {
	assignment *managementAssignment
	saved      managementReceipt
}

func relayTCPFront(drivers []string) bool {
	return slices.Contains(drivers, spec.ManagementRelayTCPFeature) || slices.Contains(drivers, spec.ManagementRelayTCPFrontOnly)
}

func (s *Server) commitManagementCache(id string, next *managementCacheEntry) {
	if s.managementRelays == nil || len(s.managementRelays) > 2048 {
		s.managementRelays = make(managementRelayCache)
	}
	s.managementRelays[id] = next
}

func relayStateChanged(old, latest spec.ManagementRelayReport) bool {
	if old.Revision != latest.Revision || old.Active != latest.Active || old.Error != latest.Error || len(old.Routes) != len(latest.Routes) {
		return true
	}
	for i, row := range latest.Routes {
		prev := old.Routes[i]
		if row.ID != prev.ID || row.Ready != prev.Ready || row.Error != prev.Error || row.PublicKey != prev.PublicKey {
			return true
		}
	}
	return false
}

// Early feature negotiation keeps older strict protocol decoders working.
// A new cache entry can only become visible after the heartbeat commits.
func (s *Server) managementRelayExchange(tx *sql.Tx, peer *x509.Certificate, catalog *heartbeatIndex, r spec.Report, reply *spec.Reply) (*managementCacheEntry, error) {
	if reply.Diverged || !slices.Contains(r.Status.Drivers, spec.ManagementRelayFeature) {
		return nil, nil
	}
	reply.Features = append(reply.Features, spec.ManagementRelayFeature)
	supportsTCP := slices.Contains(r.Status.Drivers, spec.ManagementRelayTCPFeature)
	forwardsTCP := relayTCPFront(r.Status.Drivers)
	if forwardsTCP {
		reply.Features = append(reply.Features, spec.ManagementRelayTCPFeature)
	}
	id := peer.Subject.CommonName
	var update *managementCacheEntry
	entry := s.managementRelays[id]
	if entry == nil {
		var stored managementAssignment
		err := persist.Load(tx, managementConfigKey+id, &stored)
		if errors.Is(err, sql.ErrNoRows) {
			return &managementCacheEntry{}, nil
		}
		if err != nil {
			return nil, err
		}
		entry = &managementCacheEntry{assignment: &stored}
		update = entry
	}
	if entry.assignment == nil {
		return nil, nil
	}
	cfg := entry.assignment.Config
	if !supportsTCP {
		// Do not renew or switch an older IX to an unsupported transport.
		if spec.ValidManagementTCP(cfg.Direct) || slices.ContainsFunc(cfg.Paths, func(p spec.ManagementEndpoint) bool { return spec.ValidManagementTCP(p.Endpoint) }) {
			return update, nil
		}
		cfg.Failback = false
	}
	if key := entry.assignment.DirectKey; key != "" {
		if key != identity.Fingerprint(peer) || !slices.Contains(r.Status.Drivers, spec.LifecycleFeature) || reply.Target != nil ||
			cfg.Direct != "" && !slices.Contains(s.trustedOrigins(), cfg.Direct) {
			return update, nil
		}
		reply.Features = append(reply.Features, spec.LifecycleFeature)
	}
	if len(cfg.Routes) > 0 {
		if !slices.Contains(r.Status.Drivers, spec.ManagementRelayFrontFeature) || identity.Fingerprint(peer) != entry.assignment.FrontKey {
			// Revoke the listener lease. Preserve the previous public key
			// solely so the restricted IX account can still be removed.
			cfg.Routes = nil
			reply.ManagementRelay = &cfg
			return update, nil
		} else {
			cfg.Routes = slices.DeleteFunc(slices.Clone(cfg.Routes), func(route spec.ManagementRelayRoute) bool {
				_, exists := catalog.interfaces[route.Node]
				if route.TCP() {
					if !forwardsTCP {
						return true
					}
					cfg.TCPPort = s.nodeTCPPort()
				}
				return !exists || route.Front != id || route.Validate() != nil
			})
		}
	}
	cfg.Paths = slices.Clone(cfg.Paths)
	reply.ManagementRelay = &cfg
	receipt := r.ManagementRelay
	if receipt == nil || !validManagementReport(cfg, *receipt) {
		return update, nil
	}
	// Keep transitions and key changes durable immediately. Do not rewrite
	// SQLite or an external primary every two seconds for fluctuating RTTs.
	if time.Since(entry.saved.At) < 10*time.Second && !relayStateChanged(entry.saved.Report, *receipt) {
		return update, nil
	}
	saved := managementReceipt{At: time.Now().UTC(), Report: *receipt}
	saved.Report.Routes = slices.Clone(receipt.Routes)
	if err := persist.Save(tx, managementReportKey+id, saved); err != nil {
		return nil, err
	}
	return &managementCacheEntry{assignment: entry.assignment, saved: saved}, nil
}

func (p managementPolicy) viewRoute(db persist.DB, r spec.ManagementRelayRoute) (managementRouteView, error) {
	v := managementRouteView{ManagementRelayRoute: r, SSHUser: r.SSHUser(), Error: "pending"}
	st, err := status(db, r.Front)
	if err != nil {
		return v, err
	}
	receipt, current, err := currentManagementReceipt(db, r.Front)
	if err != nil {
		return v, err
	}
	v.Updated = receipt.At
	for _, row := range receipt.Report.Routes {
		if row.ID != r.ID {
			continue
		}
		v.Ready = row.Ready
		v.LatencyMS = row.LatencyMS
		v.Accepted = row.Accepted
		v.Attempts = row.Attempts
		v.Connections = row.Connections
		v.Error = row.Error
		if v.Error == "" && !v.Ready {
			v.Error = "pending"
		}
		if key, err := managementrelay.Authorize(r, row.PublicKey); err == nil {
			v.PublicKey = row.PublicKey
			v.AuthorizedKey = key.AuthorizedKey
		}
		break
	}
	if receipt.Report.Error != "" && !v.Ready {
		v.Error = receipt.Report.Error
	}
	if key, err := managementNodeKey(db, r.Front); err != nil || key == "" || key != p.Grants[r.Front] {
		v.Ready = false
		v.Error = "identity"
	} else if !st.Online || st.Diverged {
		v.Ready = false
		v.Error = "offline"
	} else if !slices.Contains(st.Drivers, spec.ManagementRelayFrontFeature) || r.TCP() && !relayTCPFront(st.Drivers) {
		v.Ready = false
		v.Error = "disabled"
	} else if !current {
		v.Ready = false
		v.Error = "pending"
	}
	if !current || slices.Contains([]string{"identity", "disabled", "offline", "host_changed", "invalid", "key"}, v.Error) {
		v.PublicKey = ""
		v.AuthorizedKey = ""
	}
	return v, nil
}

func (s *Server) managementView() (managementView, error) {
	db := s.db
	v := managementView{TCPPort: s.nodeTCPPort(), Routes: []managementRouteView{}, Paths: []managementPathView{}, Fronts: []managementFront{}}
	p, err := managementPolicies(db)
	if err != nil {
		return v, err
	}
	cur, err := current(db)
	if err != nil {
		return v, err
	}
	v.Review = packageHash([]any{cur.Revision, p})
	for _, old := range p.Cleanup {
		v.Cleanup = append(v.Cleanup, managementRouteView{ManagementRelayRoute: old.Route, SSHUser: old.Route.SSHUser()})
	}
	statuses, err := stateNodes(db, cur.Catalog.Nodes)
	if err != nil {
		return v, err
	}
	for _, st := range statuses {
		v.Fronts = append(v.Fronts, managementFront{ID: st.ID, TCP: relayTCPFront(st.Drivers), Online: st.Online && !st.Diverged, Enabled: slices.Contains(st.Drivers, spec.ManagementRelayFrontFeature)})
		route, ok := p.Paths[st.ID]
		if !ok {
			continue
		}
		snapshot, current, err := currentManagementReceipt(db, st.ID)
		if err != nil {
			return v, err
		}
		path := managementPathView{managementPath: route, Active: snapshot.Report.Active, LatencyMS: snapshot.Report.LatencyMS, Error: snapshot.Report.Error, Updated: snapshot.At}
		if !st.Online || st.Diverged {
			path.Active = ""
			path.Error = "offline"
		} else if !current {
			path.Active = ""
			path.Error = "pending"
		}
		v.Paths = append(v.Paths, path)
	}
	for _, r := range p.Routes {
		row, err := p.viewRoute(db, r)
		if err != nil {
			return v, err
		}
		if row.Ready && r.TCP() && v.TCPPort == 0 {
			row.Ready = false
			row.Error = "controller"
		}
		v.Routes = append(v.Routes, row)
	}
	return v, nil
}

type relayInstallPlan struct {
	Endpoint        string
	Review          string
	HostFingerprint string
	Prepare         []string
}

// The deployment worker can only obtain an immutable, account-scoped script
// after a front has produced the dedicated key on an authenticated heartbeat.
func (s *Server) relayInstallPlan(tx *sql.Tx, node string) (*relayInstallPlan, error) {
	p, err := managementPolicies(tx)
	if err != nil {
		return nil, err
	}
	path, ok := p.Paths[node]
	if !ok || path.Primary == "" {
		return nil, nil
	}
	result := &relayInstallPlan{}
	var first, available string
	scope := []any{path}
	for _, id := range []string{path.Primary, path.Backup} {
		if id == "" {
			continue
		}
		r, ok := p.route(id)
		if !ok || r.Node != node || r.Validate() != nil {
			return nil, problem(409, "管理中继选择无效，请重新核对")
		}
		if r.TCP() && s.nodeTCPPort() == 0 {
			return nil, problem(409, "请先在节点管理通道开启控制器 TCP 监听")
		}
		row, err := p.viewRoute(tx, r)
		if err != nil {
			return nil, err
		}
		if row.Error == "identity" || row.Error == "host_changed" {
			return nil, problem(409, "前置身份或 SSH 主机指纹已改变，请重新核对授权")
		}
		scope = append(scope, r, p.Grants[r.Front], row.PublicKey)
		if first == "" {
			first = r.Endpoint
		}
		if (row.Ready || r.Mode == "reverse_ssh") && available == "" {
			available = r.Endpoint
		}
		if r.Mode == "reverse_ssh" {
			auth, err := managementrelay.Authorize(r, row.PublicKey)
			if err != nil {
				return nil, problem(409, "前置尚未上报反向中继专用公钥，请等待前置上线并核对本机授权")
			}
			if result.HostFingerprint != "" && result.HostFingerprint != r.HostFingerprint {
				return nil, problem(409, "主备中继的 IX 主机指纹不一致")
			}
			result.HostFingerprint = r.HostFingerprint
			result.Prepare = append(result.Prepare, auth.Prepare)
		}
	}
	if available == "" && len(result.Prepare) == 0 {
		return nil, problem(409, "管理中继尚未就绪，请先检查前置与控制器的连通性")
	}
	result.Endpoint = first
	if available != "" {
		result.Endpoint = available
	}
	result.Review = packageHash(scope)
	return result, nil
}

func (s *Server) relayInstallReady(tx *sql.Tx, node, review string) (bool, error) {
	plan, err := s.relayInstallPlan(tx, node)
	if err != nil {
		return false, err
	}
	if plan == nil || plan.Review != review {
		return false, problem(409, "管理中继授权已改变，请重新预检")
	}
	p, err := managementPolicies(tx)
	if err != nil {
		return false, err
	}
	path := p.Paths[node]
	for _, id := range []string{path.Primary, path.Backup} {
		if id == "" {
			continue
		}
		route, _ := p.route(id)
		row, err := p.viewRoute(tx, route)
		if err != nil {
			return false, err
		}
		if route.Mode == "reverse_ssh" && !row.Ready {
			return false, nil
		}
		if strings.EqualFold(route.Endpoint, plan.Endpoint) && !row.Ready {
			return false, nil
		}
	}
	return true, nil
}

// The new-node wizard needs only the selected paths for this identity. Keep
// source ACLs, SSH host details, keys and unrelated relays out of this view.
type installationRelay struct {
	ID       string `json:"id"`
	Front    string `json:"front"`
	Mode     string `json:"mode"`
	Endpoint string `json:"endpoint"`
	Ready    bool   `json:"ready"`
	Error    string `json:"error,omitempty"`
}

func (s *Server) installationRelays(id string) ([]installationRelay, error) {
	result := []installationRelay{}
	p, err := managementPolicies(s.db)
	if err != nil {
		return nil, err
	}
	path := p.Paths[id]
	for _, routeID := range []string{path.Primary, path.Backup} {
		if routeID == "" {
			continue
		}
		r, ok := p.route(routeID)
		if !ok || r.Node != id || r.Validate() != nil {
			return nil, problem(409, "请重新核对该节点的管理中继授权")
		}
		v, err := p.viewRoute(s.db, r)
		if err != nil {
			return nil, err
		}
		if r.TCP() && s.nodeTCPPort() == 0 {
			v.Ready = false
			v.Error = "controller"
		}
		result = append(result, installationRelay{ID: r.ID, Front: r.Front, Mode: r.Mode, Endpoint: r.Endpoint, Ready: v.Ready, Error: v.Error})
	}
	return result, nil
}
