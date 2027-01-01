package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func init() { register(module{App: "commerce", Routes: (*Server).selfRoutes, Run: selfRun}) }

// IDs in grants are administrator-only. The portal uses per-account opaque
// handles and operator-selected public aliases, including in the editor.
type selfOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}
type selfRecord struct {
	ManualReview int64                   `json:",omitempty"`
	DisplayDates map[string]time.Time    `json:",omitempty"`
	ManualEpoch  string                  `json:",omitempty"`
	Baselines    map[string]selfBaseline `json:",omitempty"`
	History      map[string]string       `json:",omitempty"`

	Groups       []selfGroup       `json:",omitempty"`
	Layout       *selfLayout       `json:",omitempty"`
	LastBatch    []selfBatchResult `json:",omitempty"`
	LastBatchJob string            `json:",omitempty"`

	Pending *selfGrantTransition  `json:",omitempty"`
	Sources map[string]selfSource `json:",omitempty"`
	Grant   selfGrant
	Version int64
	Binding string
	Owned   map[string]bool
	Job     string
}

func selfLoad(db persist.DB, account string) (selfRecord, error) {
	var rec selfRecord
	err := persist.Load(db, "selfservice/"+account, &rec)
	if errors.Is(err, sql.ErrNoRows) {
		return selfRecord{}, nil
	}
	if err == nil && rec.Pending != nil {
		j, e := read[spec.Job](db, "SELECT body FROM jobs WHERE id=?", rec.Job)
		if e != nil {
			return selfRecord{}, e
		}
		switch j.Status {
		case "succeeded":
			if rec.Pending.FrontAt > 0 {
				src := rec.Sources[rec.Pending.Source]
				if src.ID == "" || src.Grant.IX == nil {
					return selfRecord{}, errors.New("纯 IX 授权已丢失")
				}
				src.Fronts, src.FrontAt = rec.Pending.Fronts, rec.Pending.FrontAt
				src.Version++
				rec.Sources[src.ID] = src
			} else if rec.Pending.Source != "" {
				rec.setEpoch(rec.Pending.Source, rec.Pending.Epoch)
			} else {
				rec.Grant = rec.Pending.Grant
				rec.Binding = rec.Pending.Binding
			}
			rec.Pending = nil
		case "failed":
			rec.Pending = nil
		}
	}
	return rec, err
}
func (rec selfRecord) owns(account string, v spec.Service) bool {
	return rec.Owned[v.ID] && strings.HasPrefix(v.ID, "ss-") && v.Owner == "selfservice-"+account
}
func selfHandle(account, kind, id string) string {
	return identity.Hash(account + "/" + kind + "/" + id)[:32]
}
func selfFind(options []selfOption, account, kind, handle string) string {
	for _, o := range options {
		if selfHandle(account, kind, o.ID) == handle {
			return o.ID
		}
	}
	return ""
}
func selfName(v string) bool {
	return commerceText(v, 60) && strings.TrimSpace(v) == v && strings.IndexFunc(v, unicode.IsControl) < 0
}

// Freeze every referenced resource, including intermediate hops and vendor
// mappings. An unrelated catalog revision does not invalidate the grant.
func selfBinding(c spec.Catalog, g selfGrant) string {
	if g.TargetGroup != "" && !slices.ContainsFunc(c.AccessGroups, func(v spec.AccessGroup) bool { return v.ID == g.TargetGroup }) {
		return ""
	}
	if len(g.Templates) == 0 || len(g.Destinations) == 0 && g.mode() != "custom" {
		return ""
	}
	templates := map[string]spec.Template{}
	destinations := map[string]spec.Destination{}
	nodes := map[string]spec.Node{}
	mappings := map[string]spec.Mapping{}
	for _, t := range c.Templates {
		templates[t.ID] = t
	}
	for _, d := range c.Destinations {
		destinations[d.ID] = d
	}
	for _, n := range c.Nodes {
		nodes[n.ID] = n
	}
	for _, m := range c.Mappings {
		mappings[m.ID] = m
	}
	parts := map[string]any{}
	if g.extended() {
		g.Enabled = false
		parts["policy"] = g
	}
	addNode := func(id string) { parts["n/"+id] = nodes[id] }
	for _, o := range g.Templates {
		t, ok := templates[o.ID]
		if !ok || !selfName(o.Label) || parts["t/"+o.ID] != nil {
			return ""
		}
		parts["t/"+o.ID] = t
		for _, p := range t.Paths {
			addNode(p.Entry)
			for _, group := range p.HopCandidates {
				for _, hop := range group {
					addNode(hop)
				}
			}
			for _, id := range p.Hops {
				addNode(id)
			}
			if p.Mapping != "" {
				parts["m/"+p.Mapping] = mappings[p.Mapping]
			}
		}
		if t.Policy != nil {
			for _, id := range t.Policy.Exits {
				addNode(id)
			}
		}
	}
	for _, o := range g.Destinations {
		d, ok := destinations[o.ID]
		if !ok || !selfName(o.Label) || parts["d/"+o.ID] != nil {
			return ""
		}
		parts["d/"+o.ID] = d
	}
	b, err := json.Marshal(parts)
	if err != nil {
		return ""
	}
	return identity.Hash(string(b))
}

func selfAllowed(g selfGrant, v spec.Service) bool {
	return v.Port >= g.First && v.Port <= g.Last &&
		slices.ContainsFunc(g.Templates, func(o selfOption) bool { return o.ID == v.TemplateID }) &&
		(v.DestinationID == "" && g.mode() != "fixed" && v.Self != nil && v.Self.Mode == "custom" ||
			v.DestinationID != "" && g.mode() != "custom" && slices.ContainsFunc(g.Destinations, func(o selfOption) bool { return o.ID == v.DestinationID }))
}

func (s *Server) selfRead(r *http.Request, admin bool) (any, error) {
	var result any
	err := s.db.Update(func(tx *sql.Tx) error {
		account := r.URL.Query().Get("account")
		if !admin {
			uid, err := commercePrincipal(tx, r)
			if err != nil {
				return err
			}
			if account != "" && account != uid {
				return problem(401, "登录状态已变更")
			}
			account = uid
		} else if account != "" {
			var enabled bool
			var sponsor sql.NullString
			if err := tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", account).Scan(&enabled, &sponsor); err != nil {
				return err
			}
		}
		cur, err := current(tx)
		if err != nil {
			return err
		}
		if admin && account == "" {
			rows, err := tx.Query("SELECT id,email,enabled,invite,sponsor,cents,created FROM commerce_accounts ORDER BY rowid DESC")
			if err != nil {
				return err
			}
			defer rows.Close()
			accounts := []map[string]any{}
			for rows.Next() {
				var id, email string
				var enabled bool
				var invite, sponsor, cents, created any
				if err = rows.Scan(&id, &email, &enabled, &invite, &sponsor, &cents, &created); err != nil {
					return err
				}
				accounts = append(accounts, map[string]any{"id": id, "email": email, "enabled": enabled})
			}
			if err = rows.Err(); err != nil {
				return err
			}
			ts, ds := []selfOption{}, []selfOption{}
			for _, t := range cur.Catalog.Templates {
				ts = append(ts, selfOption{t.ID, t.Name + " · " + t.Protocol})
			}
			for _, d := range cur.Catalog.Destinations {
				ds = append(ds, selfOption{d.ID, d.Name})
			}
			var groups []selfOption
			for _, g := range cur.Catalog.AccessGroups {
				groups = append(groups, selfOption{g.ID, g.Name})
			}
			result = map[string]any{"accounts": accounts, "templates": ts, "destinations": ds, "access_groups": groups, "revision": cur.Revision}
			return nil
		}
		rec, err := selfLoad(tx, account)
		if err != nil {
			return err
		}
		if r.URL.Query().Get("availability") == "1" {
			if !admin && !allowSelfRequest(account) {
				return problem(429, "请求过于频繁，请稍后再试")
			}
			result, err = selfAvailable(cur, account, rec, admin, r.URL.Query())
			return err
		}
		result, err = selfState(tx, cur, account, rec, admin)
		return err
	})
	return result, err
}

func (s *Server) selfRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /selfservice", func(r *http.Request) (any, error) { return s.selfRead(r, true) })
	s.adminRoute(mux, "POST /selfservice", func(r *http.Request) (any, error) { return s.selfWrite(r, true) })
	mux.HandleFunc("GET /api/v2/portal/selfservice", func(w http.ResponseWriter, r *http.Request) {
		result, err := s.selfRead(r, false)
		write(w, result, err)
	})
	mux.HandleFunc("POST /api/v2/portal/selfservice", func(w http.ResponseWriter, r *http.Request) {
		if _, err := commercePrincipal(s.db, r); err != nil {
			write(w, nil, err)
			return
		}
		typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if typ != "application/json" {
			write(w, nil, problem(415, "需发送 application/json"))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
		result, err := s.selfWrite(r, false)
		write(w, result, err)
	})
}

// Called from authorizeRemoval for ordinary previews and history restores.
// A stale revision must never recreate, retarget or revive a reclaimed rule.
func guardSelfService(_ persist.DB, actor string, old, next spec.Catalog) error {
	if strings.HasPrefix(actor, "selfservice:portal:") || strings.HasPrefix(actor, "selfservice:admin:") {
		return nil
	}
	before := map[string]spec.Service{}
	for _, v := range old.Services {
		before[v.ID] = v
	}
	protected := func(v spec.Service) bool {
		return strings.HasPrefix(v.ID, "ss-") && strings.HasPrefix(v.Owner, "selfservice-")
	}
	denied := problem(409, "自助规则请在「自助转发」管理，变更资源前请先停用相关规则")
	var used selfGrant
	templates, destinations := map[string]bool{}, map[string]bool{}
	for _, v := range next.Services {
		prior := before[v.ID]
		delete(before, v.ID)
		if !protected(v) && !protected(prior) {
			if v.Self != nil {
				return denied
			}
			continue
		}
		if v.Disabled && v.DestinationID != "" {
			prior.Target = v.Target
		}
		if !reflect.DeepEqual(v, prior) {
			return denied
		}
		if !v.Disabled {
			if !templates[v.TemplateID] {
				used.Templates = append(used.Templates, selfOption{v.TemplateID, "t"})
				templates[v.TemplateID] = true
			}
			if v.DestinationID != "" && !destinations[v.DestinationID] {
				used.Destinations = append(used.Destinations, selfOption{v.DestinationID, "d"})
				destinations[v.DestinationID] = true
			}
		}
	}
	for _, v := range before {
		if protected(v) {
			return denied
		}
	}
	if len(used.Templates) > 0 {
		if len(used.Destinations) == 0 {
			used.DestinationMode = "custom"
		}
		if binding := selfBinding(old, used); binding == "" || binding != selfBinding(next, used) {
			return denied
		}
	}
	return nil
}
