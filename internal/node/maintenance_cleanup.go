package node

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Only clear an already evacuated node. This operation cannot stop the
// daemon, uninstall packages, erase credentials or discard metering records.
func (n *Node) cleanInactive(ctx context.Context, t spec.Maintenance, r spec.Reply) error {
	cert, e := n.auth.Pair.TLS()
	if e != nil || cert.Leaf == nil || !identity.Matches(identity.Fingerprint(cert.Leaf), t.Recipient) || t.Action != "cleanup" || t.Node != n.o.ID || t.Proxy != "" || t.Version != "" ||
		!spec.ValidManagementRelayID(t.ID) || !time.Now().Before(t.Expires) || t.Expires.Sub(t.Created) != 5*time.Minute || t.Created.After(time.Now().Add(time.Minute)) {
		return errors.New("清理授权、身份或时限无效")
	}
	if n.driver == nil || len(n.applied.Listeners) != 0 || r.Target != nil || r.Diverged || n.backlog || n.ingress.current != nil || n.ingress.installing != nil ||
		n.power.offer != nil || len(n.managementRelay.client.Paths) > 0 || len(n.managementRelay.routes) > 0 || n.driver.SharedActive() {
		return errors.New("请先迁移监听、管理中继和授权并等待用量确认")
	}
	for _, v := range n.managedWG.states {
		if v.Active != nil || v.Key != "" {
			return errors.New("请先撤销托管专网")
		}
	}
	if e = n.driver.Apply(ctx, nil); e != nil {
		return errors.New("未能核对空监听")
	}
	a := n.applied
	a.Listeners = nil
	a.AccessGroups = nil
	e = n.db.Update(func(tx *sql.Tx) error {
		if e := persist.Save(tx, "assignment", a); e != nil {
			return e
		}
		if e := persist.Save(tx, accessKey, nil); e != nil {
			return e
		}
		return persist.Save(tx, "blocked-relays", []string{})
	})
	if e != nil {
		return errors.New("无法清除本机策略缓存")
	}
	n.applied, n.access, n.blockedRelays = a, entryAccess{}, nil
	n.driver.SetBlockedRelays(nil)
	return nil
}
