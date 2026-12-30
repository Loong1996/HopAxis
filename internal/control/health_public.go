package control

import (
	"database/sql"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const publicSettingsKey = "health-probes/public/v1"

type publicSettings struct {
	Version int64 `json:"version"`
	Enabled bool  `json:"enabled"`
	Cache   int   `json:"cache_seconds"`
}
type publicCheckRow struct {
	Service string            `json:"service"`
	Family  int               `json:"family"`
	At      int64             `json:"at"`
	Cached  bool              `json:"cached,omitempty"`
	Result  spec.HealthResult `json:"result"`
}
type publicJob struct {
	Stale    bool             `json:"stale,omitempty"`
	ID       string           `json:"id"`
	Created  int64            `json:"created"`
	Expires  int64            `json:"expires"`
	Complete bool             `json:"complete"`
	Rows     []publicCheckRow `json:"rows"`
}
type publicHistory struct {
	Local   string
	Version int64
	Runs    []publicJob
}
type publicRequest struct {
	CompareDNS bool            `json:"compare_dns,omitempty"`
	Node       string          `json:"node"`
	Action     string          `json:"action"`
	Version    int64           `json:"version"`
	Settings   *publicSettings `json:"settings,omitempty"`
	Services   []string        `json:"services,omitempty"`
	Family     int             `json:"family,omitempty"`
	ID         string          `json:"id,omitempty"`
	Confirm    bool            `json:"confirm,omitempty"`
}
type publicView struct {
	CanCompare bool           `json:"can_compare"`
	Settings   publicSettings `json:"settings"`
	Node       string         `json:"node"`
	Permitted  []string       `json:"permitted"`
	Runs       []publicJob    `json:"runs"`
}

func init() {
	register(module{App: "observe", Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /health-probes/public", s.publicRead)
		s.adminRoute(m, "POST /health-probes/public", s.publicUpdate)
	}})
	healthHandlers["public"] = healthHandler{admit: publicAdmission, result: publicProgress}
}
func publicHistoryKey(node string) string {
	return "health-probes/public/history/" + identity.Hash(node)
}
func publicConfig(db persist.DB) (publicSettings, error) {
	c := publicSettings{Cache: 600}
	e := tgLoad(db, publicSettingsKey, &c)
	return c, e
}
func publicResults(db persist.DB, node string) (publicHistory, error) {
	h := publicHistory{Runs: []publicJob{}}
	e := tgLoad(db, publicHistoryKey(node), &h)
	return h, e
}
func publicAdmission(_ *Server, tx *sql.Tx, _ string, j healthJob, b *healthBook) (bool, error) {
	cfg, e := publicConfig(tx)
	if e != nil {
		return false, e
	}
	return (!j.Task.CompareDNS || b.Manifest.Policy.ReferenceDNS != "") && cfg.Enabled && b.Authority != "" && j.Binding == memberHash([]any{cfg.Version, b.Authority}) && b.Manifest.State == "ready" && slices.Contains(b.Manifest.Policy.Public, j.Task.Endpoint.Target), nil
}
func publicOutcome(r spec.HealthResult) bool {
	if len(r.Region) != 0 && (len(r.Region) != 2 || r.Region[0] < 'A' || r.Region[0] > 'Z' || r.Region[1] < 'A' || r.Region[1] > 'Z') {
		return false
	}
	if r.LatencyMS < 0 || r.LatencyMS > 6000 || r.Bytes != 0 || r.DurationMS != 0 || len(r.Hops) > 0 {
		return false
	}
	switch r.State {
	case "ok":
		return r.HTTP >= 100 && r.HTTP <= 599 && slices.Contains([]string{"public_reachable", "public_available", "public_region", "public_login", "public_unknown"}, r.Code)
	case "failed":
		return r.HTTP == 0 && r.Region == "" && slices.Contains([]string{"timeout", "network", "certificate", "refused"}, r.Code)
	case "unavailable":
		return r.HTTP == 0 && r.Region == "" && slices.Contains([]string{"authorization", "cancelled", "unsupported", "expired", "family", "invalid", "busy", "no_report", "permission"}, r.Code)
	}
	return false
}
func publicProgress(_ *Server, tx *sql.Tx, node string, j healthJob, r spec.HealthResult, _ *healthBook) error {
	h, e := publicResults(tx, node)
	if e != nil {
		return e
	}
	for i := range h.Runs {
		run := &h.Runs[i]
		if run.ID != j.Group || j.Index < 0 || j.Index >= len(run.Rows) {
			continue
		}
		x := &run.Rows[j.Index]
		if x.Result.ID != j.Task.ID || x.Result.State != "queued" || r.ID != j.Task.ID {
			return nil
		}
		if !publicOutcome(r) || r.DNS != "" && (!j.Task.CompareDNS || !slices.Contains([]string{"same", "partial", "different", "unknown", "unsafe"}, r.DNS)) {
			r = spec.HealthResult{ID: r.ID, State: "unavailable", Code: "invalid"}
		}
		x.Result = r
		x.At = time.Now().Unix()
		run.Complete = !slices.ContainsFunc(run.Rows, func(v publicCheckRow) bool { return v.Result.State == "queued" })
		if run.Complete {
			if e := audit(tx, "node:"+node, "public_checks_completed", run.ID); e != nil {
				return e
			}
		}
		return persist.Save(tx, publicHistoryKey(node), h)
	}
	return nil
}
func (s *Server) publicRead(r *http.Request) (any, error) {
	node := r.URL.Query().Get("node")
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, e := current(s.db)
	if e != nil {
		return nil, e
	}
	if _, ok := getNode(cur.Catalog, node); !ok {
		return nil, problem(404, "未找到节点")
	}
	b, e := readHealth(s.db, node)
	if e != nil {
		return nil, e
	}
	cfg, e := publicConfig(s.db)
	if e != nil {
		return nil, e
	}
	history, e := publicResults(s.db, node)
	if e != nil {
		return nil, e
	}
	if b.Authority == "" || history.Local != b.Authority {
		history.Runs = []publicJob{}
	}
	return publicView{CanCompare: b.Manifest.Policy.ReferenceDNS != "", Settings: cfg, Node: node, Permitted: slices.Clone(b.Manifest.Policy.Public), Runs: history.Runs}, nil
}
func (s *Server) stopPublic(tx *sql.Tx, node, group string) error {
	b, e := readHealth(tx, node)
	if e != nil {
		return e
	}
	match := func(j healthJob) bool { return j.Task.Scope == "public" && (group == "" || j.Group == group) }
	var jobs []healthJob
	for _, j := range b.Queue {
		if match(j) {
			jobs = append(jobs, j)
		}
	}
	b.Queue = slices.DeleteFunc(b.Queue, match)
	if b.Active != nil && match(*b.Active) {
		jobs = append(jobs, *b.Active)
		b.Active = nil
	}
	if len(jobs) == 0 {
		return nil
	}
	for _, j := range jobs {
		if e := publicProgress(s, tx, node, j, spec.HealthResult{ID: j.Task.ID, State: "unavailable", Code: "cancelled"}, &b); e != nil {
			return e
		}
	}
	persist.Notify(tx, "task", node)
	return b.save(tx, s, node)
}
func (s *Server) publicUpdate(r *http.Request) (any, error) {
	var cmd publicRequest
	if e := decode(r, &cmd); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result any
	e := s.db.Update(func(tx *sql.Tx) error {
		cfg, e := publicConfig(tx)
		if e != nil {
			return e
		}
		if cmd.CompareDNS && cmd.Action != "run" {
			return problem(422, "请在发起检查时选择 DNS 对照")
		}
		if cfg.Version != cmd.Version {
			return problem(409, "检查配置已更新，请刷新")
		}
		if cmd.Action == "settings" {
			if cmd.Settings == nil || len(cmd.Services) != 0 || cmd.Node != "" || cmd.ID != "" || cmd.Family != 0 || cmd.Settings.Cache < 60 || cmd.Settings.Cache > 86400 || cmd.Settings.Enabled && !cmd.Confirm {
				return problem(422, "请明确检查权限并设置 60–86400 秒的缓存时长")
			}
			next := publicSettings{Version: cfg.Version + 1, Enabled: cmd.Settings.Enabled, Cache: cmd.Settings.Cache}
			var nodes []string
			if e := tgLoad(tx, healthIndexKey, &nodes); e != nil {
				return e
			}
			for _, node := range nodes {
				if e = s.stopPublic(tx, node, ""); e != nil {
					return e
				}
			}
			if e := persist.Save(tx, publicSettingsKey, next); e != nil {
				return e
			}
			result = next
			return audit(tx, "admin", "public_checks_settings", memberHash(next))
		}
		if cmd.Node == "" || cmd.Settings != nil {
			return problem(400, "请核对检查主机")
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		if _, ok := getNode(cur.Catalog, cmd.Node); !ok {
			return problem(404, "未找到节点")
		}
		switch cmd.Action {
		case "stop":
			if cmd.ID == "" || len(cmd.Services) > 0 || cmd.Family != 0 {
				return problem(400, "请选择待停止的检查任务")
			}
			if e = s.stopPublic(tx, cmd.Node, cmd.ID); e != nil {
				return e
			}
			return audit(tx, "admin", "public_checks_stop", cmd.Node+"/"+identity.Hash(cmd.ID))
		case "run":
			if !cfg.Enabled || !cmd.Confirm {
				return problem(403, "需先启用并确认获准的公开服务入口检查")
			}
			if cmd.ID != "" || len(cmd.Services) == 0 || len(cmd.Services) > 12 || !slices.Contains([]int{0, 4, 6}, cmd.Family) {
				return problem(422, "请核对服务和地址族")
			}
			result, e = s.startPublic(tx, cfg, cmd)
			return e
		default:
			return problem(400, "未知公开服务检查操作")
		}
	})
	return result, e
}
func (s *Server) startPublic(tx *sql.Tx, cfg publicSettings, cmd publicRequest) (publicJob, error) {
	now := time.Now().Unix()
	job := publicJob{ID: identity.Random(), Created: now, Expires: now + 168}
	node := cmd.Node
	b, e := readHealth(tx, node)
	if e != nil {
		return job, e
	}
	st, e := status(tx, node)
	if e != nil {
		return job, e
	}
	if !st.Online || st.Diverged || !slices.Contains(st.Drivers, spec.HealthFeature) || b.Authority == "" || b.Manifest.State != "ready" {
		return job, problem(409, "本机许可不可用或节点离线")
	}
	history, e := publicResults(tx, node)
	if e != nil {
		return job, e
	}
	if history.Local != b.Authority {
		history = publicHistory{Local: b.Authority}
	}
	if len(history.Runs) > 0 && now-history.Runs[0].Created < 10 {
		return job, problem(429, "请稍后再发起公开检查")
	}
	if slices.ContainsFunc(b.Queue, func(j healthJob) bool { return j.Task.Scope == "public" }) || b.Active != nil && b.Active.Task.Scope == "public" {
		return job, problem(409, "该主机已有公开检查任务")
	}
	protected, e := s.healthProtected(tx)
	if e != nil {
		return job, e
	}
	if cmd.CompareDNS && (b.Manifest.Policy.ReferenceDNS == "" || slices.Contains(protected, b.Manifest.Policy.ReferenceDNS)) {
		return job, problem(403, "节点未批准独立 DNS 对照来源")
	}
	families := []int{cmd.Family}
	if cmd.Family == 0 {
		families = []int{4, 6}
	}
	var requests []healthJob
	for i, key := range cmd.Services {
		if slices.Contains(cmd.Services[:i], key) || !slices.Contains(spec.HealthPublicIDs(), key) || !slices.Contains(b.Manifest.Policy.Public, key) {
			return job, problem(403, "该公开入口未在本机单独授权")
		}
		for _, family := range families {
			row := publicCheckRow{Service: key, Family: family}
			if history.Version == cfg.Version {
				for _, old := range history.Runs {
					if old.Stale {
						continue
					}
					prev := slices.IndexFunc(old.Rows, func(v publicCheckRow) bool {
						return (v.Result.DNS != "") == cmd.CompareDNS && v.Service == key && v.Family == family && v.At <= now && now-v.At < int64(cfg.Cache) && v.Result.State == "ok"
					})
					if prev >= 0 {
						row = old.Rows[prev]
						row.Cached = true
						break
					}
				}
			}
			if !row.Cached {
				task := spec.HealthTask{ID: identity.Random(), Scope: "public", CompareDNS: cmd.CompareDNS, Policy: b.Manifest.Fingerprint(), Family: family, Endpoint: spec.HealthEndpoint{Kind: "public", Target: key}, Protected: protected, TimeoutMS: 4800, Expires: job.Expires}
				row.Result = spec.HealthResult{ID: task.ID, State: "queued"}
				requests = append(requests, healthJob{Task: task, Group: job.ID, Index: len(job.Rows), Binding: memberHash([]any{cfg.Version, b.Authority})})
			}
			job.Rows = append(job.Rows, row)
		}
	}
	job.Complete = len(requests) == 0
	if !job.Complete {
		if e = healthEnqueue(tx, s, map[string][]healthJob{node: requests}); e != nil {
			return job, e
		}
	}
	history.Runs = append([]publicJob{job}, history.Runs...)
	if history.Version != cfg.Version {
		for i := 1; i < len(history.Runs); i++ {
			// Older settings cannot seed the next run's cache.
			history.Runs[i].Stale = true
		}
	}
	history.Version = cfg.Version
	if len(history.Runs) > 8 {
		history.Runs = history.Runs[:8]
	}
	if e = persist.Save(tx, publicHistoryKey(node), history); e != nil {
		return job, e
	}
	return job, audit(tx, "admin", "public_checks_run", node+"/"+job.ID+"/"+memberHash(cmd.Services))
}
