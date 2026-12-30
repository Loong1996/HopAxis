package control

import (
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A background operation outlives its HTTP request. Persist just the reviewed
// node/engine pairs and a binding, never the full inventory or host paths.
type kernelApproval struct {
	Targets []spec.KernelTarget
	Proof   string
}

func (a kernelApproval) scope() spec.Plan {
	var scope spec.Plan
	for _, v := range a.Targets {
		scope.Listeners = append(scope.Listeners, spec.Listener{NodeID: v.Node, Driver: v.Driver})
	}
	return scope
}
func approvedKernels(db persist.DB, plan spec.Plan) (kernelApproval, error) {
	var out kernelApproval
	seen := make(map[spec.KernelTarget]bool)
	for _, l := range plan.Listeners {
		v := spec.KernelTarget{Node: l.NodeID, Driver: spec.ListenerKernel(l)}
		if !seen[v] {
			out.Targets = append(out.Targets, v)
			seen[v] = true
		}
	}
	slices.SortFunc(out.Targets, func(a, b spec.KernelTarget) int {
		if n := strings.Compare(a.Node, b.Node); n != 0 {
			return n
		}
		return strings.Compare(a.Driver, b.Driver)
	})
	digest, e := kernelProof(db, out.scope())
	out.Proof = digest
	return out, e
}
func (a kernelApproval) check(db persist.DB) error {
	if len(a.Targets) == 0 && a.Proof == "" {
		return nil
	} // Pre-feature records.
	actual, err := kernelProof(db, a.scope())
	if err != nil {
		return err
	}
	if a.Proof == "" || actual != a.Proof {
		return problem(409, "节点身份、内核版本或授权已变化，请重新预览")
	}
	return nil
}

// Service batches never install engines for a pause, a deletion, a disabled
// import or a change of labels. One resolved template can cover thousands of
// rows, so compute its binding once per review.
func batchTemplateKernels(db persist.DB, c spec.Catalog, template string) (kernelApproval, error) {
	for _, t := range c.Templates {
		if t.ID == template {
			scope := kernelScope(snapshot{}, snapshot{Catalog: spec.Catalog{Templates: []spec.Template{t}}})
			return approvedKernels(db, scope)
		}
	}
	return kernelApproval{}, problem(409, "线路模板已变化，请重新预览")
}

func (s *Server) reviewBatchKernels(c spec.Catalog, t *batchTicket) ([]spec.KernelRequirement, error) {
	if t.Operation == "delete" || t.Operation == "pause" || t.Operation == "group" {
		return nil, nil
	}
	templates := map[string]kernelApproval{}
	var combined spec.Plan
	for i := range t.Items {
		item := &t.Items[i]
		if item.Service.Disabled || item.State != "queued" && item.State != "failed" {
			continue
		}
		id := item.Service.TemplateID
		approval, ok := templates[id]
		if !ok {
			var err error
			approval, err = batchTemplateKernels(s.db, c, id)
			if err != nil {
				// A bad template already has its own per-row preflight error.
				if item.State == "failed" && len(approval.Targets) == 0 {
					continue
				}
				return nil, err
			}
			templates[id] = approval
			combined.Listeners = append(combined.Listeners, approval.scope().Listeners...)
		}
		if item.State == "queued" {
			item.KernelProof = approval.Proof
		}
	}
	if len(combined.Listeners) == 0 {
		return nil, nil
	}
	checked, err := approvedKernels(s.db, combined)
	if err != nil {
		return nil, err
	}
	t.Kernels = checked
	return s.kernelRequirements(s.db, checked.scope())
}
