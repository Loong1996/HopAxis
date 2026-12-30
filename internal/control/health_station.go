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

const stationAccessKey = "network-tests/grants/v1"

type stationGrant struct {
	// Domains map a hash of one local station permit to a reviewed exact
	// name. The Node receives only the already pinned literal IP.
	Domains  map[string]string `json:"domains,omitempty"`
	Alias    string            `json:"alias"`
	Accounts []string          `json:"accounts"`
	Targets  []string          `json:"targets"`
	Clients  []stationClient   `json:"clients,omitempty"`
}
type stationClient struct {
	Account string `json:"account"`
	Permit  string `json:"permit"`
}
type stationApproval struct {
	Grant             stationGrant
	Local, Generation string
}
type stationAccess struct {
	Enabled bool
	Version int64
	Nodes   map[string]stationApproval
}
type stationOperation struct {
	Action  string        `json:"action"`
	Version int64         `json:"version"`
	Node    string        `json:"node,omitempty"`
	Local   string        `json:"local,omitempty"`
	Grant   *stationGrant `json:"grant,omitempty"`
	Enabled *bool         `json:"enabled,omitempty"`
}

func init() {
	register(module{App: "observe", Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /health-probes/access", s.stationRead)
		s.adminRoute(m, "POST /health-probes/access", s.stationApply)
	}})
}
func stationPolicy(db persist.DB) (stationAccess, error) {
	var access stationAccess
	e := tgLoad(db, stationAccessKey, &access)
	if access.Nodes == nil {
		access.Nodes = map[string]stationApproval{}
	}
	return access, e
}
func (s *Server) stationRead(r *http.Request) (any, error) {
	node := r.URL.Query().Get("node")
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, e := current(s.db)
	if e != nil {
		return nil, e
	}
	if _, ok := getNode(cur.Catalog, node); !ok {
		return nil, problem(404, "检测主机不存在")
	}
	access, e := stationPolicy(s.db)
	if e != nil {
		return nil, e
	}
	b, e := readHealth(s.db, node)
	if e != nil {
		return nil, e
	}
	type account struct {
		ID    string `json:"id"`
		Email string `json:"email"`
	}
	accounts := []account{}
	if s.appEnabled("commerce") {
		rows, e := s.db.Query("SELECT id,email,enabled,invite,sponsor,cents,created FROM commerce_accounts ORDER BY rowid DESC")
		if e != nil {
			return nil, e
		}
		for rows.Next() {
			var a account
			var enabled bool
			var unused any
			if e := rows.Scan(&a.ID, &a.Email, &enabled, &unused, &unused, &unused, &unused); e != nil {
				rows.Close()
				return nil, e
			}
			if enabled {
				accounts = append(accounts, a)
			}
		}
		rows.Close()
		if e := rows.Err(); e != nil {
			return nil, e
		}
	}
	grant, exists := access.Nodes[node]
	targets := []any{}
	clients := []any{}
	for _, t := range b.Manifest.Policy.Stations {
		targets = append(targets, map[string]any{"id": memberHash(t), "target": t})
	}
	for _, p := range b.Manifest.Policy.Iperf {
		clients = append(clients, map[string]any{"id": memberHash(p), "permit": p})
	}
	return map[string]any{"version": access.Version, "enabled": access.Enabled, "node": node, "accounts": accounts, "grant": grant.Grant, "granted": exists, "local": b.Authority, "current": exists && b.Authority != "" && grant.Local == b.Authority, "targets": targets, "clients": clients}, nil
}
func (s *Server) stationApprove(tx *sql.Tx, node, local string, g stationGrant) (stationApproval, error) {
	deny := problem(422, "请核对主机别名、授权账户和本机允许的单个目标")
	if !s.appEnabled("commerce") || !selfName(g.Alias) || len(g.Accounts) < 1 || len(g.Accounts) > 256 || len(g.Targets) > 16 || len(g.Clients) > 8 || len(g.Targets)+len(g.Clients) == 0 {
		return stationApproval{}, deny
	}
	st, e := status(tx, node)
	if e != nil {
		return stationApproval{}, e
	}
	b, e := readHealth(tx, node)
	if e != nil {
		return stationApproval{}, e
	}
	if !st.Online || st.Diverged || !slices.Contains(st.Drivers, spec.HealthFeature) || b.Manifest.State != "ready" || local == "" || b.Authority != local {
		return stationApproval{}, problem(409, "本机许可已更新或检测主机未就绪，请刷新")
	}
	hosts, e := s.healthProtected(tx)
	if e != nil {
		return stationApproval{}, e
	}
	for i, id := range g.Accounts {
		var enabled bool
		var sponsor sql.NullString
		if id == "" || slices.Contains(g.Accounts[:i], id) || tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", id).Scan(&enabled, &sponsor) != nil || !enabled {
			return stationApproval{}, deny
		}
	}
	for i, t := range g.Targets {
		if slices.Contains(g.Targets[:i], t) || !slices.ContainsFunc(b.Manifest.Policy.Stations, func(v spec.HealthStation) bool {
			return memberHash(v) == t && v.Validate() == nil && !slices.Contains(hosts, v.Address)
		}) {
			return stationApproval{}, deny
		}
	}
	names := map[string]bool{}
	for target, name := range g.Domains {
		canonical, err := spec.SelfDomain(name)
		if err != nil || canonical != name || names[name] || !slices.Contains(g.Targets, target) || spec.SelfHostProtected(hosts, name) {
			return stationApproval{}, problem(422, "请为已勾选的目标填写唯一、完整的小写自管域名")
		}
		names[name] = true
	}
	for i, c := range g.Clients {
		if !slices.Contains(g.Accounts, c.Account) || slices.ContainsFunc(g.Clients[:i], func(v stationClient) bool { return v.Permit == c.Permit }) ||
			!b.Manifest.Iperf || !slices.ContainsFunc(b.Manifest.Policy.Iperf, func(v spec.HealthIperf) bool {
			return memberHash(v) == c.Permit && v.Validate() == nil && !slices.Contains(hosts, v.Client)
		}) {
			return stationApproval{}, deny
		}
	}
	for _, id := range g.Accounts {
		if len(g.Targets) == 0 && !slices.ContainsFunc(g.Clients, func(c stationClient) bool { return c.Account == id }) {
			return stationApproval{}, deny
		}
	}
	return stationApproval{Grant: g, Local: local, Generation: identity.Random()}, nil
}

func (s *Server) stationApply(r *http.Request) (any, error) {
	var in stationOperation
	if e := decode(r, &in); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var version int64
	err := s.db.Update(func(tx *sql.Tx) error {
		access, e := stationPolicy(tx)
		if e != nil {
			return e
		}
		if access.Version != in.Version {
			return problem(409, "网络测试配置已变化，请刷新")
		}
		affected := []string{}
		switch in.Action {
		case "switch":
			if in.Enabled == nil || in.Grant != nil || in.Node != "" || in.Local != "" {
				return problem(400, "请明确设置测试台总开关")
			}
			if access.Enabled == *in.Enabled {
				return problem(409, "总开关没有变化")
			}
			access.Enabled = *in.Enabled
			if !access.Enabled {
				for node := range access.Nodes {
					affected = append(affected, node)
				}
			}
		case "save", "remove":
			if in.Node == "" || in.Enabled != nil {
				return problem(400, "请选择检测主机")
			}
			if in.Action == "remove" {
				if in.Grant != nil || access.Nodes[in.Node].Generation == "" {
					return problem(404, "未找到主机授权")
				}
				delete(access.Nodes, in.Node)
			} else {
				if in.Grant == nil || len(access.Nodes) >= 256 && access.Nodes[in.Node].Generation == "" {
					return problem(422, "请核对授权，最多允许 256 台独立检测主机")
				}
				cur, e := current(tx)
				if e != nil {
					return e
				}
				if _, ok := getNode(cur.Catalog, in.Node); !ok {
					return problem(404, "未找到节点")
				}
				for node, v := range access.Nodes {
					if node != in.Node && v.Grant.Alias == in.Grant.Alias {
						return problem(409, "客户主机别名不能重复")
					}
				}
				item, e := s.stationApprove(tx, in.Node, in.Local, *in.Grant)
				if e != nil {
					return e
				}
				access.Nodes[in.Node] = item
			}
			affected = append(affected, in.Node)
		default:
			return problem(400, "未知网络测试操作")
		}
		access.Version++
		version = access.Version
		if e := persist.Save(tx, stationAccessKey, access); e != nil {
			return e
		}
		for _, node := range affected {
			if e := s.cancelStationJobs(tx, node, "", "authorization"); e != nil {
				return e
			}
		}
		return audit(tx, "admin", "station_"+in.Action, in.Node+"/"+memberHash(in))
	})
	return map[string]any{"version": version}, err
}
func (s *Server) cancelStationJobs(tx *sql.Tx, node, id, cause string) error {
	b, e := readHealth(tx, node)
	if e != nil {
		return e
	}
	matches := func(j healthJob) bool {
		return (j.Task.Scope == "station" || j.Task.Scope == "iperf3") && (id == "" || id == j.Task.ID)
	}
	var ended []healthJob
	if b.Active != nil && matches(*b.Active) {
		ended = append(ended, *b.Active)
		b.Active = nil
	}
	for _, j := range b.Queue {
		if matches(j) {
			ended = append(ended, j)
		}
	}
	if len(ended) == 0 {
		return nil
	}
	b.Queue = slices.DeleteFunc(b.Queue, matches)
	for _, j := range ended {
		if e = s.healthComplete(tx, node, &b, j, spec.HealthResult{ID: j.Task.ID, State: "unavailable", Code: cause}, time.Now().Unix()); e != nil {
			return e
		}
	}
	persist.Notify(tx, "task", node)
	return b.save(tx, s, node)
}

func stationEligible(tx *sql.Tx, cur snapshot, account string) (bool, error) {
	yes, e := customerAccessEnabled(tx, account)
	if !yes || e != nil {
		return false, e
	}
	rec, e := selfLoad(tx, account)
	if e != nil || rec.Pending != nil {
		return false, e
	}
	valid := func(src selfSource) bool { return src.Grant.AllowLookingGlass && src.usable(cur.Catalog) }
	if valid(rec.source(manualSelfSource)) {
		return true, nil
	}
	for _, src := range rec.Sources {
		if valid(src) {
			return true, nil
		}
	}
	return false, nil
}
