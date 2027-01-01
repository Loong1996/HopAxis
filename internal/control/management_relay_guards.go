package control

import (
	"database/sql"
	"net/netip"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/managementrelay"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type managementCleanup struct {
	Route spec.ManagementRelayRoute `json:"route"`
	Key   string                    `json:"key"`
}

func guardManagementRelays(db persist.DB, next spec.Catalog) error {
	p, err := managementPolicies(db)
	if err != nil || len(p.Routes) == 0 {
		return err
	}
	present := map[string]bool{}
	for _, n := range next.Nodes {
		present[n.ID] = true
	}
	for _, route := range p.Routes {
		if !present[route.Node] || !present[route.Front] {
			return problem(409, "节点存在管理中继授权，请先调整路径并移除中继")
		}
	}
	return nil
}

func guardManagementListeners(db persist.DB, plan spec.Plan, previous ...spec.Plan) error {
	if e := verifyStreamPlan(db, plan); e != nil {
		return e
	}
	if e := guardWGPlan(db, plan); e != nil {
		return e
	}
	p, err := managementPolicies(db)
	if err != nil || len(p.Routes) == 0 && len(p.Cleanup) == 0 {
		return err
	}
	var before *spec.Plan
	if len(previous) > 0 {
		before = &previous[0]
	}
	if selfRelayPlanConflict(selfRelayHosts(p), plan, before) {
		return selfRelayConflictError()
	}
	type reserved struct {
		node string
		port int
	}
	ports := map[reserved]bool{}
	for _, route := range p.Routes {
		owner := route.Front
		if route.Mode == "reverse_ssh" {
			owner = route.Node
		}
		ip, err := netip.ParseAddrPort(route.Listen)
		if err != nil {
			return problem(409, "管理中继监听信息无效，请检查中继授权")
		}
		ports[reserved{owner, int(ip.Port())}] = true
	}
	for _, listener := range plan.Listeners {
		if listener.Protocol != "udp" && ports[reserved{listener.NodeID, listener.Port}] {
			return problem(409, "新监听与管理中继的 TCP 端口冲突，请更换端口或先调整中继")
		}
	}
	return nil
}

func (p *managementPolicy) drop(db persist.DB, r spec.ManagementRelayRoute) error {
	if r.Mode == "reverse_ssh" {
		receipt, err := managementReceiptFor(db, r.Front)
		if err != nil {
			return err
		}
		for _, status := range receipt.Report.Routes {
			if status.ID == r.ID && managementrelay.ValidPublicKey(status.PublicKey) {
				p.Cleanup = append(p.Cleanup, managementCleanup{Route: r, Key: status.PublicKey})
				break
			}
		}
	}
	path := p.Paths[r.Node]
	if path.Primary == r.ID {
		path.Primary, path.Backup = path.Backup, ""
	}
	if path.Backup == r.ID {
		path.Backup = ""
	}
	if path.Backup == "" {
		path.Failback = false
	}
	p.Routes = slices.DeleteFunc(p.Routes, func(v spec.ManagementRelayRoute) bool { return v.ID == r.ID })
	if !slices.ContainsFunc(p.Routes, func(v spec.ManagementRelayRoute) bool { return v.Node == r.Node }) {
		delete(p.Paths, r.Node)
	} else {
		p.Paths[r.Node] = path
	}
	if !slices.ContainsFunc(p.Routes, func(v spec.ManagementRelayRoute) bool { return v.Front == r.Front }) {
		delete(p.Grants, r.Front)
	}
	return nil
}

// Revoking an identity also revokes every associated permission. An old
// management grant cannot silently move to a new machine reusing the ID.
func (s *Server) revokeManagementRelays(tx *sql.Tx, id string) error {
	if err := powerCancel(tx, []string{id}, "身份已撤销"); err != nil {
		return err
	}
	if err := disableAddressWatch(tx, []string{id}); err != nil {
		return err
	}
	if err := pruneMetrics(tx, []string{id}); err != nil {
		return err
	}
	if err := quarantineWG(tx, id); err != nil {
		return err
	}
	before, err := managementPolicies(tx)
	if err != nil {
		return err
	}
	next, err := managementPolicies(tx)
	if err != nil {
		return err
	}
	var affected []string
	for _, route := range before.Routes {
		if route.Node != id && route.Front != id {
			continue
		}
		if err := next.drop(tx, route); err != nil {
			return err
		}
		affected = append(affected, route.ID)
	}
	if len(affected) > 0 {
		next.Revision++
		for _, routeID := range affected {
			if err := s.saveManagementPolicy(tx, before, next, managementChange{Action: "delete", ID: routeID}); err != nil {
				return err
			}
		}
		if err := audit(tx, "admin", "management_relay_revoke", id); err != nil {
			return err
		}
	}
	delete(s.managementRelays, id)
	_, err = tx.Exec("DELETE FROM kv WHERE k IN (?,?) AND k LIKE 'management-relay/%'", managementConfigKey+id, managementReportKey+id)
	return err
}
