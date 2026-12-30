package control

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/url"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type healthRuntime struct {
	// A timing hint only. Changes always invalidate rather than publishing
	// an authorization before the transaction has committed.
	next    map[string]int64
	running map[string]bool
}

type healthCheckSpec struct {
	Managed    string              `json:"managed,omitempty"`
	ID         string              `json:"id,omitempty"`
	Alias      string              `json:"alias"`
	Endpoint   spec.HealthEndpoint `json:"endpoint"`
	Interval   int                 `json:"interval"`
	TimeoutMS  int                 `json:"timeout_ms"`
	Expected   int                 `json:"expected,omitempty"`
	Failures   int                 `json:"failures"`
	Recoveries int                 `json:"recoveries"`
}
type healthSample struct {
	EventID    string `json:"event_id"`
	At         int64  `json:"at"`
	State      string `json:"state"`
	Code       string `json:"code"`
	HTTP       int    `json:"http,omitempty"`
	LatencyMS  int64  `json:"latency_ms"`
	Manual     bool   `json:"manual,omitempty"`
	Transition string `json:"transition,omitempty"`
}
type healthCheck struct {
	healthCheckSpec
	Config              string         `json:"config"`
	Enabled             bool           `json:"enabled"`
	Alert               bool           `json:"alert"`
	ConsecutiveFailures int            `json:"consecutive_failures"`
	ConsecutiveOK       int            `json:"consecutive_ok"`
	Next                int64          `json:"next"`
	Requested           bool           `json:"requested,omitempty"`
	LastRequest         int64          `json:"last_request,omitempty"`
	History             []healthSample `json:"history"`
}
type healthJob struct {
	Task                           spec.HealthTask
	Group, Check, Account, Binding string
	Index                          int
	Manual                         bool
	Issued                         int64
}
type healthBook struct {
	ManagedAfter int64
	Authority    string
	StationAt    int64
	Version      int64
	Manifest     spec.HealthManifest
	Checks       []healthCheck
	Active       *healthJob
	Queue        []healthJob
}

const healthNever int64 = 1 << 62
const healthIndexKey = "health-probes/devices/v1"

func healthKey(node string) string { return "health-probes/device/" + identity.Hash(node) }
func readHealth(db persist.DB, node string) (healthBook, error) {
	var b healthBook
	e := persist.Load(db, healthKey(node), &b)
	if errors.Is(e, sql.ErrNoRows) {
		return healthBook{}, nil
	}
	return b, e
}

func (h *healthRuntime) set(node string, at int64) {
	if h.next == nil {
		h.next = map[string]int64{}
	}
	h.next[node] = at
}
func (h *healthRuntime) memo(node string, at int64, running bool) {
	h.set(node, at)
	if h.running == nil {
		h.running = map[string]bool{}
	}
	h.running[node] = running
}
func (b *healthBook) save(tx *sql.Tx, s *Server, node string) error {
	s.health.set(node, 0)
	return persist.Save(tx, healthKey(node), b)
}
func (b *healthBook) find(id string) *healthCheck {
	for i := range b.Checks {
		if b.Checks[i].ID == id {
			return &b.Checks[i]
		}
	}
	return nil
}
func (b *healthBook) due() int64 {
	if b.Active != nil {
		return b.Active.Task.Expires
	}
	if len(b.Queue) > 0 {
		return 0
	}
	next := healthNever
	for _, c := range b.Checks {
		if c.Enabled {
			when := c.Next
			if c.Managed != "" {
				when = max(when, b.ManagedAfter)
			}
			next = min(next, when)
		}
	}
	return next
}
func (c *healthCheckSpec) valid() bool {
	web := c.Endpoint.Kind == "http" || c.Endpoint.Kind == "https"
	return (c.Managed == "" || c.Endpoint.Kind == "https" && c.Interval >= 60) && c.Endpoint.Validate() == nil && selfName(c.Alias) && c.Interval >= 10 && c.Interval <= 86400 && c.TimeoutMS >= 200 && c.TimeoutMS <= 10000 && c.TimeoutMS < c.Interval*1000 && c.Failures >= 1 && c.Failures <= 20 && c.Recoveries >= 1 && c.Recoveries <= 20 &&
		(web && c.Expected >= 100 && c.Expected <= 599 || !web && c.Expected == 0)
}
func healthManifestValid(m spec.HealthManifest) bool {
	if m.State == "ready" {
		return m.Policy.Validate() == nil
	}
	return (m.State == "invalid" || m.State == "disabled") && m.Fingerprint() == (spec.HealthManifest{State: m.State}).Fingerprint()
}
func (b *healthBook) permits(c healthCheckSpec) bool {
	return b.Manifest.State == "ready" && c.valid() && b.Manifest.Policy.PermitsService(c.Managed, c.Endpoint)
}
func (c *healthCheck) invalidate(node string) {
	c.Config = memberHash([]any{node, c.healthCheckSpec, identity.Random()})
	c.History = []healthSample{}
	c.ConsecutiveFailures, c.ConsecutiveOK = 0, 0
	c.Requested, c.Alert = false, false
	c.Next = time.Now().Unix()
}
func (c *healthCheck) record(at int64, job healthJob, r spec.HealthResult) {
	sample := healthSample{EventID: job.Task.ID, At: at, State: r.State, Code: r.Code, LatencyMS: r.LatencyMS, HTTP: r.HTTP, Manual: job.Manual}
	if !job.Manual {
		switch r.State {
		case "ok":
			c.ConsecutiveFailures = 0
			c.ConsecutiveOK = min(100000, c.ConsecutiveOK+1)
			if c.Alert && c.ConsecutiveOK >= c.Recoveries {
				c.Alert = false
				sample.Transition = "recovered"
			}
		case "failed":
			c.ConsecutiveOK = 0
			c.ConsecutiveFailures = min(100000, c.ConsecutiveFailures+1)
			if !c.Alert && c.ConsecutiveFailures >= c.Failures {
				c.Alert = true
				sample.Transition = "alert"
			}
		default:
			c.ConsecutiveOK, c.ConsecutiveFailures = 0, 0
		}
	}
	if sample.State == "unavailable" && sample.Code == "no_report" {
		sample.LatencyMS = 0
	}
	c.History = append(c.History, sample)
	if len(c.History) > 120 {
		c.History = c.History[len(c.History)-120:]
	}
	c.Next = at + int64(c.Interval)
}

var healthReason = map[string]string{
	"reachable": "可达", "refused": "目标拒绝连接", "timeout": "连接超时", "permission": "本机缺少权限",
	"certificate": "证书验证失败", "status": "HTTP 状态码不符合预期", "cancelled": "任务取消",
	"authorization": "检测授权已变更或未通过", "unsupported": "本机能力不支持", "no_report": "未收到节点报告",
	"network": "网络连接失败", "invalid": "节点报告无效", "family": "该地址族不可用", "paused": "已暂停",
	"offline": "节点离线", "busy": "节点正在处理其他任务", "disabled": "本机未授权", "expired": "任务已过期",
}

func nodeProbeEvents(db persist.DB, node string, since int64) ([]nodeProbeEvent, error) {
	b, e := readHealth(db, node)
	if e != nil {
		return nil, e
	}
	out := []nodeProbeEvent{}
	for _, c := range b.Checks {
		sample := nodeProbeEvent{ID: c.ID, Node: node, Config: c.Config, Kind: c.Endpoint.Kind, Alias: c.Alias}
		if !c.Enabled || !b.permits(c.healthCheckSpec) {
			sample.At = c.Next
			sample.State, sample.Message = "paused", healthReason["paused"]
			if c.Enabled {
				sample.State, sample.Message = "unavailable", healthReason["authorization"]
			}
			sample.EventID = memberHash([]any{c.ID, c.Config, sample.State})
			if sample.At >= since {
				out = append(out, sample)
			}
			continue
		}
		for _, item := range c.History {
			if item.Manual || item.At < since {
				continue
			}
			sample.EventID, sample.At, sample.State, sample.Message, sample.LatencyMS, sample.Transition = item.EventID, item.At, item.State, healthReason[item.Code], item.LatencyMS, item.Transition
			out = append(out, sample)
		}
	}
	slices.SortStableFunc(out, func(a, b nodeProbeEvent) int {
		if a.At < b.At {
			return -1
		}
		if a.At > b.At {
			return 1
		}
		return 0
	})
	return out, nil
}

func (s *Server) healthProtected(db persist.DB) ([]string, error) {
	cur, e := current(db)
	if e != nil {
		return nil, e
	}
	return s.selfManagementHosts(db, cur.Catalog, nil)
}
func healthEndpointProtected(ep spec.HealthEndpoint, protected []string) bool {
	if slices.Contains(protected, ep.Host()) {
		return true
	}
	if ep.Kind == "https" || ep.Kind == "http" {
		u, e := url.Parse(ep.Target)
		if e != nil || spec.SelfHostProtected(protected, u.Hostname()) {
			return true
		}
	}
	if host, _, err := net.SplitHostPort(ep.Target); err == nil && slices.Contains(protected, host) {
		return true
	}
	return false
}
func healthRemember(tx *sql.Tx, node string, active bool) error {
	var nodes []string
	if e := persist.Load(tx, healthIndexKey, &nodes); e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if slices.Contains(nodes, node) == active {
		return nil
	}
	if active {
		if len(nodes) >= 4096 {
			return problem(409, "独立检测主机名额已满")
		}
		nodes = append(nodes, node)
	} else {
		nodes = slices.DeleteFunc(nodes, func(id string) bool { return id == node })
	}
	return persist.Save(tx, healthIndexKey, nodes)
}
func init() {
	healthProbeEvents = nodeProbeEvents
	register(module{App: "observe", Run: runHealthSchedule, Routes: (*Server).healthRoutes})
}
func runHealthSchedule(ctx context.Context, s *Server) {
	s.mu.Lock()
	var nodes []string
	if persist.Load(s.db, healthIndexKey, &nodes) == nil {
		for _, node := range nodes {
			s.health.set(node, 0)
		}
	}
	s.mu.Unlock()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			s.healthTick(now.Unix())
		}
	}
}
