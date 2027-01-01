package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"mime"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Location publication is opt-in. The public entry (and a customer's own
// target) may be estimated independently of the unpublished relay catalog.
const mapPolicyKey = "portal-map/sharing/v1"

type mapPolicy struct {
	Version      int64 `json:"version"`
	Entries      bool  `json:"entries"`
	Hops         bool  `json:"hops"`
	Destinations bool  `json:"destinations"`
}

func (s *Server) mapSettings(r *http.Request) (any, error) {
	var policy, in mapPolicy
	if r.Method == "POST" {
		if err := decode(r, &in); err != nil {
			return nil, err
		}
	}
	err := s.db.Update(func(tx *sql.Tx) error {
		if err := tgLoad(tx, mapPolicyKey, &policy); err != nil {
			return err
		}
		if r.Method == "GET" {
			return nil
		}
		if in.Version != policy.Version {
			return problem(409, "地图分享设置已变化，请重新打开")
		}
		in.Version++
		policy = in
		if err := persist.Save(tx, mapPolicyKey, policy); err != nil {
			return err
		}
		return audit(tx, "admin", "map_sharing", fmt.Sprintf("entries=%t hops=%t destinations=%t", in.Entries, in.Hops, in.Destinations))
	})
	return policy, err
}

type insightQuery struct {
	Account string `json:"account"`
	Days    int    `json:"days"`
	Offset  int    `json:"offset"`
	Focus   string `json:"focus"`
	Entry   int    `json:"entry"`
}
type insightStage struct {
	Role    string        `json:"role"`
	Regions []regionPoint `json:"regions,omitempty"`
}
type insightTiming struct {
	At       int64   `json:"at"`
	Attempts int     `json:"attempts"`
	Received int     `json:"received"`
	Average  float64 `json:"average_ms"`
}
type portalInsight struct {
	Account   string           `json:"account"`
	Revision  int64            `json:"revision"`
	From      string           `json:"from"`
	To        string           `json:"to"`
	Usage     logicalSummary   `json:"usage"`
	Focus     string           `json:"focus,omitempty"`
	Entries   int              `json:"entries"`
	Entry     int              `json:"entry"`
	Live      bool             `json:"live"`
	Paths     [][]insightStage `json:"paths,omitempty"`
	Truncated bool             `json:"truncated,omitempty"`
	Timing    []insightTiming  `json:"timing,omitempty"`
}

func init() {
	register(module{App: "commerce", Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /map/sharing", s.mapSettings)
		s.adminRoute(m, "POST /map/sharing", s.mapSettings)
		m.HandleFunc("POST /api/v2/portal/insights", func(w http.ResponseWriter, r *http.Request) {
			if supportMode(r) != nil {
				write(w, nil, problem(403, "仅限客户本人查看"))
				return
			}
			if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind != "application/json" {
				write(w, nil, problem(415, "请求须为 JSON"))
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 2048)
			var q insightQuery
			if e := decode(r, &q); e != nil {
				write(w, nil, e)
				return
			}
			if q.Days != 7 && q.Days != 30 || q.Offset < 0 || q.Offset > spec.MaxServices || q.Offset%100 != 0 || q.Entry < 0 || q.Entry > spec.MaxServices || len(q.Focus) > 32 {
				write(w, nil, problem(422, "请核对统计天数、页码和所选入口"))
				return
			}
			// Do not take the geography lock from a transaction. It may be
			// loading a newly activated index via the same database connection.
			_, index, e := s.sources.geo.current(s.db)
			if e != nil {
				index = nil
			}
			var out portalInsight
			e = s.db.Update(func(tx *sql.Tx) error {
				account, err := commercePrincipal(tx, r)
				if err != nil {
					return err
				}
				if q.Account != account {
					return problem(401, "登录账户已变化")
				}
				return out.read(tx, q, index, time.Now().UTC(), s.appEnabled("observe"))
			})
			write(w, out, e)
		})
	}})
}

// Current ownership permits accounting. Only an active, valid entitlement
// also permits the map, TCP samples and the short-lived live-counter lease.
func insightAvailable(tx *sql.Tx, cur snapshot, account string, v spec.Service) (bool, error) {
	if v.Disabled || targetExpired(v) {
		return false, nil
	}
	rules, e := accountLimitRules(tx)
	if e != nil || rules[account].expired(time.Now()) {
		return false, e
	}
	if v.Owner == "portal-"+account {
		subs, e := commerceRows(tx, "SELECT account,plan,service,expires FROM commerce_subscriptions WHERE ?='' OR account=? ORDER BY expires DESC", account, account)
		if e != nil {
			return false, e
		}
		for _, sub := range subs {
			if sub["account"] == account && sub["service"] == v.ID && sub["expires"].(int64) > time.Now().Unix() {
				return true, nil
			}
		}
		return false, nil
	}
	if v.Owner == "selfservice-"+account {
		rec, e := selfLoad(tx, account)
		return e == nil && rec.Pending == nil && selfLiveAllowed(cur.Catalog, rec, account, v), e
	}
	grants, e := meteredLoad(tx)
	if e != nil {
		return false, e
	}
	for _, g := range grants {
		if g.Account == account && v.ID == g.Service && v.Owner == "metered-"+g.ID && !g.Stop && g.End == "" && g.State == "active" && meteredBinding(cur.Catalog, v) == g.Binding {
			return true, nil
		}
	}
	return false, nil
}
func insightHandle(account, service string) string {
	return selfHandle(account, "insights-v1", service)
}

func (out *portalInsight) read(tx *sql.Tx, q insightQuery, index *geodata.Database, now time.Time, observe bool) error {
	cur, e := current(tx)
	if e != nil {
		return e
	}
	owned, e := ownedRuleSet(tx, cur, q.Account)
	if e != nil {
		return e
	}
	out.Account = q.Account
	out.From, out.To = now.AddDate(0, 0, 1-q.Days).Format(time.DateOnly), now.Format(time.DateOnly)
	out.Revision = cur.Revision
	if len(owned) == 0 {
		if q.Focus != "" {
			return problem(404, "线路不存在或授权已变化")
		}
		return nil
	}
	out.Usage, e = logicalUsage(tx, cur, "mine", "", out.From, out.To, false, owned, q.Offset)
	if e != nil {
		return e
	}
	for _, row := range out.Usage.Rows {
		row.ID = insightHandle(q.Account, row.ID)
	}
	if len(out.Usage.Rows) == 0 && q.Offset != 0 {
		return problem(409, "线路清单已变化，请重新打开")
	}
	if q.Focus == "" {
		for _, row := range out.Usage.Rows {
			if q.Focus == "" || row.Active {
				q.Focus = row.ID
			}
			if row.Active {
				break
			}
		}
	}
	if q.Focus == "" {
		return nil
	}
	i := slices.IndexFunc(out.Usage.Rows, func(x *logicalRow) bool { return x.ID == q.Focus })
	if i < 0 {
		return problem(404, "线路不存在或授权已变化")
	}
	var selected spec.Service
	for _, v := range cur.Catalog.Services {
		if owned[logicalIdentity(v)] && insightHandle(q.Account, v.ID) == q.Focus {
			selected = v
			break
		}
	}
	if selected.ID == "" {
		return problem(404, "线路不存在或授权已变化")
	}
	out.Focus = q.Focus
	available, e := insightAvailable(tx, cur, q.Account, selected)
	if e != nil || !available {
		return e
	}
	visible, e := publishedRoutes(tx, cur)
	if e != nil {
		return e
	}
	var route spec.Route
	for _, r := range visible {
		if r.ServiceID == selected.ID {
			if out.Entries == q.Entry {
				route = r
			}
			out.Entries++
		}
	}
	if out.Entries == 0 {
		return nil
	}
	if route.Entry == "" {
		return problem(409, "入口已变化，请重新选择")
	}
	out.Entry = q.Entry
	listeners := map[string]spec.Listener{}
	for _, l := range cur.Plan.Listeners {
		if l.Role == "entry" && l.Meter && l.ServiceID == selected.ID {
			out.Live = true
		}
		listeners[l.ID] = l
	}
	var publish mapPolicy
	if e = tgLoad(tx, mapPolicyKey, &publish); e != nil {
		return e
	}
	var answers mapAddresses
	if e = tgLoad(tx, mapCacheKey, &answers); e != nil {
		return e
	}
	out.Paths, out.Truncated = insightPaths(index, cur.Catalog, listeners, route, selected, publish, answers)
	// Segment addresses, identities, error strings and per-hop measurements
	// must never travel to a customer. Aggregate only the exact path binding.
	if observe {
		return out.timings(tx, route, routeFingerprint(route, listeners), now)
	}
	return nil
}
func (out *portalInsight) timings(tx *sql.Tx, route spec.Route, sig string, now time.Time) error {
	rows, e := tx.Query("SELECT body FROM observe_latency WHERE service=? AND entry=? AND kind=? AND signature=? AND created>=? ORDER BY created DESC LIMIT ?", route.ServiceID, route.Entry, "tcp", sig, now.AddDate(0, 0, -7).Unix(), 60)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if e := rows.Scan(&raw); e != nil {
			return e
		}
		var run probeSummary
		if e := json.Unmarshal(raw, &run); e != nil {
			return e
		}
		if !run.Finished || run.ServiceID != route.ServiceID || run.Entry != route.Entry || run.Kind != "tcp" || run.Created.After(now) {
			continue
		}
		p := insightTiming{At: run.Created.Unix()}
		for _, h := range run.Steps {
			x := h.Result
			if x.Attempts != 3 || x.Received < 0 || x.Received > 3 || x.Average < 0 || x.Average > 60000 {
				continue
			}
			p.Attempts += x.Attempts
			p.Received += x.Received
			p.Average += x.Average * float64(x.Received)
		}
		if p.Attempts == 0 {
			continue
		}
		if p.Received > 0 {
			p.Average = math.Round(p.Average*100/float64(p.Received)) / 100
		}
		out.Timing = append(out.Timing, p)
	}
	slices.Reverse(out.Timing)
	return rows.Err()
}

func insightPaths(db *geodata.Database, c spec.Catalog, listeners map[string]spec.Listener, r spec.Route, v spec.Service, p mapPolicy, answers mapAddresses) ([][]insightStage, bool) {
	// Privacy by projection. No raw route structures, labels, hosts or
	// coordinates are marshalled, even when an administrator shares a map.
	points := func(location *spec.Location, endpoints ...string) []regionPoint {
		if location != nil {
			return []regionPoint{{Code: "approx", Latitude: math.Round(location.Latitude), Longitude: math.Round(location.Longitude)}}
		}
		hosts := make([]string, len(endpoints))
		for i, a := range endpoints {
			hosts[i] = mapName(a)
		}
		return mapRows(db, map[string][]string{"": hosts}, answers, nil)[0].Regions
	}
	nodes := map[string]spec.Node{}
	for _, n := range c.Nodes {
		nodes[n.ID] = n
	}
	entry := insightStage{Role: "entry", Regions: points(nil, r.Endpoint)}
	if p.Entries {
		entry.Regions = points(nodes[r.Entry].Location, r.Endpoint)
	}
	target := insightStage{Role: "destination"}
	if p.Destinations || v.Self != nil && v.Self.Mode == "custom" {
		var manual *spec.Location
		if p.Destinations && v.DestinationID != "" {
			for _, d := range c.Destinations {
				if d.ID == v.DestinationID {
					manual = d.Location
					break
				}
			}
		}
		if v.Targets != nil && len(v.Targets.Addresses) > 0 {
			target.Regions = points(manual, v.Targets.Addresses...)
		} else {
			target.Regions = points(manual, v.Target)
		}
	}
	if !p.Hops {
		return [][]insightStage{{entry, target}}, false
	}
	var paths [][]insightStage
	seen := map[string]bool{}
	for _, leg := range append([]spec.RelayBranch{{ListenerIDs: r.ListenerIDs, Exits: r.Exits}}, r.RelayPaths...) {
		branches := leg.Exits
		if len(branches) == 0 {
			branches = []spec.ExitBranch{{}}
		}
		for _, branch := range branches {
			ids := leg.ListenerIDs
			if len(branch.ListenerIDs) > 0 {
				ids = branch.ListenerIDs
			}
			if len(ids) == 1 && branch.Mapping == "" && branch.NodeID != "" {
				ids = []string{ids[0], branch.ListenerID}
			}
			stages := []insightStage{entry}
			if branch.Mapping != "" && len(ids) == 1 {
				stages = append(stages, insightStage{Role: "hop"})
			}
			for j, id := range ids {
				if j == 0 {
					continue
				}
				node := listeners[id].NodeID
				if j == len(ids)-1 && branch.NodeID != "" {
					node = branch.NodeID
				}
				n := nodes[node]
				stages = append(stages, insightStage{Role: "hop", Regions: points(n.Location, n.Address)})
			}
			stages = append(stages, target)
			key := memberHash(stages)
			if !seen[key] {
				if len(paths) >= 32 {
					return paths, true
				}
				paths = append(paths, stages)
				seen[key] = true
			}
		}
	}
	return paths, false
}
