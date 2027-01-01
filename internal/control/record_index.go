package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/evidence"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type auditBinding struct {
	listener spec.Listener
	choices  map[string]evidence.Path
	shared   bool
}
type recordIndex struct {
	revision    int64
	byListener  map[string]*auditBinding
	allocations []evidence.Path
}

// Resolve only against the deployed version. A listener ID survives many
// edits and may be shared by multiple paying services on a transit Node.
func recordProjection(db persist.DB, cur snapshot) (*recordIndex, error) {
	idx := &recordIndex{revision: cur.Revision, byListener: make(map[string]*auditBinding)}
	for _, l := range cur.Plan.Listeners {
		idx.byListener[l.ID] = &auditBinding{listener: l, choices: map[string]evidence.Path{}}
	}
	owners, err := sourceOwnerIndex(db, cur)
	if err != nil {
		return nil, err
	}
	services := map[string]spec.Service{}
	templates := map[string]spec.Template{}
	for _, t := range cur.Catalog.Templates {
		templates[t.ID] = t
	}
	for _, v := range cur.Catalog.Services {
		services[v.ID] = v
	}
	plans := map[string]string{}
	sub, err := db.Query("SELECT account,plan,service,expires FROM commerce_subscriptions WHERE ?='' OR account=? ORDER BY expires DESC", "", "")
	if err != nil {
		return nil, err
	}
	for sub.Next() {
		var account, plan, id string
		var expires int64
		if err = sub.Scan(&account, &plan, &id, &expires); err != nil {
			sub.Close()
			return nil, err
		}
		plans[account+"/"+id] = plan
	}
	if err = sub.Err(); err != nil {
		return nil, err
	}
	sub.Close()
	for _, r := range cur.Plan.Routes {
		if len(r.ListenerIDs) == 0 {
			continue
		}
		entry := idx.byListener[r.ListenerIDs[0]]
		if entry == nil {
			continue
		}
		v := services[r.ServiceID]
		account, e := owners.account(db, r.ServiceID, r.ListenerIDs[0], r.Entry)
		if e != nil {
			return nil, e
		}
		p := evidence.Path{Entry: r.Entry, Public: r.Endpoint, Service: r.ServiceID, Label: v.Name, Template: v.TemplateID, Account: account, Protocol: entry.listener.Protocol, Target: r.Target}
		if v.Self != nil {
			p.Fronts = v.Self.Fronts
			if account == "" && owners.self[v.ID] != "" {
				who := owners.self[v.ID]
				rec, e := selfLoad(db, who)
				if e != nil {
					return nil, e
				}
				if rec.History[v.ID] == v.Self.Source && v.Self.Source != "" {
					p.Account = who
				}
			}
			if p.Account != "" {
				p.Subscription = v.Self.Source
			}
		} else if p.Account != "" {
			p.Subscription = v.ID
		}
		if p.Account != "" {
			p.Plan = plans[p.Account+"/"+p.Subscription]
		}
		addTransit := func(id string, path evidence.Path) {
			x := idx.byListener[id]
			if x == nil || x == entry {
				return
			}
			if old, ok := x.choices[""]; ok && (old.Service != path.Service || old.Entry != path.Entry || old.IX != path.IX) {
				x.shared = true
			}
			x.choices[""] = path
		}
		if len(r.Exits) > 0 {
			for _, b := range r.Exits {
				branch := p
				branch.IX, branch.IXEndpoint, branch.Mapping = b.NodeID, b.Endpoint, b.Mapping
				entry.choices[b.ListenerID] = branch
				idx.allocations = append(idx.allocations, branch)
				addTransit(b.ListenerID, branch)
				for _, id := range b.ListenerIDs {
					addTransit(id, branch)
				}
			}
			for _, id := range r.ListenerIDs[1:] {
				if x := idx.byListener[id]; x != nil && !slices.ContainsFunc(r.Exits, func(b spec.ExitBranch) bool { return b.ListenerID == id }) {
					addTransit(id, p)
				}
			}
		} else {
			for _, path := range templates[v.TemplateID].Paths {
				if path.Entry == r.Entry {
					p.Mapping = path.Mapping
					break
				}
			}
			if len(r.ListenerIDs) > 1 {
				if x := idx.byListener[r.ListenerIDs[1]]; x != nil {
					p.IX = x.listener.NodeID
				}
			}
			if len(r.Via) > 0 {
				p.IXEndpoint = r.Via[0]
			}
			entry.choices[""] = p
			idx.allocations = append(idx.allocations, p)
			for _, id := range r.ListenerIDs[1:] {
				addTransit(id, p)
			}
		}
	}
	return idx, nil
}

func (idx *recordIndex) attribute(row *evidence.Row) {
	e := row.Event
	b := idx.byListener[e.Listener]
	if b == nil || b.listener.NodeID != row.Node || b.listener.Protocol != "both" && b.listener.Protocol != e.Protocol {
		row.Note = "监听与上报版本不匹配，归属未确认"
		return
	}
	row.Driver, row.Role = b.listener.Driver, b.listener.Role
	if b.shared {
		row.Note = "共享中转，请按相邻连接地址和时段核对"
		return
	}
	if path, ok := b.choices[e.Branch]; ok {
		row.Paths = []evidence.Path{path}
		return
	}
	if e.Branch == "" && b.listener.Role == "entry" {
		for _, p := range b.choices {
			p.IX = ""
			p.IXEndpoint = ""
			p.Mapping = ""
			row.Paths = []evidence.Path{p}
			break
		}
	}
	if e.Branch != "" || e.Phase == "open" || e.Phase == "closed" {
		row.Note = "未能确认实际分支"
	}
}

// Small bounded cache for late Node batches. The primary DB is never held
// while the local archive writes. A rolled-back preview is never looked up
// by searching for a similar port in the current catalog.
func (s *Server) recordLookup(rev int64) (*recordIndex, error) {
	svc := &s.records
	svc.cacheMu.Lock()
	defer svc.cacheMu.Unlock()
	for _, idx := range svc.cache {
		if idx.revision == rev {
			return idx, nil
		}
	}
	cur, err := read[snapshot](s.db, "SELECT body FROM versions WHERE revision=?", rev)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	idx, e := recordProjection(s.db, cur)
	if e != nil {
		return nil, e
	}
	svc.cache = append([]*recordIndex{idx}, svc.cache...)
	svc.cache = svc.cache[:min(len(svc.cache), 4)]
	return idx, nil
}

func (s *Server) recordHistory(a *evidence.Archive, c *recordPolicy) error {
	svc := &s.records
	svc.history.Lock()
	defer svc.history.Unlock()
	if svc.policy.Load() != c {
		return nil
	}
	// A durable close marker makes a stop/restart or a delayed remote
	// write idempotent. A new projection can never precede this step.
	if w := c.Previous; w != nil && svc.lastClosed != w.Epoch {
		key := w.Epoch + "-closed"
		var cursor int64
		if err := a.LoadCursor("revision/"+key, &cursor); errors.Is(err, sql.ErrNoRows) {
			if err = a.Bindings(key, w.Base, w.End, nil); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		svc.lastClosed = w.Epoch
	}
	if !c.Enabled {
		return nil
	}
	var rev int64
	if err := a.LoadCursor("revision/"+c.Epoch, &rev); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if rev == 0 {
		rev = max(0, c.Base-1)
	}
	rows, e := s.db.Query("SELECT revision,summary FROM versions WHERE revision>? ORDER BY revision LIMIT 16", rev)
	if e != nil {
		return e
	}
	var history []spec.History
	for rows.Next() {
		var body []byte
		var v spec.History
		if e = rows.Scan(&v.Revision, &body); e == nil {
			e = json.Unmarshal(body, &v)
		}
		if e != nil {
			rows.Close()
			return e
		}
		history = append(history, v)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	rows.Close()
	for _, h := range history {
		idx, err := s.recordLookup(h.Revision)
		if err != nil {
			return err
		}
		if idx == nil {
			continue
		}
		paths := slices.DeleteFunc(slices.Clone(idx.allocations), func(p evidence.Path) bool {
			return !c.allows(p.Entry) && !c.allows(p.IX) || len(c.Services) > 0 && !slices.Contains(c.Services, p.Service)
		})
		if err = a.Bindings(c.Epoch, h.Revision, max(c.Began, h.CreatedAt.UnixMilli()), paths); err != nil {
			return err
		}
	}
	// Mirror management actions only from explicit activation. A cursor
	// avoids copying the entire long-lived events table on each refresh.
	var seq int64
	key := "events/" + c.Epoch
	if e = a.LoadCursor(key, &seq); errors.Is(e, sql.ErrNoRows) {
		seq = c.After
	} else if e != nil {
		return e
	}
	events, e := s.db.Query("SELECT seq,at,actor,action,object FROM events WHERE seq>? ORDER BY seq LIMIT 500", seq)
	if e != nil {
		return e
	}
	var entries []evidence.Row
	for events.Next() {
		var when string
		row := evidence.Row{Kind: "change"}
		if e = events.Scan(&seq, &when, &row.Actor, &row.Action, &row.Object); e != nil {
			events.Close()
			return e
		}
		at, _ := time.Parse(time.RFC3339Nano, when)
		row.At = at.UnixMilli()
		row.Received = time.Now().UnixMilli()
		if strings.HasPrefix(row.Action, "dispatch_") {
			row.Kind = "dispatch"
		}
		entries = append(entries, row)
	}
	if e = events.Err(); e != nil {
		return e
	}
	events.Close()
	if len(entries) == 0 {
		return nil
	}
	return a.Cursor(key, seq, entries)
}
