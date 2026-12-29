package control

import (
	"database/sql"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The account KV is loaded on every login and request. Keep its size bounded
// independently of the size of the catalog. There is no wildcard grant.
const maxStaffServices = 128

type staffOperationGrant struct {
	ServiceID string   `json:"service_id"`
	Actions   []string `json:"actions"`
}

func staffSource(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	return " ip=" + ip
}

// Ownership and the billing records both matter. Even legacy IDs under a
// managed prefix may not be delegated, irrespective of the owner field.
func staffServices(db persist.DB, c spec.Catalog) (map[string]int, error) {
	reserved, err := subscriptionLocks(db, nil, nil)
	if err != nil {
		return nil, err
	}
	grants, err := meteredLoad(db)
	if err != nil {
		return nil, err
	}
	for _, g := range grants {
		if g.State != "failed" && g.End == "" {
			reserved[g.Service] = true
		}
	}
	index := make(map[string]int, len(c.Services))
	for i, v := range c.Services {
		id := strings.ToLower(v.ID)
		if _, locked := reserved[v.ID]; locked || v.Owner != "" || id == "" ||
			strings.HasPrefix(id, "cs-") || strings.HasPrefix(id, "ss-") || strings.HasPrefix(id, "metered-") {
			continue
		}
		index[v.ID] = i
	}
	return index, nil
}

// Bind both the service and the resources it resolves to. A change to the
// target, ACL, template, limits etc. requires a fresh grant from admin.
func staffBinding(c spec.Catalog, v spec.Service) string {
	v.RestartToken = ""
	return meteredBinding(c, v) // also excludes Disabled
}

func (g staffGrant) bindOperations(tx *sql.Tx, a *staffAccount) error {
	if len(g.Operations) == 0 || len(g.Operations) > maxStaffServices {
		return problem(422, "请逐条选择 1 至 128 条普通线路及其授权动作")
	}
	cur, err := current(tx)
	if err != nil {
		return err
	}
	if g.Revision == nil || *g.Revision != cur.Revision {
		return problem(409, "配置已变化，请重新核对可授权的线路")
	}
	index, err := staffServices(tx, cur.Catalog)
	if err != nil {
		return err
	}
	a.Bindings = make(map[string]string, len(g.Operations))
	for _, op := range g.Operations {
		i, ok := index[op.ServiceID]
		if !ok || a.Bindings[op.ServiceID] != "" {
			return problem(422, "请选择存在且不重复的普通线路，托管线路不可授权")
		}
		if len(op.Actions) == 0 || len(op.Actions) > 3 {
			return problem(422, "请为每条线路选择授权动作")
		}
		for j, action := range op.Actions {
			if (action != "start" && action != "stop" && action != "restart") || slices.Contains(op.Actions[:j], action) {
				return problem(422, "仅可分别授权启用、停用和重启，动作不可重复")
			}
		}
		a.Bindings[op.ServiceID] = staffBinding(cur.Catalog, cur.Catalog.Services[i])
	}
	a.Profile.Operations = g.Operations
	return nil
}

type staffService struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Disabled bool     `json:"disabled"`
	Actions  []string `json:"actions,omitempty"`
}

// Only display actions whose previous binding is still current. In particular,
// a replaced service must not arrive pre-selected in the admin's grant form.
func (a staffAccount) services(db persist.DB, c spec.Catalog, admin bool) ([]staffService, error) {
	index, err := staffServices(db, c)
	if err != nil {
		return nil, err
	}
	allowed := map[string][]string{}
	for _, op := range a.Profile.Operations {
		i, ok := index[op.ServiceID]
		if ok && a.Bindings[op.ServiceID] == staffBinding(c, c.Services[i]) {
			allowed[op.ServiceID] = op.Actions
		}
	}
	items := []staffService{}
	for _, v := range c.Services {
		actions := allowed[v.ID]
		if _, ok := index[v.ID]; ok && (admin || len(actions) > 0) {
			items = append(items, staffService{v.ID, v.Name, v.Disabled, actions})
		}
	}
	return items, nil
}

func (s *Server) staffServiceChoices(r *http.Request) (any, error) {
	var a staffAccount
	if name := r.URL.Query().Get("username"); name != "" {
		users, err := readStaff(s.db)
		if err != nil {
			return nil, err
		}
		var ok bool
		if a, ok = users[name]; !ok {
			return nil, problem(404, "未找到子管理员")
		}
	}
	cur, err := current(s.db)
	if err != nil {
		return nil, err
	}
	services, err := a.services(s.db, cur.Catalog, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"services": services, "revision": cur.Revision, "limit": maxStaffServices}, nil
}

type staffOverview struct {
	Services []staffService  `json:"services"`
	Latest   *staffJobStatus `json:"latest,omitempty"`
}

// A scoped operator can follow the result of their own last deployment without
// jobs.read, raw planner messages, node identities or the complete catalog.
type staffJobStatus struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *Server) staffOverview(u *staffProfile, st spec.State) (*staffOverview, error) {
	users, err := readStaff(s.db)
	if err != nil {
		return nil, err
	}
	a := users[u.Username]
	if !a.active(u.Username, time.Now()) || a.Profile.Version != u.Version {
		return nil, problem(401, "授权已变更，请重新登录")
	}
	items, err := a.services(s.db, st.Catalog, false)
	if err != nil {
		return nil, err
	}
	out := &staffOverview{Services: items}
	for _, j := range st.Jobs {
		if j.Actor == "staff:"+u.Username {
			out.Latest = &staffJobStatus{j.ID, j.Status, j.UpdatedAt}
			break
		}
	}
	return out, nil
}
