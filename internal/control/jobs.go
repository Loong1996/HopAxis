package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A pending job pins both versions. Its cursor and the next Node assignment
// are committed together, including during reverse-order compensation.
type deployment struct {
	Job      spec.Job
	Next     snapshot
	Previous snapshot
}

func (s *Server) preview(actor string, base int64, c spec.Catalog, rollback *int64) (spec.Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out spec.Preview
	cur, e := current(s.db)
	if e != nil {
		return out, e
	}
	if rollback != nil {
		old, err := read[snapshot](s.db, "SELECT body FROM versions WHERE revision=?", *rollback)
		if err != nil {
			return out, err
		}
		base = cur.Revision
		c = old.Catalog
	}
	if base != cur.Revision {
		return out, problem(409, "配置已有更新，请刷新后重新预览")
	}
	if len(c.Nodes) > 1000 || len(c.Services) > 5000 || len(c.Templates) > 2000 || len(c.Mappings) > 5000 {
		return out, problem(400, "本次变更超出资源数量限制")
	}
	if err := authorizeRemoval(s.db, actor, cur.Catalog, c); err != nil {
		return out, err
	}
	plan, e := planner.Build(c, cur.Plan)
	if e != nil {
		return out, problem(422, e.Error())
	}
	if !reflect.DeepEqual(c, cur.Catalog) && len(plan.Changes) == 0 {
		plan.Changes = []string{"更新资源目录，不改变当前监听"}
	}
	for id, p := range s.plans {
		if time.Now().After(p.expires) {
			delete(s.plans, id)
		}
	}
	if len(s.plans) >= 128 {
		return out, problem(429, "待确认预览过多，请稍后重试")
	}
	out = spec.Preview{ID: identity.Random(), Plan: plan}
	s.plans[out.ID] = preview{actor, time.Now().Add(5 * time.Minute), base, snapshot{Catalog: c, Plan: plan}}
	return out, nil
}

// Removing a registered Node implicitly revokes its certificate. Check twice
// since a pending enrollment may complete between preview and application.
func authorizeRemoval(db persist.DB, actor string, old, next spec.Catalog) error {
	if actor == "admin" {
		return nil
	}
	for _, node := range old.Nodes {
		if _, exists := getNode(next, node.ID); exists {
			continue
		}
		var count int
		if err := db.QueryRow("SELECT count(*) FROM nodes WHERE id=?", node.ID).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return problem(403, "含身份或登记凭据的节点只能由管理员移除")
		}
	}
	return nil
}

func listeners(p spec.Plan, id string) []spec.Listener {
	var out []spec.Listener
	for _, l := range p.Listeners {
		if l.NodeID == id {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func required(tx *sql.Tx, before, after spec.Plan) ([]string, error) {
	order := slices.Clone(after.Order)
	for _, p := range []spec.Plan{after, before} {
		for _, l := range p.Listeners {
			if !slices.Contains(order, l.NodeID) {
				order = append(order, l.NodeID)
			}
		}
	}
	var ids []string
	for _, id := range order {
		next := listeners(after, id)
		if reflect.DeepEqual(listeners(before, id), next) {
			continue
		}
		n, e := status(tx, id)
		if e != nil {
			return nil, e
		}
		if n.Diverged {
			return nil, problem(409, fmt.Sprintf("节点 %s 版本与控制器不一致，请先核对恢复数据", id))
		}
		if !n.Online {
			return nil, problem(409, fmt.Sprintf("节点 %s 尚未登记或已离线，请先单独保存节点并完成接入", id))
		}
		for _, l := range next {
			driver := l.Driver
			if l.Tunnel != nil {
				driver = "gost-relay"
			}
			if !slices.Contains(n.Drivers, driver) {
				return nil, problem(409, fmt.Sprintf("节点 %s 未提供 %s 驱动", id, driver))
			}
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func active(db persist.DB) (deployment, error) {
	var d deployment
	e := persist.Load(db, "deployment", &d)
	if errors.Is(e, sql.ErrNoRows) {
		return deployment{}, nil
	}
	return d, e
}
func (s *Server) apply(actor, id string) (spec.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result spec.Job
	err := s.db.Update(func(tx *sql.Tx) error {
		old, e := read[spec.Job](tx, "SELECT body FROM jobs WHERE id=?", id)
		if e == nil && old.Actor == actor {
			result = old
			return nil
		}
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		p, ok := s.plans[id]
		if !ok || p.actor != actor || time.Now().After(p.expires) {
			return problem(409, "预览不存在或已过期，请重新预览")
		}
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != "" {
			return problem(409, "另一变更仍在执行或回退中")
		}
		cur, e := current(tx)
		if e != nil {
			return e
		}
		if cur.Revision != p.base {
			return problem(409, "原版本已改变，请重新预览")
		}
		if err := authorizeRemoval(tx, actor, cur.Catalog, p.next.Catalog); err != nil {
			return err
		}
		ids, e := required(tx, cur.Plan, p.next.Plan)
		if e != nil {
			return e
		}
		j := spec.Job{ID: id, Status: "pending", Nodes: ids, Changes: p.next.Plan.Changes, Actor: actor, CreatedAt: time.Now().UTC()}
		row, e := tx.Exec("INSERT INTO jobs(id,body) VALUES(?,?)", id, "{}")
		if e != nil {
			return e
		}
		j.Revision, e = row.LastInsertId()
		if e != nil {
			return e
		}
		p.next.Revision = j.Revision
		d = deployment{j, p.next, cur}
		if e = audit(tx, actor, "apply", id); e != nil {
			return e
		}
		if e = d.advance(tx); e != nil {
			return e
		}
		result = d.Job
		return nil
	})
	if err == nil {
		delete(s.plans, id)
	}
	return result, err
}
func (s *Server) cancel(actor, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != id || d.Job.Status != "pending" {
			return problem(409, "当前作业不可取消")
		}
		if e = audit(tx, actor, "cancel", id); e != nil {
			return e
		}
		d.rollback("管理员取消变更")
		return d.advance(tx)
	})
}
func (d *deployment) rollback(why string) {
	d.Job.Error = why
	d.Job.Status = "rolling_back"
	// The in-flight Node may have applied without returning its acknowledgement.
	d.Job.Nodes = slices.Clone(d.Job.Nodes[:d.Job.Completed+1])
	slices.Reverse(d.Job.Nodes)
	d.Job.Completed = 0
}
func (d *deployment) advance(tx *sql.Tx) error {
	j := &d.Job
	j.UpdatedAt = time.Now().UTC()
	if j.Completed == len(j.Nodes) {
		if j.Status == "pending" {
			if e := commitVersion(tx, d.Next, *j); e != nil {
				return e
			}
			j.Status = "succeeded"
		} else {
			j.Status = "failed"
			if e := audit(tx, j.Actor, "rolled_back", j.ID); e != nil {
				return e
			}
		}
		if _, e := tx.Exec("DELETE FROM kv WHERE k='deployment'"); e != nil {
			return e
		}
	} else {
		id := j.Nodes[j.Completed]
		snap, gen := d.Next, 2*j.Revision
		if j.Status == "rolling_back" {
			snap = d.Previous
			gen++
		}
		a := spec.Assignment{Operation: identity.Random(), Generation: gen, Revision: snap.Revision, Listeners: listeners(snap.Plan, id)}
		if e := hydrate(tx, &a); e != nil {
			return e
		}
		b, e := json.Marshal(a)
		if e != nil {
			return e
		}
		if _, e = tx.Exec("INSERT INTO assignments VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", id, b); e != nil {
			return e
		}
		if e = persist.Save(tx, "deployment", d); e != nil {
			return e
		}
	}
	b, e := json.Marshal(j)
	if e != nil {
		return e
	}
	_, e = tx.Exec("UPDATE jobs SET body=? WHERE id=?", b, j.ID)
	return e
}

type relaySecret struct {
	CA                 string
	Server             identity.Pair
	Username, Password string
}

// Inject per-tunnel secrets only in the specific Node delivery, never into
// the preview, audit trail or the catalog returned to administration clients.
func hydrate(tx *sql.Tx, a *spec.Assignment) error {
	for i := range a.Listeners {
		l := &a.Listeners[i]
		if l.Tunnel == nil {
			continue
		}
		t := *l.Tunnel
		l.Tunnel = &t
		key := t.RelayID
		if key == "" {
			return errors.New("找不到隧道出口")
		}
		t.ServerName = "relay.hopaxis.internal"
		var secret relaySecret
		err := persist.Load(tx, "relay/"+key, &secret)
		if errors.Is(err, sql.ErrNoRows) {
			ca, e := identity.Authority("HopAxis Relay")
			if e != nil {
				return e
			}
			cert, e := ca.Server(t.ServerName, t.ServerName)
			if e != nil {
				return e
			}
			secret = relaySecret{ca.Cert, cert, identity.Random(), identity.Random()}
			err = persist.Save(tx, "relay/"+key, secret)
		}
		if err != nil {
			return err
		}
		t.Username, t.Password = secret.Username, secret.Password
		if t.Endpoint == "" {
			t.Cert, t.Key = secret.Server.Cert, secret.Server.Key
		} else {
			t.CA = secret.CA
		}
	}
	return nil
}
