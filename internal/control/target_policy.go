package control

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	targetPolicyKey = "target-policy/v1"
	targetStopsKey  = "target-policy/stops/v1"
	targetLimit     = 4096
)

// The deny list is independent of the catalog history. A configuration
// rollback must pass the current policy and cannot roll the policy back.
type targetPolicy struct {
	DisabledMethods []string `json:"disabled_methods,omitempty"`
	Version         int64    `json:"version"`
	Targets         []string `json:"targets"`
	Automatic       bool     `json:"automatic"`
	Managed         bool     `json:"managed"`
}

func canonicalTargets(raw []string) ([]string, error) {
	if raw == nil || len(raw) > targetLimit {
		return nil, problem(422, "请明确提交禁止目标列表，最多 4096 项，清空请提交空列表")
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for i, value := range raw {
		addr, err := planner.CanonicalTarget(strings.TrimSpace(value))
		if err != nil {
			return nil, problem(422, fmt.Sprintf("第 %d 项无效，请填写域名或 IP 和端口，IPv6 请加方括号", i+1))
		}
		if seen[addr] {
			return nil, problem(422, fmt.Sprintf("第 %d 项与已有目标重复 · %s", i+1, addr))
		}
		seen[addr] = true
		out = append(out, addr)
	}
	slices.Sort(out)
	return out, nil
}

func loadTargetPolicy(db persist.DB) (targetPolicy, error) {
	var p targetPolicy
	err := persist.Load(db, targetPolicyKey, &p)
	if errors.Is(err, sql.ErrNoRows) {
		return targetPolicy{Targets: []string{}}, nil
	}
	if err != nil {
		return p, err
	}
	if normalized, err := canonicalTargets(p.Targets); err != nil || p.Version < 1 || !slices.Equal(normalized, p.Targets) || p.Managed && !p.Automatic {
		return p, errors.New("全局禁止转发目标配置无效")
	}
	return p, validateStoredMethods(p)
}

type targetHit struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
}

// ResolveCatalog materializes destination references but the catalog can
// retain the original spelling of direct targets and pool addresses.
type targetIndex struct {
	answers      map[string][]string
	blocked      map[string]bool
	destinations map[string]string
	mappings     map[string][]targetHit
}

func indexTargets(c spec.Catalog, targets []string) targetIndex {
	idx := targetIndex{answers: map[string][]string{}, blocked: map[string]bool{}, destinations: map[string]string{}, mappings: map[string][]targetHit{}}
	for _, addr := range targets {
		idx.blocked[addr] = true
		if _, port, e := net.SplitHostPort(addr); e == nil {
			idx.answers[port] = append(idx.answers[port], addr)
		}
	}
	for _, d := range c.Destinations {
		idx.destinations[d.ID] = d.Target
	}
	via := map[string]string{}
	for _, m := range c.Mappings {
		if addr, err := planner.CanonicalTarget(m.Endpoint); err == nil && idx.blocked[addr] {
			via[m.ID] = addr
		}
	}
	if len(via) != 0 {
		for _, t := range c.Templates {
			seen := map[string]bool{}
			for _, path := range t.Paths {
				if addr := via[path.Mapping]; addr != "" && !seen[addr] {
					idx.mappings[t.ID] = append(idx.mappings[t.ID], targetHit{"mapping", addr})
					seen[addr] = true
				}
			}
		}
	}
	return idx
}

func (idx targetIndex) hits(s spec.Service) []targetHit {
	var hits []targetHit
	raw := s.Target
	if s.DestinationID != "" {
		raw = idx.destinations[s.DestinationID]
	}
	main, _ := planner.CanonicalTarget(raw)
	if idx.blocked[main] {
		hits = append(hits, targetHit{"primary", main})
	}
	if s.Targets != nil {
		for _, raw := range s.Targets.Addresses {
			if addr, err := planner.CanonicalTarget(raw); err == nil && addr != main && idx.blocked[addr] {
				hits = append(hits, targetHit{"alternate", addr})
			}
		}
	}
	if possible := idx.selfResolutionHit(s); possible != "" {
		hits = append(hits, targetHit{"resolution", possible})
	}
	return append(hits, idx.mappings[s.TemplateID]...)
}

// Reuse the billing guard's projection of the forwarding resources. Hash
// each shared template once, even when thousands of services use it.
func targetBindings(c spec.Catalog) func(spec.Service) string {
	templates := map[string]string{}
	return func(v spec.Service) string {
		if templates[v.TemplateID] == "" {
			templates[v.TemplateID] = meteredBinding(c, spec.Service{TemplateID: v.TemplateID})
		}
		return memberHash([]any{v, templates[v.TemplateID]})
	}
}

// Called both at preview and inside the writer transaction. Keep unrelated
// edits and legitimate stops possible while existing hits await review.
// The error can reach a customer so do not expose private hosts or IDs.
func guardTargetPolicy(db persist.DB, old, next spec.Catalog) error {
	p, err := loadTargetPolicy(db)
	if err != nil {
		return err
	}
	return guardTargetChanges(p, old, next)
}

func guardTargetChanges(p targetPolicy, old, next spec.Catalog) error {
	if err := guardMethodTemplates(old, next, p.DisabledMethods); err != nil {
		return err
	}
	if len(p.Targets) == 0 && len(p.DisabledMethods) == 0 || len(next.Services) == 0 {
		return nil
	}
	before := make(map[string]spec.Service, len(old.Services))
	for _, v := range old.Services {
		before[v.ID] = v
	}
	prior, proposed := p.index(old), p.index(next)
	oldBinding, newBinding := targetBindings(old), targetBindings(next)
	targetError := problem(409, "线路命中全局禁止转发目标，请更换主目标、备用目标或商家映射，或联系管理员")
	for _, v := range next.Services {
		hits := proposed.hits(v)
		if len(hits) == 0 {
			continue
		}
		denied := targetError
		if slices.ContainsFunc(hits, func(h targetHit) bool { return h.Kind == "method" }) {
			denied = problem(409, "所选转发方式已全局停用，请更换线路模板或联系管理员")
		}
		prev, ok := before[v.ID]
		if !ok {
			return denied
		}
		if v.Disabled {
			prev.Disabled = true
			// A managed stop additionally records who paused the rule.
			// A stop may add reasons but must not silently clear any.
			if v.Self != nil && prev.Self != nil && !slices.ContainsFunc(prev.Self.Stops, func(reason string) bool { return !slices.Contains(v.Self.Stops, reason) }) {
				r := *prev.Self
				r.Stops = v.Self.Stops
				prev.Self = &r
			}
			if !reflect.DeepEqual(prev, v) || !slices.Equal(prior.hits(prev), hits) {
				return denied
			}
		} else if prev.Disabled || oldBinding(prev) != newBinding(v) || !slices.Equal(prior.hits(prev), hits) {
			return denied
		}
	}
	return nil
}

// Pending is only intent. No service becomes eligible for restoration until
// its exact job commits. A rejection, cancellation or crash cannot turn a
// manual stop into a policy stop.
type targetStops struct {
	Stopped map[string]string
	// Manual stops (including records from v1) never have an automatic permit.
	Auto     map[string]targetPermit `json:",omitempty"`
	Pending  string
	Services []string
}

func loadTargetStops(db persist.DB) (targetStops, error) {
	var stops targetStops
	err := persist.Load(db, targetStopsKey, &stops)
	if errors.Is(err, sql.ErrNoRows) {
		return targetStops{Stopped: map[string]string{}}, nil
	}
	if err == nil && stops.Stopped == nil {
		err = errors.New("禁止目标停用记录无效")
	}
	return stops, err
}

// Run in commitVersion, including ordinary changes, so ID reuse and edits to
// a stopped service or its forwarding resources invalidate the old approval.
func commitTargetPolicy(tx *sql.Tx, next spec.Catalog, j spec.Job) error {
	stops, err := loadTargetStops(tx)
	if err != nil || j.Actor != targetAutoActor && len(stops.Stopped) == 0 && stops.Pending == "" {
		return err
	}
	confirmed := map[string]bool{}
	if stops.Pending != "" && stops.Pending == j.ID {
		for _, id := range stops.Services {
			confirmed[id] = true
		}
	}
	after := targetStops{Stopped: map[string]string{}, Auto: map[string]targetPermit{}}
	if j.Actor == targetAutoActor {
		run, err := loadTargetRun(tx)
		if err != nil {
			return err
		}
		if run.Job != j.ID || len(run.Steps) == 0 {
			return errors.New("禁止目标作业与联动记录不符")
		}
		for id, step := range run.Steps {
			if step.Action == "stop" {
				confirmed[id] = true
				after.Auto[id] = step.Permit
			}
		}
		if err = run.commitMetered(tx); err != nil {
			return err
		}
	}
	binding := targetBindings(next)
	for _, v := range next.Services {
		if v.Disabled && (confirmed[v.ID] || stops.Stopped[v.ID] != "") {
			key := binding(v)
			if confirmed[v.ID] || stops.Stopped[v.ID] == key {
				after.Stopped[v.ID] = key
				if permit, ok := stops.Auto[v.ID]; ok && !confirmed[v.ID] {
					after.Auto[v.ID] = permit
				}
			}
		}
	}
	if j.Actor != targetAutoActor && stops.Pending == "" && len(stops.Stopped) == len(after.Stopped) {
		return nil
	}
	return persist.Save(tx, targetStopsKey, after)
}
