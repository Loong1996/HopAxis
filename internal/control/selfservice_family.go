package control

import (
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Expose the two decisions, never the template's driver, node names or
// addresses. The ordinary planner additionally checks binds, ACLs and all
// literal destinations, even when a service is initially disabled.
func selfFamilyAvailable(t spec.Template) bool {
	if !slices.Contains([]string{"native", "realm", "gost", "nginx", "socat"}, t.Driver) ||
		t.WireGuard != "" || t.Policy != nil || t.ExternalProfile != "" || t.StreamProfile != "" || len(t.Paths) == 0 {
		return false
	}
	direct := func(p spec.Path) bool { return p.Mapping == "" && len(p.Hops) == 0 && len(p.HopCandidates) == 0 }
	return (t.GroupPath == nil || direct(*t.GroupPath)) && !slices.ContainsFunc(t.Paths, func(p spec.Path) bool { return !direct(p) })
}

// nil is the legacy wire format. An explicit empty string removes the
// customer's filter, which always leaves any template lock in force.
func (cmd selfCommand) setFamilies(v *spec.Service, prior spec.Service, t spec.Template) error {
	supported := selfFamilyAvailable(t)
	resolve := func(request *string, previous, locked string) (string, error) {
		if request != nil && !spec.ValidFamily(*request) {
			return "", problem(422, "监听与回源地址族只能选择自动、IPv4 或 IPv6")
		}
		if !supported {
			if request != nil && *request != "" {
				return "", problem(403, "仅用户态直连线路支持独立选择监听与回源地址族")
			}
			return "", nil
		}
		if locked != "" {
			if request != nil && *request != "" && *request != locked {
				return "", problem(403, "不能覆盖模板固定的地址族")
			}
			return "", nil
		}
		if request == nil {
			return previous, nil
		}
		return *request, nil
	}
	listen, err := resolve(cmd.ListenFamily, prior.ListenFamily, t.ListenFamily)
	if err != nil {
		return err
	}
	target, err := resolve(cmd.TargetFamily, prior.TargetFamily, t.TargetFamily)
	if err != nil {
		return err
	}
	v.ListenFamily, v.TargetFamily = listen, target
	return nil
}

type selfFamilies struct {
	Listen string `json:"listen_family"`
	Target string `json:"target_family"`
}

func selfEffectiveFamilies(v spec.Service, t spec.Template) selfFamilies {
	f := selfFamilies{Listen: v.ListenFamily, Target: v.TargetFamily}
	if t.ListenFamily != "" {
		f.Listen = t.ListenFamily
	}
	if t.TargetFamily != "" {
		f.Target = t.TargetFamily
	}
	return f
}

func (r selfReceipt) reply(status string) map[string]string {
	out := map[string]string{"id": r.ID, "status": status}
	if r.Families != nil {
		out["listen_family"] = r.Families.Listen
		out["target_family"] = r.Families.Target
	}
	return out
}
