package control

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const qualityPrefix = "quality/v1/"
const qualitySettings = "quality/settings"

type qualityPolicy struct {
	Days    int    `json:"days"`
	Version int64  `json:"version"`
	From    string `json:"from,omitempty"`
}

func (p qualityPolicy) first(now time.Time) string {
	return max(p.From, now.UTC().AddDate(0, 0, 1-p.Days).Format(time.DateOnly))
}
func readQualityPolicy(db persist.DB) (qualityPolicy, error) {
	p := qualityPolicy{Days: 30}
	e := tgLoad(db, qualitySettings, &p)
	if p.Days < 1 || p.Days > 30 {
		return p, problem(409, "请核对质量日历的保留天数")
	}
	return p, e
}
func (s *Server) qualitySettingsChange(r *http.Request) (any, error) {
	var req struct {
		Days    int   `json:"days"`
		Version int64 `json:"version"`
		Confirm bool  `json:"confirm"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	if !req.Confirm || req.Days < 1 || req.Days > 30 {
		return nil, problem(422, "请确认保留 1 至 30 个 UTC 自然日")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return nil, s.db.Update(func(tx *sql.Tx) error {
		p, e := readQualityPolicy(tx)
		if e != nil {
			return e
		}
		if p.Version != req.Version {
			return problem(409, "保留设置已变更，请刷新")
		}
		now := time.Now()
		p.From = p.first(now)
		p.Days = req.Days
		p.From = p.first(now)
		p.Version++
		if e = persist.Save(tx, qualitySettings, p); e != nil {
			return e
		}
		return audit(tx, "admin", "quality_retention", strconv.Itoa(p.Days))
	})
}

type qualityCount struct {
	OK      int     `json:"ok"`
	Failed  int     `json:"failed"`
	Unknown int     `json:"unknown"`
	Sum     float64 `json:"sum_ms"`
}

func (q *qualityCount) add(x qualityCount) {
	q.OK += x.OK
	q.Failed += x.Failed
	q.Unknown += x.Unknown
	q.Sum += x.Sum
}

type qualityBin struct {
	Minute int `json:"minute"`
	qualityCount
}
type qualityDate struct {
	Date string `json:"date"`
	qualityCount
}
type qualityData struct {
	Policy  qualityPolicy `json:"policy"`
	Dates   []qualityDate `json:"dates"`
	Date    string        `json:"date"`
	Points  []qualityBin  `json:"points"`
	Offline [][2]int      `json:"offline"`
}
type qualitySeries struct {
	Last string
	Bins []qualityBin
}

func qualityKey(date, key string) string { return qualityPrefix + date + "/" + key }

// Five-minute counters survive rotation of the short raw result history.
// A missing measurement never counts as a failed connection or a zero RTT.
func saveQuality(tx *sql.Tx, key, event string, at time.Time, sample qualityCount) error {
	at = at.UTC()
	k := qualityKey(at.Format(time.DateOnly), key)
	var v qualitySeries
	if e := tgLoad(tx, k, &v); e != nil {
		return e
	}
	if event != "" && v.Last == event {
		return nil
	}
	minute := (at.Hour()*60 + at.Minute()) / 5 * 5
	i, found := slices.BinarySearchFunc(v.Bins, minute, func(p qualityBin, n int) int { return p.Minute - n })
	if !found {
		v.Bins = slices.Insert(v.Bins, i, qualityBin{Minute: minute})
	}
	v.Bins[i].add(sample)
	v.Last = event
	return persist.Save(tx, k, v)
}
func checkQuality(tx *sql.Tx, c healthCheck, x healthSample) error {
	var counts qualityCount
	switch x.State {
	case "ok":
		counts.OK = 1
		counts.Sum = float64(x.LatencyMS)
	case "failed":
		counts.Failed = 1
	default:
		counts.Unknown = 1
	}
	return saveQuality(tx, memberHash([]string{"check", c.Config}), x.EventID, time.Unix(x.At, 0), counts)
}

func pathQualityKey(signature, kind string, index int) string {
	return memberHash([]any{"path", signature, kind, index})
}

// A group continues across member selection changes. Path and segment views
// instead use the same committed fingerprint as the existing latency page.
func qualityRollups(cur snapshot, in probeInput) map[string]string {
	keys := map[string]string{}
	for _, v := range cur.Catalog.Services {
		if v.ID != in.ServiceID {
			continue
		}
		keys["service"] = memberHash([]any{"service", v.ID, v.TemplateID, v.Target, v.DestinationID, in.Kind})
		if g, ok := strings.CutPrefix(v.Owner, groupActor); ok && isForwardChild(v.ID) {
			keys["group"] = memberHash([]string{"group", g, in.Kind})
		}
		for _, tmpl := range cur.Catalog.Templates {
			if tmpl.ID == v.TemplateID {
				keys["template"] = memberHash([]any{"template", tmpl, in.Kind})
				break
			}
		}
		break
	}
	return keys
}
func (run *probeRun) saveQuality(tx *sql.Tx) error {
	x := run.Summary
	if x.Kind != "tcp" && x.Kind != "ping" {
		return nil
	}
	var total qualityCount
	for i, step := range x.Steps {
		r := step.Result
		var q qualityCount
		if r.Attempts != 3 || r.Received < 0 || r.Received > 3 || r.Average < 0 || r.Average > 60000 || math.IsNaN(r.Average) {
			q.Unknown = 1
		} else {
			q.OK = r.Received
			q.Failed = r.Attempts - r.Received
			q.Sum = r.Average * float64(q.OK)
		}
		total.add(q)
		if e := saveQuality(tx, pathQualityKey(run.Fingerprint, x.Kind, i), x.ID, x.Created, q); e != nil {
			return e
		}
	}
	for _, key := range run.Quality {
		if e := saveQuality(tx, key, x.ID, x.Created, total); e != nil {
			return e
		}
	}
	return saveQuality(tx, pathQualityKey(run.Fingerprint, x.Kind, -1), x.ID, x.Created, total)
}

// Each enrolled host occupies two bits per UTC minute. Grouping hosts into
// shards avoids thousands of individual round trips to an external database.
// Key rotation isolates the old enrollment even when its node ID is reused.
type qualityShard map[string][]byte

func hostQualityKey(id, fp string) string  { return memberHash([]string{"host", id, fp}) }
func hostShardKey(date, key string) string { return qualityKey(date, "nodes/"+key[:1]) }
func sampleQualityHosts(tx *sql.Tx, now time.Time) error {
	rows, e := tx.Query("SELECT id,cert,status FROM nodes WHERE cert<>''")
	if e != nil {
		return e
	}
	defer rows.Close()
	date := now.UTC().Format(time.DateOnly)
	minute := now.UTC().Hour()*60 + now.UTC().Minute()
	updates := map[string]map[string]byte{}
	for rows.Next() {
		var id, raw string
		var body []byte
		if e = rows.Scan(&id, &raw, &body); e != nil {
			return e
		}
		cert, e := parse(raw)
		if e != nil {
			continue
		}
		var st spec.NodeStatus
		if e = decodeNodeStatus(&st, true, body); e != nil {
			return e
		}
		key := hostQualityKey(id, identity.Fingerprint(cert))
		shard := hostShardKey(date, key)
		if updates[shard] == nil {
			updates[shard] = map[string]byte{}
		}
		state := byte(2)
		if st.Online {
			state = 1
		}
		updates[shard][key] = state
	}
	if e = rows.Err(); e != nil {
		return e
	}
	for shard, states := range updates {
		data := qualityShard{}
		if e = tgLoad(tx, shard, &data); e != nil {
			return e
		}
		for key, state := range states {
			raw := data[key]
			if len(raw) != 360 {
				raw = make([]byte, 360)
			}
			shift := 2 * (minute % 4)
			raw[minute/4] = raw[minute/4]&^(3<<shift) | state<<shift
			data[key] = raw
		}
		if e = persist.Save(tx, shard, data); e != nil {
			return e
		}
	}
	return nil
}
func hostQuality(raw []byte) ([]qualityBin, [][2]int) {
	var bins []qualityBin
	var offline [][2]int
	if len(raw) != 360 {
		return nil, nil
	}
	for m := 0; m < 1440; m++ {
		state := raw[m/4] >> (2 * (m % 4)) & 3
		if state != 1 && state != 2 {
			continue
		}
		if len(bins) == 0 || bins[len(bins)-1].Minute != m/5*5 {
			bins = append(bins, qualityBin{Minute: m / 5 * 5})
		}
		p := &bins[len(bins)-1]
		if state == 1 {
			p.OK++
			continue
		}
		p.Failed++
		if n := len(offline); n > 0 && offline[n-1][1] == m {
			offline[n-1][1]++
		} else {
			offline = append(offline, [2]int{m, m + 1})
		}
	}
	return bins, offline
}
func trimQuality(tx *sql.Tx, now time.Time) error {
	p, e := readQualityPolicy(tx)
	if e != nil {
		return e
	}
	rows, e := tx.Query("SELECT k FROM kv WHERE k LIKE 'quality/v1/%' AND k<? ORDER BY k LIMIT 512", qualityPrefix+p.first(now)+"/")
	if e != nil {
		return e
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if e = rows.Scan(&k); e != nil {
			return e
		}
		if strings.HasPrefix(k, qualityPrefix) {
			keys = append(keys, k)
		}
	}
	if e = rows.Err(); e != nil {
		return e
	}
	for _, k := range keys {
		if _, e = tx.Exec("DELETE FROM kv WHERE k=?", k); e != nil {
			return e
		}
	}
	return nil
}
func qualityWorker(ctx context.Context, s *Server) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			e := s.db.Update(func(tx *sql.Tx) error {
				now := time.Now().UTC()
				if err := trimQuality(tx, now); err != nil {
					return err
				}
				if !s.appEnabled("observe") {
					return nil
				}
				return sampleQualityHosts(tx, now)
			})
			if e != nil && ctx.Err() == nil {
				s.journal.failure("calendar")
				log.Print("记录或清理质量日历失败，请核对控制器存储")
			}
		}
	}
}

func qualitySource(db persist.DB, r *http.Request) (string, error) {
	q := r.URL.Query()
	scope, node := q.Get("scope"), q.Get("node")
	cur, e := current(db)
	if e != nil {
		return "", e
	}
	if scope == "host" || scope == "check" {
		if _, ok := getNode(cur.Catalog, node); !ok {
			return "", problem(404, "未知节点")
		}
		fp, e := streamPeerID(db, node)
		if e != nil {
			return "", e
		}
		if scope == "host" {
			return hostQualityKey(node, fp), nil
		}
		b, e := readHealth(db, node)
		if e != nil {
			return "", e
		}
		c := b.find(q.Get("check"))
		if c == nil || !b.permits(c.healthCheckSpec) {
			return "", problem(404, "检查已移除或许可失效")
		}
		return memberHash([]string{"check", c.Config}), nil
	}
	in := probeInput{ServiceID: q.Get("service_id"), Entry: q.Get("entry"), Kind: q.Get("kind")}
	if in.Kind != "ping" && in.Kind != "tcp" {
		return "", problem(422, "请选择 Ping 或 TCPing")
	}
	sig := routeSignature(cur, in)
	if sig == "" {
		return "", problem(404, "当前线路没有此路径")
	}
	if scope == "path" {
		return pathQualityKey(sig, in.Kind, -1), nil
	}
	if scope == "segment" {
		index, e := strconv.Atoi(q.Get("index"))
		if e == nil && index >= 0 && slices.ContainsFunc(cur.Plan.Routes, func(v spec.Route) bool {
			return v.Entry == in.Entry && v.ServiceID == in.ServiceID && index < len(v.ListenerIDs)
		}) {
			return pathQualityKey(sig, in.Kind, index), nil
		}
	}
	if key := qualityRollups(cur, in)[scope]; key != "" {
		return key, nil
	}
	return "", problem(422, "请核对统计范围和分段")
}
func (s *Server) qualityRead(r *http.Request) (any, error) {
	var out qualityData
	now := time.Now().UTC()
	date := r.URL.Query().Get("date")
	if date == "" {
		date = now.Format(time.DateOnly)
	}
	out.Date = date
	e := s.db.Update(func(tx *sql.Tx) error {
		policy, e := readQualityPolicy(tx)
		if e != nil {
			return e
		}
		out.Policy = policy
		if _, err := time.Parse(time.DateOnly, date); err != nil || date < policy.first(now) || date > now.Format(time.DateOnly) {
			return problem(422, fmt.Sprintf("请选择保留期内的日期，最早为 %s", policy.first(now)))
		}
		key, e := qualitySource(tx, r)
		if e != nil {
			return e
		}
		host := r.URL.Query().Get("scope") == "host"
		for i := policy.Days - 1; i >= 0; i-- {
			if err := r.Context().Err(); err != nil {
				return err
			}
			d := qualityDate{Date: now.AddDate(0, 0, -i).Format(time.DateOnly)}
			if d.Date < policy.first(now) {
				continue
			}
			var series qualitySeries
			var offline [][2]int
			if host {
				var shard qualityShard
				if e = tgLoad(tx, hostShardKey(d.Date, key), &shard); e != nil {
					return e
				}
				series.Bins, offline = hostQuality(shard[key])
			} else if e = tgLoad(tx, qualityKey(d.Date, key), &series); e != nil {
				return e
			}
			for _, point := range series.Bins {
				d.add(point.qualityCount)
			}
			out.Dates = append(out.Dates, d)
			if d.Date == date {
				out.Points = series.Bins
				out.Offline = offline
			}
		}
		return nil
	})
	return out, e
}
func init() {
	register(module{Run: qualityWorker})
	register(module{App: "observe", Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /observe/calendar", s.qualityRead)
		s.adminRoute(m, "POST /observe/calendar", s.qualitySettingsChange)
	}})
}
