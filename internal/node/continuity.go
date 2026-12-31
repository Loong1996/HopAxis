package node

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const offlineKey = "node/offline-v1"
const usageAckKey = "node/usage-ack-v1"
const batchSize = 2000

type continuity struct {
	policy     spec.OfflinePolicy
	lastAck    int64
	last       spec.UsageQueue
	check      time.Time
	generation int64
	checked    bool
	metered    bool
}

func (n *Node) restoreContinuity() error {
	c := &n.continuity
	if err := persist.Load(n.db, offlineKey, &c.policy); errors.Is(err, sql.ErrNoRows) {
		c.policy = spec.OfflinePolicy{Mode: "continue"}
	} else if err != nil {
		return err
	}
	if err := persist.Load(n.db, usageAckKey, &c.lastAck); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	// A reboot is never evidence of connectivity. Do not reset the grace
	// window until we see an authenticated response for this controller.
	return n.driver.SetOfflinePolicy(c.policy, false)
}

func (n *Node) acceptContinuity(reply spec.Reply, sent *spec.UsageQueue) error {
	if reply.Diverged || !slices.Contains(reply.Features, spec.ContinuityFeature) {
		return nil
	}
	c := &n.continuity
	p := spec.OfflinePolicy{Mode: "continue"}
	if reply.OfflinePolicy != nil {
		p = *reply.OfflinePolicy
	}
	if err := p.Validate(); err != nil {
		return err
	}
	if !n.negotiated(spec.ContinuityFeature) {
		n.communication.quick = true
	}
	if c.policy != p {
		for _, l := range n.applied.Listeners {
			if p.Restricted() && l.DirectNAT() {
				return errors.New("直通 NAT 无法执行失联策略")
			}
		}
		if err := persist.Save(n.db, offlineKey, p); err != nil {
			return err
		}
		c.policy = p
		c.check = time.Time{}
		n.communication.quick = true
	}
	if sent != nil {
		c.last = *sent
	}
	return n.driver.SetOfflinePolicy(p, true)
}

// Keep the original ACK and its timestamp atomic across a power loss.
// Deleting the batch before recording the ACK would make its state ambiguous.
func (n *Node) confirmUsage(id string, now time.Time) error {
	at := now.UTC().UnixMilli()
	err := n.db.Update(func(tx *sql.Tx) error {
		var raw []byte
		if e := tx.QueryRow("SELECT payload FROM outbox WHERE seq=1").Scan(&raw); e != nil {
			return e
		}
		var b struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &b) != nil || id == "" || b.ID != id {
			return errors.New("未确认用量批次标识不匹配")
		}
		if _, e := tx.Exec("DELETE FROM outbox WHERE seq=1"); e != nil {
			return e
		}
		return persist.Save(tx, usageAckKey, at)
	})
	if err == nil {
		n.continuity.lastAck = at
		n.continuity.check = time.Time{}
	}
	return err
}

func (n *Node) sampleInterval() time.Duration {
	c := &n.continuity
	if n.communication.urgent || n.communication.enabled() && n.communication.hint.Priority && !n.communication.idle {
		return time.Second
	}
	if c.policy.CheckpointSeconds != 0 {
		return seconds(c.policy.CheckpointSeconds)
	}
	if !c.checked || c.generation != n.applied.Generation {
		c.checked = true
		c.generation = n.applied.Generation
		c.metered = slices.ContainsFunc(n.applied.Listeners, func(l spec.Listener) bool { return l.Meter })
	}
	if c.metered {
		return time.Second
	}
	return 5 * time.Second
}

func (q *continuity) report(db *persist.Store, staged *spec.Batch, now time.Time, limited bool, interval time.Duration) (*spec.UsageQueue, error) {
	v := spec.UsageQueue{At: now.UnixMilli(), LastAck: q.lastAck, Policy: q.policy, Restricted: limited, CheckpointSeconds: int(interval / time.Second)}
	add := func(u spec.Usage) {
		v.Gap = v.Gap || u.Incomplete
		v.Rows++
		var slot *uint64
		switch u.Role {
		case "entry":
			slot = &v.EntryBytes
		case "transit":
			slot = &v.TransitBytes
		case "host":
			slot = &v.HostBytes
		default:
			v.Gap = true
			return
		}
		for _, b := range []uint64{u.RX, u.TX} {
			if ^uint64(0)-*slot < b {
				v.Gap = true
				*slot = ^uint64(0)
				break
			}
			*slot += b
		}
	}
	if staged == nil {
		var raw []byte
		if e := db.QueryRow("SELECT payload FROM outbox WHERE seq=1").Scan(&raw); e == nil {
			if json.Unmarshal(raw, &staged) != nil || staged == nil || len(staged.Usage) == 0 {
				return nil, errors.New("未确认批次损坏")
			}
		} else if !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
	}
	if staged != nil {
		for _, u := range staged.Usage {
			add(u)
		}
		v.Inflight = true
		v.Batches = 1
	}
	rows, e := db.Query("SELECT role,rx,tx,incomplete FROM pending")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	before := v.Rows
	for rows.Next() {
		var u spec.Usage
		if e = rows.Scan(&u.Role, &u.RX, &u.TX, &u.Incomplete); e != nil {
			return nil, e
		}
		add(u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	v.Batches += (v.Rows - before + batchSize - 1) / batchSize
	return &v, nil
}

func (n *Node) queueReport(r *spec.Report, now time.Time) {
	if len(r.Status.Drivers) >= spec.MaxNodeCapabilities {
		return
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.ContinuityFeature)
	if !n.negotiated(spec.ContinuityFeature) {
		return
	}
	c := &n.continuity
	limited := n.driver.OfflineRestricted()
	if r.Batch == nil && now.Before(c.check) && c.last.Policy == c.policy && limited == c.last.Restricted {
		return
	}
	v, e := c.report(n.db, r.Batch, now, limited, n.sampleInterval())
	if e != nil {
		if r.Status.MeterError == "" {
			r.Status.MeterError = "读取待确认用量失败，请检查节点存储"
		}
		return
	}
	c.check = now.Add(10 * time.Second)
	prev := c.last
	prev.At = v.At
	if *v != prev || v.At-c.last.At >= 60000 || n.communication.force {
		r.Queue = v
	}
}
