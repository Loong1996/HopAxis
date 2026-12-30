package control

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Internal records may reference a service, never a bearer credential or raw
// result. Only diagnosisView (numeric aliases and enum results) is public.
type customerDiagnosis struct {
	ID, Account, Service, Binding, Status string
	At                                    int64
	Segments, Failed                      int
	Expires                               int64
	Steps                                 []diagnosisStep
}
type diagnosisStep struct {
	Role    string `json:"role"`
	Index   int    `json:"index"`
	Entry   int    `json:"entry"`
	Branch  int    `json:"branch,omitempty"`
	Target  int    `json:"target,omitempty"`
	Method  string `json:"method"`
	State   string `json:"state"`
	Code    string `json:"code,omitempty"`
	Latency int64  `json:"latency_ms"`
}
type diagnosisView struct {
	ID        string          `json:"id"`
	At        int64           `json:"at"`
	Expires   int64           `json:"expires"`
	Status    string          `json:"status"`
	Steps     []diagnosisStep `json:"steps"`
	Failed    int             `json:"failed"`
	Attempted int             `json:"attempted"`
	Latency   int64           `json:"latency_ms"`
}

func (d *customerDiagnosis) state(now int64) {
	pending, issued, running, bad, timeout := false, false, false, false, false
	d.Segments, d.Failed = len(d.Steps), 0
	for i := range d.Steps {
		x := &d.Steps[i]
		if (x.State == "queued" || x.State == "issued" || x.State == "running") && now >= d.Expires {
			x.State, x.Code = "unavailable", "no_report"
		}
		switch x.State {
		case "queued":
			pending = true
		case "issued":
			issued = true
		case "running":
			running = true
		case "failed", "unavailable":
			bad = true
			d.Failed++
			timeout = timeout || x.Code == "timeout" || x.Code == "no_report" || x.Code == "expired"
		}
	}
	switch {
	case running:
		d.Status = "running"
	case issued:
		d.Status = "issued"
	case pending:
		d.Status = "queued"
	case timeout:
		d.Status = "timeout"
	case bad:
		d.Status = "failed"
	default:
		d.Status = "ok"
	}
}
func (d customerDiagnosis) view() diagnosisView {
	d.state(time.Now().Unix())
	view := diagnosisView{ID: d.ID, At: d.At, Expires: d.Expires, Status: d.Status, Steps: d.Steps}
	var ok int64
	for _, x := range d.Steps {
		if x.Method == "listener" {
			continue
		}
		if x.State == "failed" || x.State == "ok" {
			view.Attempted++
		}
		if x.State == "failed" {
			view.Failed++
		}
		if x.State == "ok" {
			view.Latency += x.Latency
			ok++
		}
	}
	if ok > 0 {
		view.Latency /= ok
	}
	return view
}
func diagnosisKey(id string) string { return "customer-diagnosis/" + identity.Hash(id) }
func (d *customerDiagnosis) save(tx *sql.Tx) error {
	d.state(time.Now().Unix())
	return persist.Save(tx, diagnosisKey(d.ID), d)
}

// Include the exact plan and scoped listener generations. A different
// account, target, endpoint, transport or permission invalidates the old
// receipt. An unrelated catalogue edit need not invalidate the history.
func diagnosisBinding(cur snapshot, v spec.Service) string {
	var paths []spec.Route
	for _, r := range cur.Plan.Routes {
		if r.ServiceID == v.ID {
			paths = append(paths, r)
		}
	}
	return memberHash([]any{v, selfTemplateByID(cur.Catalog, v.TemplateID), paths})
}
func boundDiagnosis(tx *sql.Tx, cur snapshot, rec selfRecord, v spec.Service) (string, error) {
	src := rec.source(selfSourceID(v))
	var nodes []string
	seen := map[string]bool{}
	refs := map[string]bool{}
	for _, r := range cur.Plan.Routes {
		if r.ServiceID == v.ID {
			memberListeners(r, refs)
			for _, branch := range r.Exits {
				for _, id := range branch.ListenerIDs {
					refs[id] = true
				}
			}
			for _, path := range r.RelayPaths {
				for _, branch := range path.Exits {
					for _, id := range branch.ListenerIDs {
						refs[id] = true
					}
				}
			}
		}
	}
	for _, l := range cur.Plan.Listeners {
		if refs[l.ID] && !seen[l.NodeID] {
			nodes = append(nodes, l.NodeID)
			seen[l.NodeID] = true
		}
	}
	if len(nodes) > 24 {
		return "", problem(409, "本规则路径过多，请联系管理员分段核对")
	}
	versions := map[string]int64{}
	for _, id := range nodes {
		a, _, e := heartbeatAssignment(tx, id, healthNever)
		if e != nil {
			return "", e
		}
		versions[id] = a.Generation
	}
	return memberHash([]any{diagnosisBinding(cur, v), src.Binding, src.Version, versions}), nil
}

func customerAccessEnabled(tx *sql.Tx, account string) (bool, error) {
	var enabled bool
	var sponsor sql.NullString
	if e := tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", account).Scan(&enabled, &sponsor); e != nil || !enabled {
		return false, e
	}
	paused, e := selfAccountQuotaPaused(tx, account)
	return !paused && e == nil, e
}
func customerRulePermission(cur spec.Catalog, rec selfRecord, account string, v spec.Service) bool {
	src := rec.source(selfSourceID(v))
	return rec.Pending == nil && rec.owns(account, v) && !selfIndependentExpired(v) && src.Grant.AllowTest && src.usable(cur) && selfRuleAllowed(cur, src.Grant, v)
}
func diagnosisRule(tx *sql.Tx, account, id string) (snapshot, spec.Service, string, error) {
	denied := problem(403, "该规则不可用于自测或当前授权已失效")
	cur, e := current(tx)
	if e != nil {
		return cur, spec.Service{}, "", e
	}
	rec, e := selfLoad(tx, account)
	if e != nil {
		return cur, spec.Service{}, "", e
	}
	for _, v := range cur.Catalog.Services {
		if v.ID != id || !customerRulePermission(cur.Catalog, rec, account, v) {
			continue
		}
		if v.Disabled || targetExpired(v) || !selfTestAllowed(tx, account, v, false) {
			break
		}
		active, e := customerAccessEnabled(tx, account)
		if e != nil {
			return cur, v, "", e
		}
		if !active {
			return cur, v, "", denied
		}
		policy, e := loadTargetPolicy(tx)
		if e != nil {
			return cur, v, "", e
		}
		if len(indexTargets(cur.Catalog, policy.Targets).hits(v)) > 0 {
			return cur, v, "", denied
		}
		for _, l := range cur.Plan.Listeners {
			if l.ServiceID != v.ID || l.Role != "entry" {
				continue
			}
			status, e := status(tx, l.NodeID)
			if e != nil {
				return cur, v, "", e
			}
			if speedPaused(status, v.ID) {
				return cur, v, "", problem(409, "规则因额度或期限暂停，暂时无法自测")
			}
			for _, b := range l.Shared {
				p, e := loadBudget(tx, b.ID)
				if e != nil {
					return cur, v, "", e
				}
				x := budgetViewOf(p, v.ID, "")
				if x.Remaining == 0 || x.Gap {
					return cur, v, "", problem(409, "额度受限或采样不完整，请联系管理员核对")
				}
			}
		}
		visible, e := publishedRoutes(tx, cur)
		if e != nil {
			return cur, v, "", e
		}
		if !slices.ContainsFunc(visible, func(r spec.Route) bool { return r.ServiceID == id }) {
			return cur, v, "", problem(409, "当前没有可用入口")
		}
		binding, e := boundDiagnosis(tx, cur, rec, v)
		return cur, v, binding, e
	}
	return cur, spec.Service{}, "", denied
}

func ticketDiagnosis(tx *sql.Tx, account, id string) (string, error) {
	return ticketDiagnosisService(tx, account, id, "")
}
func ticketDiagnosisService(tx *sql.Tx, account, id, service string) (string, error) {
	denied := problem(403, "自测结果已失效或无权引用")
	var d customerDiagnosis
	if account == "" || id == "" || len(id) > 100 || persist.Load(tx, diagnosisKey(id), &d) != nil || d.Account != account || d.ID != id || service != "" && service != d.Service || d.At < time.Now().Add(-7*24*time.Hour).Unix() || d.Segments <= 0 {
		return "", denied
	}
	_, _, binding, e := diagnosisRule(tx, account, d.Service)
	if e != nil || d.Binding != binding {
		return "", denied
	}
	d.state(time.Now().Unix())
	if d.Status != "ok" && d.Status != "failed" && d.Status != "timeout" {
		return "", denied
	}
	return fmt.Sprintf("规则自测 %s UTC，%d 段中 %d 段失败或未覆盖", time.Unix(d.At, 0).UTC().Format(time.DateTime), d.Segments, d.Failed), nil
}

func diagnosisProgress(tx *sql.Tx, j healthJob, r spec.HealthResult) error {
	var d customerDiagnosis
	e := persist.Load(tx, diagnosisKey(j.Group), &d)
	if errors.Is(e, sql.ErrNoRows) {
		return nil
	}
	if e != nil {
		return e
	}
	if d.Binding != j.Binding || d.Account != j.Account || j.Index < 0 || j.Index >= len(d.Steps) {
		return nil
	}
	x := &d.Steps[j.Index]
	if !slices.Contains([]string{"queued", "issued", "running"}, x.State) {
		return nil
	}
	if r.State == "issued" || r.State == "running" {
		if x.State == r.State {
			return nil
		}
		x.State = r.State
	} else {
		valid := r.LatencyMS >= 0 && r.LatencyMS <= 5000 && r.HTTP == 0 && len(r.Hops) == 0 && r.Region == ""
		switch r.State {
		case "ok":
			valid = valid && (x.Role == "entry" && r.Code == "listening" || x.Role != "entry" && r.Code == "reachable")
		case "failed":
			valid = valid && slices.Contains([]string{"refused", "network", "timeout"}, r.Code)
		case "unavailable":
			valid = valid && slices.Contains([]string{"authorization", "no_report", "unsupported", "expired", "paused", "listener", "family", "permission", "busy", "cancelled"}, r.Code)
		default:
			valid = false
		}
		if !valid {
			r = spec.HealthResult{State: "unavailable", Code: "invalid"}
		}
		x.State, x.Code, x.Latency = r.State, r.Code, r.LatencyMS
	}
	return d.save(tx)
}
