package control

import (
	"database/sql"
	"errors"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The immutable measurement is the existing usage row. A change of group
// records a cut at the values already received on the UTC boundary day. It
// does not replay, delete or insert any billing traffic.
const logicalLinksKey = "logical-usage/links-v1"

type routeScope struct{ Template, Entry, Exit, Mapping string }
type scopeChange struct {
	Scope  routeScope
	Day    string
	RX, TX uint64
}
type logicalLink struct {
	Service, Owner, Node, Label string
	Spans                       []scopeChange
}

func (k routeScope) matches(kind, id string) bool {
	switch kind {
	case "template", "chain", "tunnel":
		return k.Template == id
	case "entry":
		return k.Entry == id
	case "exit":
		return k.Exit == id
	case "mapping":
		return k.Mapping == id
	case "mine", "all", "service", "node":
		return true
	}
	return false
}
func definedScopes(c spec.Catalog) map[string]routeScope {
	out := map[string]routeScope{}
	for _, t := range c.Templates {
		for _, p := range t.Paths {
			out[t.ID+"/"+p.Entry] = routeScope{Template: t.ID, Entry: t.EntryGroup, Exit: t.ExitGroup, Mapping: p.Mapping}
		}
	}
	return out
}
func logicalIdentity(v spec.Service) string { return identity.Hash(v.Owner + "\x00" + v.ID) }

// v2.2.0 had no immutable resource links. Capture the committed assignments
// before accepting the first edit, even when that edit removes every route.
// Unlinked historical listeners must never be assigned based on the port.
func captureLogicalScopes(tx *sql.Tx) error {
	cur, err := read[snapshot](tx, "SELECT body FROM versions ORDER BY revision DESC LIMIT 1")
	if err != nil {
		return err
	}
	return saveLogicalLinks(tx, cur)
}

func logicalLinks(db persist.DB, cur snapshot, today string) (map[string]logicalLink, bool, error) {
	links := map[string]logicalLink{}
	if err := tgLoad(db, logicalLinksKey, &links); err != nil {
		return nil, false, err
	}
	if links == nil {
		return nil, false, errors.New("历史关联数据缺失")
	}
	scopes := definedScopes(cur.Catalog)
	svcs := map[string]spec.Service{}
	for _, s := range cur.Catalog.Services {
		svcs[s.ID] = s
	}
	changed := false
	var boundary map[string]spec.Usage
	for _, row := range cur.Plan.Routes {
		if len(row.ListenerIDs) == 0 {
			continue
		}
		id := row.ListenerIDs[0]
		s := svcs[row.ServiceID]
		scope := scopes[s.TemplateID+"/"+row.Entry]
		link, known := links[id]
		if !known {
			links[id] = logicalLink{Service: s.ID, Owner: s.Owner, Node: row.Entry, Label: s.Name, Spans: []scopeChange{{Scope: scope}}}
			changed = true
			continue
		}
		if link.Owner != s.Owner || link.Service != s.ID || link.Node != row.Entry || len(link.Spans) == 0 {
			return nil, false, errors.New("历史入口归属冲突")
		}
		if link.Label != s.Name {
			link.Label = s.Name
			changed = true
		}
		if link.Spans[len(link.Spans)-1].Scope != scope {
			if boundary == nil {
				u, err := stateUsageDay(db, today)
				if err != nil {
					return nil, false, err
				}
				boundary = map[string]spec.Usage{}
				for _, v := range u {
					if v.Role == "entry" {
						boundary[v.ListenerID] = v
					}
				}
			}
			u := boundary[id]
			span := scopeChange{Scope: scope, Day: today, RX: u.RX, TX: u.TX}
			last := link.Spans[len(link.Spans)-1]
			if last.Day == today && last.RX == span.RX && last.TX == span.TX {
				link.Spans[len(link.Spans)-1] = span
			} else {
				link.Spans = append(link.Spans, span)
			}
			changed = true
		}
		links[id] = link
	}
	return links, changed, nil
}
func saveLogicalLinks(tx *sql.Tx, cur snapshot) error {
	if len(cur.Plan.Routes) == 0 {
		return nil
	}
	links, dirty, err := logicalLinks(tx, cur, time.Now().UTC().Format(time.DateOnly))
	if err != nil || !dirty {
		return err
	}
	return persist.Save(tx, logicalLinksKey, links)
}

type logicalBytes struct {
	RX      uint64 `json:"rx"`
	TX      uint64 `json:"tx"`
	Total   uint64 `json:"total"`
	Missing bool   `json:"missing"`
}

func (v *logicalBytes) add(a, b uint64, missing bool) {
	v.Missing = v.Missing || missing || math.MaxUint64-v.RX < a || math.MaxUint64-v.TX < b
	v.RX += min(math.MaxUint64-v.RX, a)
	v.TX += min(math.MaxUint64-v.TX, b)
	if math.MaxUint64-v.RX < v.TX {
		v.Missing = true
	}
	v.Total = v.RX + min(math.MaxUint64-v.RX, v.TX)
}

type logicalRow struct {
	logicalBytes
	ID      string `json:"id"`
	Name    string `json:"name"`
	Active  bool   `json:"active"`
	Entries int    `json:"entries"`
}
type logicalDay struct {
	Day string `json:"day"`
	logicalBytes
}
type logicalSummary struct {
	logicalBytes
	Account  string        `json:"account,omitempty"`
	Rules    int           `json:"rules"`
	RefCount int           `json:"current"`
	Rows     []*logicalRow `json:"rows"`
	Days     []logicalDay  `json:"days"`
	History  bool          `json:"history"`
}

func (l logicalLink) historical(u spec.Usage, kind, id string) (logicalBytes, bool) {
	var b logicalBytes
	matched := false
	for i, s := range l.Spans {
		if s.Day > u.Day || !s.Scope.matches(kind, id) {
			continue
		}
		from, to := [2]uint64{}, [2]uint64{u.RX, u.TX}
		if s.Day == u.Day {
			from = [2]uint64{s.RX, s.TX}
		}
		if i+1 < len(l.Spans) {
			next := l.Spans[i+1]
			if next.Day < u.Day {
				continue
			}
			if next.Day == u.Day {
				to = [2]uint64{next.RX, next.TX}
			}
		}
		matched = true
		b.add(to[0]-min(to[0], from[0]), to[1]-min(to[1], from[1]), u.Incomplete || to[0] < from[0] || to[1] < from[1])
	}
	return b, matched
}

// Do not infer entitlement from an arbitrary owner label.
func ownedRuleSet(tx *sql.Tx, cur snapshot, account string) (map[string]bool, error) {
	rec, err := selfLoad(tx, account)
	if err != nil {
		return nil, err
	}
	subs, err := commerceRows(tx, "SELECT account,plan,service,expires FROM commerce_subscriptions WHERE ?='' OR account=? ORDER BY expires DESC", account, account)
	if err != nil {
		return nil, err
	}
	ok := map[string]bool{}
	paid := map[string]string{}
	for _, row := range subs {
		if row["account"] == account {
			paid[row["service"].(string)] = "portal-" + account
		}
	}
	grants, err := meteredLoad(tx)
	if err != nil {
		return nil, err
	}
	for _, g := range grants {
		if g.Account == account && g.End == "" && g.State != "failed" {
			paid[g.Service] = "metered-" + g.ID
		}
	}
	for _, v := range cur.Catalog.Services {
		if rec.owns(account, v) || v.Owner != "" && paid[v.ID] == v.Owner {
			ok[logicalIdentity(v)] = true
		}
	}
	return ok, nil
}
func logicalUsage(db persist.DB, cur snapshot, kind, id, start, end string, history bool, owned map[string]bool, offset int) (logicalSummary, error) {
	out := logicalSummary{History: history}
	links, _, err := logicalLinks(db, cur, time.Now().UTC().Format(time.DateOnly))
	if err != nil {
		return out, err
	}
	scopes := definedScopes(cur.Catalog)
	byTemplate := map[string]spec.Template{}
	for _, t := range cur.Catalog.Templates {
		byTemplate[t.ID] = t
	}
	current := map[string]bool{}
	rows := map[string]*logicalRow{}
	for _, v := range cur.Catalog.Services {
		key := logicalIdentity(v)
		if owned != nil && !owned[key] || kind == "service" && v.ID != id {
			continue
		}
		t := byTemplate[v.TemplateID]
		for _, path := range t.Paths {
			if kind == "node" && path.Entry != id {
				continue
			}
			if scopes[t.ID+"/"+path.Entry].matches(kind, id) {
				current[key] = true
				rows[key] = &logicalRow{ID: v.ID, Name: v.Name, Active: !v.Disabled}
				break
			}
		}
	}
	out.RefCount = len(current)
	entries, err := db.Query(meteredUsage, start, end)
	if err != nil {
		return out, err
	}
	defer entries.Close()
	byDay := map[string]*logicalBytes{}
	seen := map[string]bool{}
	for entries.Next() {
		var u spec.Usage
		if err := entries.Scan(&u.Day, &u.NodeID, &u.ServiceID, &u.ListenerID, &u.RX, &u.TX, &u.Incomplete); err != nil {
			return out, err
		}
		l, ok := links[u.ListenerID]
		if !ok || l.Service != u.ServiceID || l.Node != u.NodeID {
			if history && owned == nil && kind == "all" {
				out.Missing = true
			}
			continue
		}
		if kind == "service" && id != l.Service || kind == "node" && id != l.Node {
			continue
		}
		key := logicalIdentity(spec.Service{ID: l.Service, Owner: l.Owner})
		if owned != nil && !owned[key] {
			continue
		}
		var b logicalBytes
		if history {
			var matched bool
			b, matched = l.historical(u, kind, id)
			if !matched {
				continue
			}
		} else if !current[key] {
			continue
		} else {
			b.add(u.RX, u.TX, u.Incomplete)
		}
		if rows[key] == nil {
			rows[key] = &logicalRow{ID: l.Service, Name: l.Label}
		}
		row := rows[key]
		if !seen[u.ListenerID] {
			row.Entries++
			seen[u.ListenerID] = true
		}
		row.add(b.RX, b.TX, b.Missing)
		out.add(b.RX, b.TX, b.Missing)
		if byDay[u.Day] == nil {
			byDay[u.Day] = new(logicalBytes)
		}
		byDay[u.Day].add(b.RX, b.TX, b.Missing)
	}
	if err := entries.Err(); err != nil {
		return out, err
	}
	for _, r := range rows {
		out.Rows = append(out.Rows, r)
	}
	sort.Slice(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		if a.Total != b.Total {
			return a.Total > b.Total
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Name < b.Name
	})
	out.Rules = len(out.Rows)
	out.Rows = out.Rows[min(offset, out.Rules):min(offset+100, out.Rules)]
	for day, b := range byDay {
		out.Days = append(out.Days, logicalDay{day, *b})
	}
	slices.SortFunc(out.Days, func(a, b logicalDay) int { return strings.Compare(b.Day, a.Day) })
	return out, nil
}
func (s *Server) logicalReport(r *http.Request, admin bool) (any, error) {
	q := r.URL.Query()
	kind, id, start, end := q.Get("kind"), q.Get("id"), q.Get("from"), q.Get("to")
	if end == "" {
		end = time.Now().UTC().Format(time.DateOnly)
	}
	if start == "" {
		start = "0001-01-01"
	}
	_, e1 := time.Parse(time.DateOnly, start)
	_, e2 := time.Parse(time.DateOnly, end)
	offset, _ := strconv.Atoi(q.Get("offset"))
	if start > end || e1 != nil || e2 != nil || offset < 0 || offset > 1000000 {
		return nil, problem(422, "请核对 UTC 日期和页码")
	}
	if admin {
		if !slices.Contains([]string{"entry", "exit", "template", "service", "chain", "mapping", "node", "tunnel", "all"}, kind) || id == "" && kind != "all" {
			return nil, problem(422, "请指定资源范围")
		}
	} else {
		kind = "mine"
		id = ""
	}
	var out logicalSummary
	err := s.db.Update(func(tx *sql.Tx) error {
		var user string
		var owned map[string]bool
		if !admin {
			var err error
			user, err = commercePrincipal(tx, r)
			if err != nil {
				return err
			}
			if q.Get("account") != user {
				return problem(401, "登录账户已变化")
			}
		}
		cur, err := current(tx)
		if err != nil {
			return err
		}
		if !admin {
			owned, err = ownedRuleSet(tx, cur, user)
			if err != nil {
				return err
			}
		}
		out, err = logicalUsage(tx, cur, kind, id, start, end, admin && q.Get("history") == "1", owned, offset)
		out.Account = user
		return err
	})
	return out, err
}
func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /logical-usage", func(r *http.Request) (any, error) { return s.logicalReport(r, true) })
	}})
	register(module{App: "commerce", Routes: func(s *Server, m *http.ServeMux) {
		m.HandleFunc("GET /api/v2/portal/logical-usage", func(w http.ResponseWriter, r *http.Request) {
			out, err := s.logicalReport(r, false)
			write(w, out, err)
		})
	}})
}
