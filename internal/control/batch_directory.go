package control

import (
	"cmp"
	"database/sql"
	"fmt"
	"mime"
	"net/http"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type batchDirectoryQuery struct {
	Action   string   `json:"action"`
	Account  string   `json:"account"`
	Kind     string   `json:"kind"`
	Source   string   `json:"source"`
	Template string   `json:"template"`
	Owner    string   `json:"owner"`
	Entry    string   `json:"entry"`
	Query    string   `json:"query"`
	Group    string   `json:"group"`
	State    string   `json:"state"`
	Page     int      `json:"page"`
	Size     int      `json:"size"`
	IDs      []string `json:"ids"`
	Move     string   `json:"move"`
	Position int      `json:"position"`
	Stamp    string   `json:"stamp"`
}
type batchDirectoryLine struct {
	id, kind, source, template, owner, name, terms, phase string
	entries, groups                                       []string
	off, locked, star                                     bool
	port                                                  int
	usage                                                 uint64
	body                                                  map[string]any
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "POST /batch-directory", func(r *http.Request) (any, error) { return s.batchDirectory(r, true) })
	}})
	register(module{App: "commerce", Routes: func(s *Server, m *http.ServeMux) {
		m.HandleFunc("POST /api/v2/portal/selfservice/directory", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
			result, e := s.batchDirectory(r, false)
			write(w, result, e)
		})
	}})
}
func (s *Server) batchDirectory(r *http.Request, admin bool) (any, error) {
	if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind != "application/json" {
		return nil, problem(415, "需发送 application/json")
	}
	var q batchDirectoryQuery
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	if q.Size == 0 {
		q.Size = 20
	}
	if q.Page < 0 || q.Page > spec.MaxServices || q.Size < 1 || q.Size > 100 || len(q.Query) > 1024 || len(q.IDs) > spec.MaxServices || !slices.Contains([]string{"", "ordinary", "subscription", "metered", "self", "managed", "forward"}, q.Kind) {
		return nil, problem(422, "请核对分页和筛选条件")
	}
	out := map[string]any{}
	err := s.db.Update(func(tx *sql.Tx) error {
		who := "admin"
		if !admin {
			uid, e := commercePrincipal(tx, r)
			if e != nil {
				return e
			}
			if uid == "" || uid != q.Account {
				return problem(401, "登录账户已变更")
			}
			if supportMode(r) != nil && q.Action != "page" {
				return problem(403, "仅限客户本人管理目录")
			}
			who = "portal/" + identity.Hash(uid)
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		var lines []batchDirectoryLine
		sort := "catalog"
		if admin {
			lines, e = adminDirectory(tx, cur, out, s.appEnabled("commerce"))
		} else {
			lines, sort, out, e = selfDirectory(tx, cur, q.Account)
		}
		if e != nil {
			return e
		}
		if !admin {
			out["batch_limit"] = 500
			if len(cur.Catalog.Services) > 5500 {
				out["batch_limit"] = 200
			}
		}
		out["revision"] = cur.Revision
		return q.project(tx, who, cur.Revision, lines, sort, out)
	})
	return out, err
}
func adminDirectory(tx *sql.Tx, cur snapshot, out map[string]any, commerce bool) ([]batchDirectoryLine, error) {
	locked, e := batchReserved(tx)
	if e != nil {
		return nil, e
	}
	owners, e := sourceOwnerIndex(tx, cur)
	if e != nil {
		return nil, e
	}
	names := map[string]string{}
	if commerce {
		rows, e := tx.Query("SELECT id,email,enabled,invite,sponsor,cents,created FROM commerce_accounts ORDER BY rowid DESC")
		if e != nil {
			return nil, e
		}
		for rows.Next() {
			var id, mail string
			var a, b, c, d, f any
			if e = rows.Scan(&id, &mail, &a, &b, &c, &d, &f); e != nil {
				rows.Close()
				return nil, e
			}
			names[id] = mail
		}
		rows.Close()
		if e = rows.Err(); e != nil {
			return nil, e
		}
	}
	templates := map[string]spec.Template{}
	for _, tpl := range cur.Catalog.Templates {
		templates[tpl.ID] = tpl
	}
	nodeNames := map[string]string{}
	for _, n := range cur.Catalog.Nodes {
		nodeNames[n.ID] = n.Name + " " + n.Address
	}
	providers := map[string]string{}
	for _, m := range cur.Catalog.Mappings {
		providers[m.ID] = m.Name + " " + m.Endpoint
	}
	endpoints := map[string]string{}
	ports := map[string]int{}
	for _, p := range cur.Plan.Routes {
		ports[p.ServiceID] = p.Port
		endpoints[p.ServiceID] += " " + p.Endpoint + " " + strings.Join(p.Via, " ")
	}
	accounts := map[string]string{}
	groups := map[string]bool{}
	lines := make([]batchDirectoryLine, 0, len(cur.Catalog.Services))
	personal := map[string]map[string][]string{}
	for _, v := range cur.Catalog.Services {
		row := batchDirectoryLine{id: v.ID, kind: "ordinary", name: v.Name, template: v.TemplateID, groups: v.Groups, off: v.Disabled, locked: batchManaged(locked, v), port: v.Port}
		if ports[v.ID] != 0 {
			row.port = ports[v.ID]
		}
		switch {
		case strings.HasPrefix(v.Owner, "forward-group/"):
			row.kind = "forward"
			row.locked = true
		case owners.self[v.ID] != "":
			row.kind = "self"
			if v.Self != nil && v.Self.Managed {
				row.kind = "managed"
			}
			id := owners.self[v.ID]
			if personal[id] == nil {
				rec, err := selfLoad(tx, id)
				if err != nil {
					return nil, err
				}
				owners.verified[id] = rec.Owned
				personal[id] = directoryGroups(rec)
			}
			if owners.verified[id][v.ID] {
				row.owner = id
				row.groups = personal[id][v.ID]
			}
		case owners.portal[v.ID] != "":
			row.kind = "subscription"
			row.owner = owners.portal[v.ID]
		case owners.paid[v.ID] != nil:
			row.kind = "metered"
			row.owner = owners.paid[v.ID].Account
		}
		if row.owner == "" && v.Owner != "" {
			row.owner = "owner/" + v.Owner
			accounts[row.owner] = v.Owner
		} else if row.owner != "" {
			accounts[row.owner] = cmp.Or(names[row.owner], row.owner)
		}
		for _, g := range row.groups {
			groups[g] = true
		}
		t := templates[v.TemplateID]
		for _, p := range t.Paths {
			row.entries = append(row.entries, p.Entry)
			row.terms += " " + nodeNames[p.Entry] + " " + providers[p.Mapping]
			for _, id := range p.Hops {
				row.terms += " " + nodeNames[id]
			}
		}
		row.terms += fmt.Sprint(" ", v.Name, " ", v.Target, " ", v.Owner, " ", accounts[row.owner], " ", t.Name, " ", t.Protocol, " ", t.Driver, " ", row.groups, " ", row.entries, endpoints[v.ID])
		if row.port != 0 {
			row.terms += fmt.Sprint(" ", row.port)
		}
		if t.Protocol == "both" {
			row.terms += " tcp udp"
		}
		if v.Targets != nil {
			row.terms += " " + strings.Join(v.Targets.Addresses, " ")
		}
		row.body = map[string]any{"id": v.ID, "name": v.Name, "kind": row.kind, "account": accounts[row.owner], "template": v.TemplateID, "groups": row.groups, "entries": row.entries, "port": row.port, "disabled": v.Disabled, "readonly": row.locked}
		lines = append(lines, row)
	}
	out["owners"] = accounts
	out["categories"] = groups
	return lines, nil
}
func directoryGroups(rec selfRecord) map[string][]string {
	groups := map[string][]string{}
	for _, g := range rec.Groups {
		for _, id := range g.Rules {
			groups[id] = append(groups[id], g.Name)
		}
	}
	return groups
}
func selfDirectory(tx *sql.Tx, cur snapshot, account string) ([]batchDirectoryLine, string, map[string]any, error) {
	rec, e := selfLoad(tx, account)
	if e != nil {
		return nil, "", nil, e
	}
	state, e := selfState(tx, cur, account, rec, false)
	if e != nil {
		return nil, "", nil, e
	}
	out := state.(map[string]any)
	refs, e := directoryRefs(tx, cur, account, rec)
	if e != nil {
		return nil, "", nil, e
	}
	var stars map[string]bool
	if e = tgLoad(tx, starKey(account), &stars); e != nil {
		return nil, "", nil, e
	}
	labels := map[string]string{}
	for _, src := range out["sources"].([]map[string]any) {
		labels[src["id"].(string)] = src["label"].(string)
		g := src["grant"].(selfGrant)
		for _, o := range g.Destinations {
			labels[o.ID] = o.Label
		}
		for _, o := range g.Templates {
			labels[o.ID] = o.Label
		}
	}
	var lines []batchDirectoryLine
	for _, body := range out["rules"].([]map[string]any) {
		row := batchDirectoryLine{id: body["id"].(string), kind: "self", source: body["source"].(string), template: body["template"].(string), off: body["disabled"].(bool), locked: body["readonly"].(bool), name: body["name"].(string), port: body["port"].(int), groups: body["groups"].([]string), phase: body["phase"].(string), body: body}
		if row.locked {
			row.kind = "managed"
		}
		if u, ok := body["usage"].(selfUsage); ok {
			row.usage = u.RX + u.TX
		}
		row.entries, _ = body["endpoints"].([]string)
		row.terms = fmt.Sprint(row.name, " ", row.port, " ", labels[row.source], " ", labels[row.template], " ", labels[body["destination"].(string)], " ", row.groups, " ", row.entries, " ", body["target_host"], ":", body["target_port"], " ", body["targets"])
		row.star = stars[refs[row.id]]
		body["star"] = row.star
		lines = append(lines, row)
	}
	for _, v := range cur.Catalog.Services {
		id := selfHandle(account, "directory", logicalIdentity(v))
		if refs[id] == "" {
			continue
		}
		kind := "subscription"
		if strings.HasPrefix(v.Owner, "metered-") {
			kind = "metered"
		}
		star := stars[refs[id]]
		lines = append(lines, batchDirectoryLine{id: id, kind: kind, name: v.Name, terms: v.Name, off: v.Disabled, locked: true, star: star, body: map[string]any{"id": id, "name": v.Name, "disabled": v.Disabled, "readonly": true, "business": kind, "star": star}})
	}
	// Group membership is already on each returned row.
	gs := slices.Clone(rec.Groups)
	for i := range gs {
		gs[i].Rules = nil
	}
	out["groups"] = gs
	order := "catalog"
	if rec.Layout != nil {
		order = rec.Layout.Sort
	}
	return lines, order, out, nil
}
func (q batchDirectoryQuery) project(tx *sql.Tx, who string, revision int64, all []batchDirectoryLine, order string, out map[string]any) error {
	key := "directory/order/" + who + "/" + q.Kind
	var saved []string
	if e := tgLoad(tx, key, &saved); e != nil {
		return e
	}
	rank := map[string]int{}
	for i, id := range saved {
		rank[id] = i + 1
	}
	words := strings.Fields(strings.ToLower(q.Query))
	selected := map[string]bool{}
	for _, id := range q.IDs {
		selected[id] = true
	}
	if who != "admin" && len(selected) > 0 {
		valid := []string{}
		for _, r := range all {
			if selected[r.id] {
				valid = append(valid, r.id)
			}
		}
		out["valid_ids"] = valid
	}
	rows := make([]batchDirectoryLine, 0, len(all))
	for _, r := range all {
		if q.Kind != "" && r.kind != q.Kind || q.Owner != "" && r.owner != q.Owner || q.Template != "" && r.template != q.Template || q.Source != "" && r.source != q.Source || q.Entry != "" && !slices.Contains(r.entries, q.Entry) {
			continue
		}
		if q.Group == "ungrouped" && len(r.groups) > 0 || q.Group != "" && q.Group != "ungrouped" && !slices.Contains(r.groups, strings.TrimPrefix(q.Group, "g:")) {
			continue
		}
		if q.State == "on" && r.off || q.State == "off" && !r.off || q.State == "protected" && !r.locked || q.State == "star" && !r.star || q.State == "selected" && !selected[r.id] {
			continue
		}
		if q.Action == "fetch" && !selected[r.id] {
			continue
		}
		if len(words) > 0 {
			terms := strings.ToLower(r.terms)
			if slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(terms, w) }) {
				continue
			}
		}
		rows = append(rows, r)
	}
	slices.SortStableFunc(rows, func(a, b batchDirectoryLine) int {
		switch order {
		case "port":
			return cmp.Compare(a.port, b.port)
		case "usage":
			return cmp.Compare(b.usage, a.usage)
		case "name":
			return cmp.Compare(a.name, b.name)
		case "phase":
			return cmp.Compare(a.phase, b.phase)
		}
		return cmp.Compare(cmp.Or(rank[a.id], len(saved)+1), cmp.Or(rank[b.id], len(saved)+1))
	})
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.id
	}
	stamp := memberHash([]any{revision, who, q.Kind, ids, saved})
	out["stamp"] = stamp
	out["total"] = len(rows)
	locked := map[string]int{}
	matched := []string{}
	for _, r := range rows {
		if selected[r.id] {
			matched = append(matched, r.id)
		}
		if r.locked {
			locked[r.kind]++
		}
	}
	out["matched"] = matched
	out["locked"] = locked
	switch q.Action {
	case "move":
		if q.Stamp != stamp || order != "catalog" || len(words) > 0 || q.Group != "" || q.Owner != "" || q.Template != "" || q.Entry != "" || q.State != "" || q.Source != "" {
			return problem(409, "请清除分类以外的筛选，使用手工顺序并刷新目录")
		}
		from := slices.Index(ids, q.Move)
		if from < 0 || q.Position < 1 || q.Position > len(rows) {
			return problem(422, "请选择有效的线路与目标位置")
		}
		ids = slices.Delete(ids, from, from+1)
		ids = slices.Insert(ids, q.Position-1, q.Move)
		if e := persist.Save(tx, key, ids); e != nil {
			return e
		}
		return audit(tx, who, "directory_move", fmt.Sprintf("%s/%s %d", q.Kind, q.Move, q.Position))
	case "select":
		chosen := []string{}
		for _, r := range rows {
			if !r.locked {
				chosen = append(chosen, r.id)
			}
		}
		out["ids"] = chosen
		delete(out, "rules")
		return nil
	case "fetch":
		if len(q.IDs) > 5000 || len(q.IDs) != len(rows) {
			return problem(409, "选择已过期或超过 5000 条，请重新选择")
		}
	case "page":
		q.Page = min(q.Page, max(0, len(rows)-1)/q.Size)
		out["page"] = q.Page
		start := q.Page * q.Size
		rows = rows[start:min(start+q.Size, len(rows))]
	default:
		return problem(400, "请核对目录操作")
	}
	result := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		result = append(result, r.body)
	}
	out["rules"] = result
	return nil
}

// Paid services have no customer editing capability. Directory actions use
// a per-account opaque reference and never synthesize a self-service grant.
func directoryRefs(tx *sql.Tx, cur snapshot, account string, rec selfRecord) (map[string]string, error) {
	owned, e := ownedRuleSet(tx, cur, account)
	if e != nil {
		return nil, e
	}
	out := map[string]string{}
	for _, v := range cur.Catalog.Services {
		key := logicalIdentity(v)
		if !owned[key] {
			continue
		}
		id := selfHandle(account, "directory", key)
		if rec.owns(account, v) {
			id = v.ID
		}
		out[id] = key
	}
	return out, nil
}
func starKey(account string) string { return "directory/stars/" + identity.Hash(account) }
func updateDirectoryStar(tx *sql.Tx, cmd selfCommand) error {
	var enabled bool
	var sponsor sql.NullString
	if err := tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", cmd.Account).Scan(&enabled, &sponsor); err != nil || !enabled {
		return problem(409, "账户不可用")
	}
	cur, e := current(tx)
	if e != nil {
		return e
	}
	rec, e := selfLoad(tx, cmd.Account)
	if e != nil {
		return e
	}
	refs, e := directoryRefs(tx, cur, cmd.Account, rec)
	if e != nil {
		return e
	}
	if refs[cmd.ID] == "" {
		return problem(409, "线路归属已变化")
	}
	stars := map[string]bool{}
	if e = tgLoad(tx, starKey(cmd.Account), &stars); e != nil {
		return e
	}
	stars[refs[cmd.ID]] = cmd.Action == "star"
	next := map[string]bool{}
	for _, key := range refs {
		if stars[key] {
			next[key] = true
		}
	}
	return persist.Save(tx, starKey(cmd.Account), next)
}
