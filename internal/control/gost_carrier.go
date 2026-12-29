package control

import (
	"database/sql"
	"net/netip"
	"reflect"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func hasGOSTWG(listeners []spec.Listener, node string) bool {
	for i := range listeners {
		l := &listeners[i]
		if l.Tunnel.WireGuardCarrier() && (node == "" || l.NodeID == node) {
			return true
		}
	}
	return false
}

// Check both sides even if only one Node will receive a new assignment.
// No secret, public key, or unconfigured IP is supplied by the catalog.
func checkGOSTWGPeers(tx *sql.Tx, plan spec.Plan, nodes []string) error {
	if len(nodes) == 0 || !hasGOSTWG(plan.Listeners, "") {
		return nil
	}
	changed := make(map[string]bool, len(nodes))
	for _, id := range nodes {
		changed[id] = true
	}
	cache := map[string]spec.NodeStatus{}
	peer := func(id string) (spec.NodeStatus, error) {
		if n, ok := cache[id]; ok {
			return n, nil
		}
		n, err := status(tx, id)
		if err != nil {
			return n, err
		}
		if !n.Online || n.Diverged {
			return n, problem(409, "节点 "+id+" 离线或版本不一致，无法核对 GOST WireGuard 授权")
		}
		for _, feature := range []string{"gost-relay", "gost-carrier-v1", "wireguard-v1", spec.GOSTWireGuardFeature} {
			if !slices.Contains(n.Drivers, feature) {
				return n, problem(409, "节点 "+id+" 未上报 "+feature+"，请核对 WireGuard 双方授权")
			}
		}
		cache[id] = n
		return n, nil
	}
	exits := make(map[string]*spec.Listener)
	invalid := problem(409, "GOST TCP 需要入口直达专用 WireGuard 出口并匹配精确目标")
	for i := range plan.Listeners {
		l := &plan.Listeners[i]
		if !l.Tunnel.WireGuardCarrier() {
			continue
		}
		if l.Driver != "gost" || !spec.WireGuardName(l.WireGuard) || l.RelayHop || len(l.RelayChain)+len(l.RelayPaths) != 0 || l.Tunnel.HasCredentials() {
			return invalid
		}
		if l.Role == "transit" {
			if l.ID != l.Tunnel.RelayID || l.Tunnel.Endpoint != "" || len(l.Allow) != 1 || l.Strategy != "" || len(l.Alternatives) != 0 {
				return invalid
			}
			exits[l.ID] = l
		} else if l.Role != "entry" {
			return invalid
		}
	}
	for i := range plan.Listeners {
		l := &plan.Listeners[i]
		if !l.Tunnel.WireGuardCarrier() || l.Role != "entry" {
			continue
		}
		targets := []string{l.Target}
		if l.Targets != nil {
			targets = slices.Clone(l.Targets.Addresses)
			slices.Sort(targets)
		}
		for _, link := range append([]spec.Tunnel{*l.Tunnel}, l.Alternatives...) {
			exit := exits[link.RelayID]
			if exit == nil || exit.NodeID == l.NodeID || exit.WireGuard != l.WireGuard ||
				exit.Tunnel.Carrier != link.Carrier || link.Carrier != l.Tunnel.Carrier || link.HasCredentials() ||
				exit.Tunnel.Protocol != link.Protocol || link.Protocol != l.Protocol || !slices.Equal(exit.Tunnel.Targets, targets) {
				return invalid
			}
			delete(exits, link.RelayID)
			if !changed[l.NodeID] && !changed[exit.NodeID] {
				continue
			}
			src, err := netip.ParsePrefix(exit.Allow[0])
			if err != nil || src.Bits() != src.Addr().BitLen() || !spec.WireGuardIP(src.Addr()) {
				return invalid
			}
			dst, err := netip.ParseAddrPort(link.Endpoint)
			if err != nil || int(dst.Port()) != exit.Port || !spec.WireGuardIP(dst.Addr()) || dst.Addr().BitLen() != src.Bits() || dst.Addr() == src.Addr() {
				return invalid
			}
			a, err := peer(l.NodeID)
			if err != nil {
				return err
			}
			b, err := peer(exit.NodeID)
			if err != nil {
				return err
			}
			dial := a.GOSTWGGrants[spec.GOSTWGGrant(l.WireGuard, src.Addr(), dst, false)]
			accept := b.GOSTWGGrants[spec.GOSTWGGrant(l.WireGuard, src.Addr(), dst, true)]
			if dial == "" || dial != accept {
				return problem(409, "GOST TCP "+l.NodeID+" → "+exit.NodeID+" 的 WireGuard 授权不匹配，请核对双方公钥、配置名、地址及 gost_tcp 端口")
			}
		}
	}
	if len(exits) != 0 {
		return invalid
	}
	return nil
}

// A Node can restart or revoke a grant between confirmation and delivery.
// Check changes in flight before dispatch and ACK. A stale assignment handed
// back to a reinstalled Node needs the same checks, including during rollback.
func gostWGConflict(tx *sql.Tx, d deployment, id string) (string, error) {
	if d.Job.Status != "pending" || !hasGOSTWG(d.Next.Plan.Listeners, id) {
		return "", nil
	}
	if err := checkGOSTWGPeers(tx, d.Next.Plan, []string{id}); err != nil {
		if f, ok := err.(*fail); ok {
			return f.msg, nil
		}
		return "", err
	}
	return "", nil
}

func canReplayGOSTWG(tx *sql.Tx, id string, a spec.Assignment, d deployment) (bool, error) {
	if !hasGOSTWG(a.Listeners, "") {
		return true, nil
	}
	var plan spec.Plan
	switch {
	case d.Job.ID != "" && a.Generation == 2*d.Job.Revision:
		if d.Job.Status != "pending" {
			return false, nil
		}
		plan = d.Next.Plan
	case d.Job.ID != "":
		plan = d.Previous.Plan
	default:
		cur, err := current(tx)
		if err != nil {
			return false, err
		}
		plan = cur.Plan
	}
	planned := make(map[string]*spec.Listener)
	for i := range plan.Listeners {
		l := &plan.Listeners[i]
		if l.NodeID == id && l.Tunnel.WireGuardCarrier() {
			planned[l.ID] = l
		}
	}
	for i := range a.Listeners {
		l := &a.Listeners[i]
		if l.Tunnel.WireGuardCarrier() && !reflect.DeepEqual(planned[l.ID], l) {
			return false, nil
		}
	}
	if err := checkGOSTWGPeers(tx, plan, []string{id}); err != nil {
		if _, ok := err.(*fail); ok {
			// Leave the stored assignment intact. A fresh pair of grants lets
			// a reinstalled peer receive its assignment on the next heartbeat.
			return false, nil
		}
		return false, err
	}
	return true, nil
}
