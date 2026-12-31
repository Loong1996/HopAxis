package control

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const ixBookKey = "ix/sources-v1"
const ixActor = "ix-sources"

type ixRecord struct {
	From, To       string
	FromKey, ToKey string
	DNS, Peer      []string
	DNSAt, PeerAt  int64
	TCP, UDP       []ixSeen `json:",omitempty"`
}
type ixBook map[string]ixRecord

func ixLoad(db persist.DB) (ixBook, error) {
	b := ixBook{}
	if err := tgLoad(db, ixBookKey, &b); err != nil {
		return nil, err
	}
	if b == nil {
		return nil, errors.New("中转来源记录损坏")
	}
	return b, nil
}

// Avoid per-host round trips on large external controller databases.
// A renewal has the same public key. A replaced host cannot inherit its peer evidence.
func ixKeys(db persist.DB, records ixBook) (map[string]string, error) {
	keys := map[string]string{}
	for _, r := range records {
		if len(r.Peer) > 0 {
			keys[r.From] = ""
			keys[r.To] = ""
		}
	}
	if len(keys) < 6 {
		return map[string]string{}, nil
	}
	rows, err := db.Query("SELECT id,cert FROM nodes WHERE cert<>''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, cert string
		if err = rows.Scan(&id, &cert); err != nil {
			return nil, err
		}
		if _, ok := keys[id]; !ok {
			continue
		}
		if leaf, err := parse(cert); err == nil {
			keys[id] = identity.Fingerprint(leaf)
		}
	}
	return keys, rows.Err()
}

func ixBound(db persist.DB, r ixRecord, keys map[string]string) bool {
	if len(r.Peer) == 0 {
		return true
	}
	match := func(id, key string) bool {
		if key == "" {
			return false
		}
		if _, ok := keys[id]; !ok {
			keys[id], _ = streamPeerID(db, id)
		}
		return keys[id] == key
	}
	return match(r.From, r.FromKey) && match(r.To, r.ToKey)
}

func (r ixRecord) sources() []string {
	out := slices.Concat(r.DNS, r.Peer)
	slices.Sort(out)
	return slices.Compact(out)
}

func (r ixRecord) same(other ixRecord) bool {
	return r.FromKey == other.FromKey && r.ToKey == other.ToKey && slices.Equal(r.DNS, other.DNS) && slices.Equal(r.Peer, other.Peer) && ixEqualLane(r.TCP, other.TCP) && ixEqualLane(r.UDP, other.UDP)
}

// Old peer records are ineligible after a rebind, even on restore or during an
// offline interval. No lookup, clock expiry or DNS failure widens an ACL.
func ixAttach(db persist.DB, cur *snapshot) error {
	if len(cur.Catalog.Templates) == 0 || !slices.ContainsFunc(cur.Catalog.Nodes, func(n spec.Node) bool { return n.EgressIP == "" }) {
		return nil
	}
	b, err := ixLoad(db)
	if err != nil || len(b) == 0 {
		return err
	}
	keys, err := ixKeys(db, b)
	if err != nil {
		return err
	}
	cur.Plan.IXSources = map[string][]string{}
	for k, r := range b {
		if !ixBound(db, r, keys) {
			r.clearPeer()
		}
		if ips := r.sources(); len(ips) > 0 {
			cur.Plan.IXSources[k] = ips
		}
	}
	return nil
}

func ixPrune(tx *sql.Tx, c spec.Catalog) error {
	persist.Notify(tx, "ix", "topology")
	b, err := ixLoad(tx)
	if err != nil || len(b) == 0 {
		return err
	}
	edges := planner.AutomaticIX(c)
	count := len(b)
	for k, r := range b {
		e, ok := edges[k]
		if !ok || r.From != e.From || r.To != e.To {
			delete(b, k)
		}
	}
	if len(b) == count {
		return nil
	}
	return persist.Save(tx, ixBookKey, b)
}

func ixPersist(tx *sql.Tx, updates ixBook) error {
	if len(updates) == 0 {
		return nil
	}
	b, err := ixLoad(tx)
	if err != nil {
		return err
	}
	keys, err := ixKeys(tx, updates)
	if err != nil {
		return err
	}
	for key, r := range updates {
		if !ixBound(tx, r, keys) {
			return problem(409, "相邻节点身份已变化，请重新核验出站来源")
		}
		if len(r.DNS)+len(r.Peer) == 0 {
			delete(b, key)
		} else {
			b[key] = r
		}
		if err = audit(tx, ixActor, "ix.confirmed", r.From+" → "+r.To); err != nil {
			return err
		}
	}
	return persist.Save(tx, ixBookKey, b)
}

func ixConflict(tx *sql.Tx, d deployment) string {
	if d.Job.Status == "pending" && len(d.IX) > 0 {
		keys, err := ixKeys(tx, d.IX)
		if err != nil {
			return "相邻节点身份核对失败，正在回退"
		}
		for _, r := range d.IX {
			if !ixBound(tx, r, keys) {
				return "相邻节点身份已改变，正在回退出站来源"
			}
		}
	}
	return ""
}

func sameIXSources(a, b spec.Plan, seeds ixBook) bool {
	if len(seeds) > 0 {
		a.IXSources = maps.Clone(a.IXSources)
		if a.IXSources == nil {
			a.IXSources = map[string][]string{}
		}
		for k, r := range seeds {
			if len(a.IXSources[k]) > 0 {
				return false
			}
			a.IXSources[k] = r.sources()
		}
	}
	return maps.EqualFunc(a.IXSources, b.IXSources, slices.Equal[[]string])
}

func ixAllowOnly(before, after spec.Plan, receiver string) bool {
	if len(before.Listeners) != len(after.Listeners) || !reflect.DeepEqual(before.Routes, after.Routes) {
		return false
	}
	for i, l := range before.Listeners {
		next := after.Listeners[i]
		if l.NodeID == receiver && l.Role == "transit" && len(next.Allow) > 0 {
			l.Allow = next.Allow
		}
		if !reflect.DeepEqual(l, next) {
			return false
		}
	}
	return true
}

// Commit an ACL and its matching observation together. If the receiver rejects
// or disappears, the ordinary rollout compensates and retains the old book.
func applyIX(tx *sql.Tx, receiver string, updates ixBook) error {
	cur, err := current(tx)
	if err != nil {
		return err
	}
	if len(updates) == 0 {
		return nil
	}
	d, err := active(tx)
	if err != nil {
		return err
	}
	if d.Job.ID != "" {
		return errors.New("等待当前变更完成")
	}
	links := planner.AutomaticIX(cur.Catalog)
	base := cur.Plan
	base.IXSources = maps.Clone(cur.Plan.IXSources)
	if base.IXSources == nil {
		base.IXSources = map[string][]string{}
	}
	keys, err := ixKeys(tx, updates)
	if err != nil {
		return err
	}
	for key, r := range updates {
		e, ok := links[key]
		if !ok || r.From != e.From || r.To != e.To || e.To != receiver || !ixBound(tx, r, keys) {
			return errors.New("相邻路径或身份发生变化")
		}
		ips := r.sources()
		if len(ips) == 0 && ixNumber(e.Domain) {
			// The literal is compiled separately by the planner. Removing the last
			// learned address must narrow this listener back to that literal.
			delete(base.IXSources, key)
			continue
		}
		if len(ips) == 0 || len(ips) > spec.MaxIXSources {
			return errors.New("来源为空或数量超限")
		}
		for _, s := range ips {
			a, err := netip.ParseAddr(s)
			if err != nil || !validIXAddress(a, e) {
				return errors.New("无效的出站来源")
			}
		}
		base.IXSources[key] = ips
	}
	// No business listeners are created by source discovery. A brand new
	// template can thus collect its initial cache before nodes are enrolled.
	if len(cur.Plan.Listeners) == 0 {
		return ixPersist(tx, updates)
	}
	plan, err := planner.Build(cur.Catalog, base)
	if err != nil {
		return err
	}
	if !ixAllowOnly(cur.Plan, plan, receiver) {
		return errors.New("来源更新涉及其他业务配置")
	}
	if reflect.DeepEqual(cur.Plan.Listeners, plan.Listeners) {
		return ixPersist(tx, updates)
	}
	ids, err := required(tx, cur.Plan, plan)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return ixPersist(tx, updates)
	}
	plan.Changes = append(plan.Changes, fmt.Sprintf("同步 %s 的 %d 组相邻出站源 IP", receiver, len(updates)))
	_, err = startDeploymentIX(tx, ixActor, identity.Random(), cur, snapshot{Catalog: cur.Catalog, Plan: plan}, ids, updates)
	return err
}

func validIXAddress(ip netip.Addr, e planner.IXLink) bool {
	if ip.Zone() != "" || ip.Is4In6() || ip.Is4() == strings.Contains(e.Bind, ":") {
		return false
	}
	if ip.IsLoopback() {
		a, err := netip.ParseAddr(e.Host)
		return err == nil && a.IsLoopback()
	}
	return ip.IsGlobalUnicast()
}
