package control

import (
	"encoding/hex"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const externalServiceTTL = 45 * time.Second

type externalServiceSnapshot struct {
	seen     time.Time
	invalid  bool
	profiles map[string]spec.ExternalServiceStatus
}

func externalServiceDigest(v string) bool {
	if len(v) != 64 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

func validExternalService(p spec.ExternalServiceStatus) bool {
	if !spec.WireGuardName(p.Name) || !externalServiceDigest(p.Grant) || !externalServiceDigest(p.Version) ||
		(p.Protocol != "both" && p.Protocol != "tcp" && p.Protocol != "udp") || p.Active < 0 || p.Active > spec.MaxServices {
		return false
	}
	switch p.Health {
	case "unchecked", "conflict":
		return true
	case "unknown", "tcp_open", "tcp_failed":
		return p.Protocol != "udp"
	}
	return false
}

// Called under Server.mu only after a successful authenticated heartbeat.
// Never persist diagnostics in NodeStatus (which has other API consumers).
// A malformed update clears the old snapshot without blocking assignments.
func (s *Server) externalServiceExchange(r spec.Report, reply *spec.Reply) {
	reply.Features = append(reply.Features, spec.ExternalServiceFeature)
	id := r.Status.ID
	if !slices.Contains(r.Status.Drivers, spec.ExternalServiceFeature) {
		delete(s.externalServices, id)
		return
	}
	report := r.ExternalServices
	if report == nil {
		return
	}
	delete(s.externalServices, id)
	now := time.Now().UTC()
	if report.Invalid && len(report.Profiles) != 0 || !report.Invalid && len(report.Profiles) == 0 || len(report.Profiles) > spec.MaxExternalServices {
		return
	}
	snap := externalServiceSnapshot{seen: now, invalid: report.Invalid, profiles: make(map[string]spec.ExternalServiceStatus, len(report.Profiles))}
	for _, p := range report.Profiles {
		if !validExternalService(p) || snap.profiles[p.Name].Name != "" {
			return
		}
		snap.profiles[p.Name] = p
	}
	if s.externalServices == nil {
		s.externalServices = map[string]externalServiceSnapshot{}
	}
	if len(s.externalServices) >= 1000 {
		maps.DeleteFunc(s.externalServices, func(_ string, v externalServiceSnapshot) bool { return now.Sub(v.seen) > externalServiceTTL })
		if len(s.externalServices) >= 1000 {
			return
		}
	}
	s.externalServices[id] = snap
}

type externalServiceNode struct {
	ID    string     `json:"id"`
	Name  string     `json:"name"`
	State string     `json:"state"`
	Seen  *time.Time `json:"seen,omitempty"`
}

func (s *Server) externalNode(db persist.DB, node spec.Node) (externalServiceNode, error) {
	st, err := status(db, node.ID)
	out := externalServiceNode{ID: node.ID, Name: node.Name}
	if err != nil {
		return out, err
	}
	snap := s.externalServices[node.ID]
	switch {
	case !st.Online:
		out.State = "offline"
	case st.Diverged:
		out.State = "diverged"
	case !slices.Contains(st.Drivers, spec.ExternalServiceFeature) || snap.seen.IsZero():
		out.State = "unreported"
	case time.Since(snap.seen) > externalServiceTTL:
		out.State = "stale"
	case snap.invalid || !slices.Contains(st.Drivers, "external"):
		out.State = "invalid"
	default:
		out.State = "ready"
	}
	if !snap.seen.IsZero() && st.Enrolled {
		out.Seen = &snap.seen
	}
	return out, nil
}

// Public projection for the primary administrator. In particular the grant
// and opaque version are never sent to the browser or written to the audit log.
type externalServiceProfile struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Health   string `json:"health"`
	Active   int    `json:"active"`
	Changed  bool   `json:"changed"`
}

type externalServiceLine struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Profile   string `json:"profile"`
	Protocol  string `json:"protocol"`
	Entries   int    `json:"entries"`
	Disabled  bool   `json:"disabled"`
	Protected bool   `json:"protected"`
	Matches   bool   `json:"matches"`
}

type externalServiceDirectory struct {
	Revision int64                    `json:"revision"`
	Node     string                   `json:"node"`
	Nodes    []externalServiceNode    `json:"nodes"`
	Profiles []externalServiceProfile `json:"profiles"`
	Services []externalServiceLine    `json:"services"`
}

func externalServiceTemplates(c spec.Catalog) map[string]spec.Template {
	templates := map[string]spec.Template{}
	for _, t := range c.Templates {
		if t.Driver == "external" {
			templates[t.ID] = t
		}
	}
	return templates
}

func (p externalServiceSnapshot) matches(t spec.Template, v spec.Service) bool {
	row, ok := p.profiles[t.ExternalProfile]
	if !ok || t.Protocol != row.Protocol || v.Targets != nil {
		return false
	}
	target, err := planner.CanonicalTarget(v.Target)
	return err == nil && row.Grant == spec.ExternalServiceGrant(t.ExternalProfile, t.Protocol, target)
}

// Return one Node's profiles at a time. Include catalog references even
// when the file has disappeared, so a stop remains available for recovery.
func (s *Server) externalServiceDirectory(r *http.Request) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	c := cur.Catalog
	out := externalServiceDirectory{Revision: cur.Revision, Nodes: []externalServiceNode{}, Profiles: []externalServiceProfile{}, Services: []externalServiceLine{}}
	templates := externalServiceTemplates(c)
	used := map[string]bool{}
	for _, t := range templates {
		for _, path := range t.Paths {
			used[path.Entry] = true
		}
	}
	want := r.URL.Query().Get("node")
	var snap externalServiceSnapshot
	for _, n := range c.Nodes {
		if _, ok := s.externalServices[n.ID]; !ok && !used[n.ID] {
			continue
		}
		node, err := s.externalNode(s.db, n)
		if err != nil {
			return nil, err
		}
		out.Nodes = append(out.Nodes, node)
		if n.ID == want || want == "" && out.Node == "" {
			out.Node = n.ID
			if node.State == "ready" {
				snap = s.externalServices[n.ID]
			}
		}
	}
	if out.Node == "" {
		if want != "" {
			return nil, problem(404, "节点已移除或未登记外置服务")
		}
		return out, nil
	}
	for _, name := range slices.Sorted(maps.Keys(snap.profiles)) {
		p := snap.profiles[name]
		out.Profiles = append(out.Profiles, externalServiceProfile{p.Name, p.Protocol, p.Health, p.Active, p.Changed})
	}
	available, err := staffServices(s.db, c)
	if err != nil {
		return nil, err
	}
	maps.DeleteFunc(templates, func(_ string, t spec.Template) bool {
		return !slices.ContainsFunc(t.Paths, func(path spec.Path) bool { return path.Entry == out.Node })
	})
	for _, v := range c.Services {
		t, ok := templates[v.TemplateID]
		if !ok {
			continue
		}
		_, ordinary := available[v.ID]
		out.Services = append(out.Services, externalServiceLine{
			ID: v.ID, Name: v.Name, Profile: t.ExternalProfile, Protocol: t.Protocol, Entries: len(t.Paths),
			Disabled: v.Disabled, Protected: !ordinary, Matches: snap.matches(t, v),
		})
	}
	return out, nil
}
