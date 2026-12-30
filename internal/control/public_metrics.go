package control

import (
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/dashboard"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const metricsSettings = "statusboard/metrics-v1"
const metricsOutput = "statusboard/anonymous-v1"

var metricsPath = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{2,47}$`)
var publicFields = []string{"cpu", "memory", "disk", "receive", "send", "traffic", "latency", "success", "failure"}

type metricsMember struct {
	Node   string   `json:"node"`
	Alias  string   `json:"alias"`
	Fields []string `json:"fields"`
	Hours  int      `json:"hours"`
}
type metricsConfig struct {
	Version uint64          `json:"version"`
	Enabled bool            `json:"enabled"`
	Path    string          `json:"path"`
	Members []metricsMember `json:"members"`
}
type metricsInput struct {
	metricsConfig
	Confirm  bool  `json:"confirm"`
	Revision int64 `json:"revision"`
}

// This is a one-way projection. Public handlers never read the admin config,
// original probe results, node inventories, assignments or monitoring logs.
type publicMetricPoint struct {
	At     int64              `json:"at"`
	Online bool               `json:"online"`
	Values map[string]float64 `json:"values"`
}
type publicMetricHost struct {
	Alias  string              `json:"alias"`
	Hours  int                 `json:"hours"`
	Fields []string            `json:"fields"`
	Step   int64               `json:"step"`
	Points []publicMetricPoint `json:"points"`
}
type publicMetrics struct {
	At    int64              `json:"at"`
	Hosts []publicMetricHost `json:"hosts"`
}
type publishedMetrics struct {
	PathDigest string
	Data       publicMetrics
}

func metricsLoad(db persist.DB) (metricsConfig, error) {
	var c metricsConfig
	err := tgLoad(db, metricsSettings, &c)
	return c, err
}
func (c metricsConfig) validate(db persist.DB, cur snapshot) error {
	if !metricsPath.MatchString(c.Path) && !customMetricsPath(c.Path) || len(c.Members) == 0 || len(c.Members) > 20 {
		return problem(422, "请填写 3–48 位标识或自定义绝对路径，选择 1–20 台主机")
	}
	seen := map[string]bool{}
	names := map[string]bool{}
	internal := map[string]bool{}
	for _, n := range cur.Catalog.Nodes {
		internal[strings.ToLower(n.ID)] = true
		internal[strings.ToLower(n.Name)] = true
	}
	for _, m := range c.Members {
		if !validBoardAlias(m.Alias) || internal[strings.ToLower(m.Alias)] || names[strings.ToLower(m.Alias)] || seen[m.Node] {
			return problem(422, "请使用不同于内部标识、名称和地址的独立别名，不得重复主机")
		}
		if _, ok := getNode(cur.Catalog, m.Node); !ok {
			return problem(422, "主机已不在目录")
		}
		st, e := status(db, m.Node)
		if e != nil {
			return e
		}
		if !st.Enrolled {
			return problem(422, "请先登记待发布的主机")
		}
		names[strings.ToLower(m.Alias)], seen[m.Node] = true, true
		if !slices.Contains([]int{1, 6, 24, 72, 168, 720}, m.Hours) || len(m.Fields) == 0 || len(m.Fields) > len(publicFields) {
			return problem(422, "请逐台选择公开字段和时间范围")
		}
		for i, k := range m.Fields {
			if !slices.Contains(publicFields, k) || slices.Contains(m.Fields[:i], k) {
				return problem(422, "不允许发布该字段或选择了重复字段")
			}
		}
	}
	return nil
}
func publicSample(m metricsMember, st spec.NodeStatus, volume *logicalBytes, events []nodeProbeEvent, now time.Time) publicMetricPoint {
	p := publicMetricPoint{At: now.Unix(), Online: st.Online && st.Enrolled, Values: map[string]float64{}}
	if !p.Online {
		return p
	}
	put := func(key string, value float64) {
		if slices.Contains(m.Fields, key) {
			p.Values[key] = value
		}
	}
	if v := st.Resources; v != nil && v.SampledAt.After(now.Add(-120*time.Second)) && !v.SampledAt.After(now.Add(10*time.Second)) {
		for k, n := range map[string]*float64{"cpu": v.CPU, "memory": v.Memory, "disk": v.Disk} {
			if n != nil && *n >= 0 && *n <= 100 {
				put(k, *n)
			}
		}
		put("receive", float64(st.RXRate))
		put("send", float64(st.TXRate))
	}
	if volume != nil && !volume.Missing && st.MeterError == "" {
		put("traffic", float64(volume.Total))
	}
	var ok, total, count int
	var sum float64
	for _, v := range events {
		if v.Node != m.Node || v.At <= p.At-60 || v.At > p.At || (v.State != "ok" && v.State != "failed") {
			continue
		}
		total++
		if v.State == "ok" {
			ok++
			if v.LatencyMS >= 0 {
				count++
				sum += float64(v.LatencyMS)
			}
		}
	}
	if total > 0 {
		put("success", float64(ok)*100/float64(total))
		put("failure", float64(total-ok)*100/float64(total))
	}
	if count > 0 {
		put("latency", sum/float64(count))
	}
	return p
}
func appendMetric(row *publicMetricHost, p publicMetricPoint) {
	cut := p.At - int64(row.Hours)*3600
	pts := row.Points
	for len(pts) > 0 && pts[0].At < cut {
		pts = pts[1:]
	}
	if len(pts) > 0 {
		last := pts[len(pts)-1]
		if p.At < last.At {
			return
		}
		if p.At/row.Step == last.At/row.Step && last.Online == p.Online {
			pts = pts[:len(pts)-1]
		}
	}
	row.Points = append(pts, p)
	if len(row.Points) > 480 {
		row.Points = row.Points[len(row.Points)-480:]
	}
}
func (s *Server) publishMetrics(tx *sql.Tx, st spec.State, now time.Time, reset bool) error {
	c, e := metricsLoad(tx)
	if e != nil || !c.Enabled {
		return e
	}
	var pub publishedMetrics
	if !reset {
		if e = loadBoard(tx, metricsOutput, &pub); e != nil {
			return e
		}
	}
	if pub.Data.At > now.Unix() && pub.Data.At-now.Unix() < 120 {
		return nil
	}
	byID := map[string]spec.NodeStatus{}
	for _, n := range st.Nodes {
		byID[n.ID] = n
	}
	totals := map[string]*logicalBytes{}
	today := now.UTC().Format(time.DateOnly)
	for _, v := range st.Usage {
		if v.Role != "host" || v.Day != today || v.ServiceID != "" {
			continue
		}
		if totals[v.NodeID] == nil {
			totals[v.NodeID] = &logicalBytes{}
		}
		totals[v.NodeID].add(v.RX, v.TX, v.Incomplete)
	}
	var out = publishedMetrics{PathDigest: identity.Hash(c.Path), Data: publicMetrics{At: now.Unix()}}
	for i, m := range c.Members {
		row := publicMetricHost{Alias: m.Alias, Hours: m.Hours, Fields: m.Fields, Step: max(60, (int64(m.Hours)*60+239)/240*60)}
		if i < len(pub.Data.Hosts) && pub.PathDigest == out.PathDigest {
			old := pub.Data.Hosts[i]
			if m.Alias == old.Alias && old.Hours == m.Hours && slices.Equal(old.Fields, m.Fields) {
				row.Points = old.Points
			}
		}
		var samples []nodeProbeEvent
		if healthProbeEvents != nil && s.appEnabled("observe") && slices.ContainsFunc(m.Fields, func(k string) bool { return k == "latency" || k == "success" || k == "failure" }) {
			samples, e = healthProbeEvents(tx, m.Node, now.Unix()-60)
			if e != nil {
				return e
			}
		}
		appendMetric(&row, publicSample(m, byID[m.Node], totals[m.Node], samples, now))
		out.Data.Hosts = append(out.Data.Hosts, row)
	}
	return persist.Save(tx, metricsOutput, out)
}
func pruneMetrics(tx *sql.Tx, removed []string) error {
	if len(removed) == 0 {
		return nil
	}
	c, e := metricsLoad(tx)
	if e != nil {
		return e
	}
	before := len(c.Members)
	c.Members = slices.DeleteFunc(c.Members, func(m metricsMember) bool { return slices.Contains(removed, m.Node) })
	if len(c.Members) == before {
		return nil
	}
	c.Version++
	c.Enabled = len(c.Members) > 0
	if e := persist.Save(tx, metricsSettings, c); e != nil {
		return e
	}
	return persist.Save(tx, metricsOutput, publishedMetrics{})
}
func (s *Server) configureMetrics(cmd metricsInput) error {
	if !cmd.Confirm {
		return problem(422, "请核对公开范围")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		old, e := metricsLoad(tx)
		if e != nil {
			return e
		}
		v := cmd.metricsConfig
		if v.Enabled {
			if v.Version != old.Version || cmd.Revision != cur.Revision {
				return problem(409, "主机或发布范围已改变，请刷新确认")
			}
			if e = v.validate(tx, cur); e != nil {
				return e
			}
		} else {
			v = metricsConfig{}
		}
		v.Version = old.Version + 1
		if e = persist.Save(tx, metricsSettings, v); e != nil {
			return e
		}
		if v.Enabled {
			n, e := stateNodes(tx, cur.Catalog.Nodes)
			if e != nil {
				return e
			}
			u, e := stateUsageDay(tx, time.Now().UTC().Format(time.DateOnly))
			if e != nil {
				return e
			}
			if e = s.publishMetrics(tx, spec.State{Nodes: n, Usage: u}, time.Now(), true); e != nil {
				return e
			}
		} else if e = persist.Save(tx, metricsOutput, publishedMetrics{}); e != nil {
			return e
		}
		return audit(tx, "admin", "metrics_publication", fmt.Sprintf("enabled=%v count=%d", v.Enabled, len(v.Members)))
	})
}

// The fallback runs only after the core and module muxes. It can never
// replace an existing handler, select a file or bypass the application gate.
var customMetricsPattern = regexp.MustCompile("^/[a-z0-9][a-z0-9_-]{2,47}(/[a-z0-9][a-z0-9_-]{0,47}){0,3}$")

func customMetricsPath(path string) bool {
	if len(path) > 128 || !customMetricsPattern.MatchString(path) {
		return false
	}
	first, _, _ := strings.Cut(path[1:], "/")
	return !slices.Contains([]string{"monitor", "portal", "pay", "status", "api", "assets", "admin", "healthz", "login", "logout", "visit", "download", "install", "node", "public", "oauth", "pages", "components", "node-packages", "releases"}, first)
}
func (s *Server) withMetrics(fallback http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && customMetricsPath(r.URL.Path) {
			s.apps.gate.RLock()
			defer s.apps.gate.RUnlock()
			if !s.appEnabled("statusboard") {
				http.NotFound(w, r)
				return
			}
			r.SetPathValue("path", r.URL.Path)
			s.metricsRead(w, r, true)
			return
		}
		fallback.ServeHTTP(w, r)
	})
}
func (s *Server) metricsRead(w http.ResponseWriter, r *http.Request, shell bool) {
	w.Header().Set("Cache-Control", "no-store")
	var pub publishedMetrics
	key := r.PathValue("path")
	custom := strings.HasPrefix(key, "/")
	if (!custom && !metricsPath.MatchString(key)) || (custom && !customMetricsPath(key)) || r.URL.RawPath != "" || r.URL.ForceQuery || r.URL.RawQuery != "" || persist.Load(s.db, metricsOutput, &pub) != nil || !identity.Matches(identity.Hash(key), pub.PathDigest) || len(pub.Data.Hosts) == 0 {
		if shell {
			http.NotFound(w, r)
		} else {
			write(w, nil, problem(404, "监控页未开放"))
		}
		return
	}
	if shell {
		dashboard.Monitor(w, r)
		return
	}
	if age := time.Now().Unix() - pub.Data.At; age < 0 || age > 125 {
		write(w, nil, problem(503, "等待新采样"))
		return
	}
	write(w, pub.Data, nil)
}
func init() {
	register(module{App: "statusboard", Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /public-metrics", func(r *http.Request) (any, error) {
			v, e := metricsLoad(s.db)
			return v, e
		})
		s.adminRoute(m, "POST /public-metrics", func(r *http.Request) (any, error) {
			var req metricsInput
			if e := decode(r, &req); e != nil {
				return nil, e
			}
			return map[string]bool{"enabled": req.Enabled}, s.configureMetrics(req)
		})
		m.HandleFunc("GET /api/v2/public/metrics/{path...}", func(w http.ResponseWriter, r *http.Request) {
			r.SetPathValue("path", "/"+r.PathValue("path"))
			s.metricsRead(w, r, false)
		})
		m.HandleFunc("GET /monitor/{path}", func(w http.ResponseWriter, r *http.Request) { s.metricsRead(w, r, true) })
		m.HandleFunc("GET /api/v2/public/monitor/{path}", func(w http.ResponseWriter, r *http.Request) { s.metricsRead(w, r, false) })
	}})
}
