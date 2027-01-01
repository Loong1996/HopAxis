package control

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Only enum codes and bounded numbers reach the archive. Even a malformed
// nested log containing credentials is never copied or pattern-redacted.
const supportMaxBytes = 1 << 20

var supportVersion = regexp.MustCompile(`^v[0-9]{1,2}\.[0-9]{1,4}\.[0-9]{1,5}$`)
var supportCapabilities = []string{"native", "gost", "realm", "gost-relay", "nftables", "iptables", "nginx", "socat", "external", "fxp-v1", "fxp-v2udp", "fxp-v3", spec.ManagedWGFeature, spec.StreamFeature, spec.CommunicationFeature, spec.RestartFeature, spec.FXPRouteFeature, spec.SharedFeature, spec.FilterFeature, spec.BonusFeature, spec.EntryGateFeature, spec.NICLimitFeature, spec.SupportFeature}

type supportRow struct {
	Node  string `json:"node"`
	Label string `json:"label"`
	State string `json:"state"`
}
type supportView struct {
	ID       string       `json:"id"`
	Started  int64        `json:"started,omitempty"`
	Until    int64        `json:"until"`
	Expires  int64        `json:"expires"`
	Rows     []supportRow `json:"rows"`
	Revision int64        `json:"revision"`
	Limit    int          `json:"limit"`
}
type supportDetail struct {
	Runtime  spec.SupportReceipt `json:"runtime"`
	Version  string              `json:"version"`
	Drivers  []string            `json:"drivers,omitempty"`
	Applied  int64               `json:"applied,omitempty"`
	Rejected int64               `json:"rejected,omitempty"`
	CPU      *float64            `json:"cpu,omitempty"`
	Memory   *float64            `json:"memory,omitempty"`
	Disk     *float64            `json:"disk,omitempty"`
	Problems []string            `json:"problems,omitempty"`
}
type supportPackHeader struct {
	Panel   []panelEvent        `json:"panel,omitempty"`
	Runtime spec.SupportReceipt `json:"runtime"`
	Version string              `json:"version"`
	At      int64               `json:"at"`
	States  map[string]string   `json:"states"`
	Jobs    map[string]int      `json:"jobs"`
	Probes  map[string]int      `json:"probes"`
	Recent  []spec.SupportEvent `json:"recent,omitempty"`
}
type supportBatch struct {
	owner   string
	data    supportView
	nodes   map[string]int
	keys    map[string]string
	details map[string]supportDetail
	head    supportPackHeader
}
type supportCommand struct {
	ID      string   `json:"id"`
	Action  string   `json:"action"`
	Nodes   []string `json:"nodes"`
	Confirm bool     `json:"confirm"`
}

func safeSupportVersion(version string) string {
	if supportVersion.MatchString(version) {
		return version
	}
	return "unversioned"
}
func (s *Server) supportHead(tx *sql.Tx, now time.Time) (supportPackHeader, error) {
	h := supportPackHeader{At: now.Unix(), Runtime: spec.SupportSnapshot(""), Version: safeSupportVersion(s.options.Version), States: map[string]string{}, Jobs: map[string]int{}, Probes: map[string]int{}}
	jobs, e := list[spec.Job](tx, "SELECT body FROM jobs ORDER BY revision DESC LIMIT 50")
	if e != nil {
		return h, e
	}
	for _, j := range jobs {
		if slices.Contains([]string{"pending", "failed", "succeeded", "rolling_back"}, j.Status) {
			h.Jobs[j.Status]++
		}
	}
	if s.appEnabled("observe") {
		recent, e := list[probeRun](tx, "SELECT body FROM observe_tasks ORDER BY created DESC LIMIT 30")
		if e != nil {
			return h, e
		}
		for _, task := range recent {
			for _, step := range task.Summary.Steps {
				if k := step.Result.Status; slices.Contains([]string{"done", "failed", "running", "pending", "queued"}, k) {
					h.Probes[k]++
				}
			}
		}
	}
	rows, e := tx.Query("SELECT at,actor,action,object FROM events ORDER BY seq DESC LIMIT 200")
	if e != nil {
		return h, e
	}
	defer rows.Close()
	for rows.Next() {
		var at, who, action, obj string
		if e = rows.Scan(&at, &who, &action, &obj); e != nil {
			return h, e
		}
		if !slices.Contains([]string{"apply", "rollback", "revoke", "enrolled", "maintenance", "login", "kernel_install", "cancel", "notifications", "controller_upgrade", "controller_rollback"}, action) {
			continue
		}
		t, e := time.Parse(time.RFC3339, at)
		if e == nil && now.Sub(t) < 24*time.Hour && !t.After(now) {
			h.Recent = append(h.Recent, spec.SupportEvent{Code: action, At: t.Unix()})
		}
		if len(h.Recent) >= 50 {
			break
		}
	}
	return h, rows.Err()
}
func newSupport(tx *sql.Tx, ids []string, owner string, now time.Time) (*supportBatch, error) {
	if len(ids) < 1 || len(ids) > 32 {
		return nil, problem(422, "请勾选 1–32 台节点")
	}
	cur, e := current(tx)
	if e != nil {
		return nil, e
	}
	if e := featureCheck(tx, "support", ids...); e != nil {
		return nil, e
	}
	b := &supportBatch{owner: owner, data: supportView{ID: identity.Random(), Revision: cur.Revision, Limit: supportMaxBytes, Until: now.Unix() + 120, Expires: now.Unix() + 120}, nodes: map[string]int{}, keys: map[string]string{}, details: map[string]supportDetail{}}
	for i, id := range ids {
		if _, ok := getNode(cur.Catalog, id); !ok || slices.Contains(ids[:i], id) {
			return nil, problem(422, "存在未知或重复的节点")
		}
		st, e := status(tx, id)
		if e != nil {
			return nil, e
		}
		row := supportRow{Node: id, Label: fmt.Sprintf("node-%02d", i+1)}
		switch {
		case !st.Enrolled:
			row.State = "unregistered"
		case !st.Online:
			row.State = "offline"
		case st.Diverged:
			row.State = "diverged"
		case !slices.Contains(st.Drivers, spec.SupportFeature):
			row.State = "unsupported"
		default:
			row.State = "ready"
			b.keys[id], e = streamPeerID(tx, id)
			if e != nil {
				return nil, e
			}
		}
		b.nodes[id] = i
		b.data.Rows = append(b.data.Rows, row)
	}
	return b, nil
}
func (b *supportBatch) expire(now time.Time) {
	if b.data.Started != 0 && now.Unix() >= b.data.Until {
		for i, r := range b.data.Rows {
			if r.State == "requested" {
				b.data.Rows[i].State = "timeout"
			} else if r.State == "waiting" {
				b.data.Rows[i].State = "unresponsive"
			}
		}
	}
}
func (b *supportBatch) view(now time.Time) supportView {
	b.expire(now)
	out := b.data
	out.Rows = slices.Clone(out.Rows)
	return out
}
func (s *Server) captureSupport(r spec.Report, reply *spec.Reply, fp string, now time.Time) {
	if !slices.Contains(r.Status.Drivers, spec.SupportFeature) {
		return
	}
	reply.Features = append(reply.Features, spec.SupportFeature)
	if a := r.Support; a != nil && len(a.ID) == 26 {
		reply.SupportAck = a.ID
	}
	b := s.support
	if b == nil || b.data.Started == 0 || b.data.Until <= now.Unix() || !now.Before(s.sessions[b.owner]) {
		return
	}
	id := r.Status.ID
	i, ok := b.nodes[id]
	if !ok {
		return
	}
	row := &b.data.Rows[i]
	if row.State != "waiting" && row.State != "requested" {
		return
	}
	if b.keys[id] != fp {
		row.State = "revoked"
		return
	}
	if a := r.Support; a != nil && a.ID == b.data.ID {
		if !a.Valid(now) || a.Failed {
			row.State = "failed"
			return
		}
		v := supportDetail{Runtime: *a, Version: safeSupportVersion(r.Status.Version), Applied: r.Applied, Rejected: r.Rejected}
		v.Runtime.ID = ""
		v.Runtime.Events = slices.Clone(a.Events)
		for _, known := range supportCapabilities {
			if slices.Contains(r.Status.Drivers, known) {
				v.Drivers = append(v.Drivers, known)
			}
		}
		if r.Status.Error != "" {
			v.Problems = append(v.Problems, "driver")
		}
		if r.Status.MeterError != "" {
			v.Problems = append(v.Problems, "meter")
		}
		if res := r.Status.Resources; res != nil && res.SampledAt.After(now.Add(-2*time.Minute)) {
			v.CPU, v.Memory, v.Disk = res.CPU, res.Memory, res.Disk
		}
		b.details[row.Label] = v
		row.State = "done"
		return
	}
	row.State = "requested"
	reply.Support = &spec.SupportRequest{ID: b.data.ID, Until: b.data.Until}
}
func (b *supportBatch) zip(now time.Time) ([]byte, error) {
	b.expire(now)
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	remaining := supportMaxBytes
	add := func(path string, payload any) error {
		body, e := json.MarshalIndent(payload, "", "  ")
		if e != nil {
			return e
		}
		remaining -= len(body)
		if remaining < 0 {
			return problem(422, "支持包超过 1 MiB，请减少节点数")
		}
		f, e := z.Create(path)
		if e != nil {
			return e
		}
		_, e = f.Write(body)
		return e
	}
	for _, r := range b.data.Rows {
		b.head.States[r.Label] = r.State
		if v, ok := b.details[r.Label]; ok {
			if e := add(r.Label+".json", v); e != nil {
				return nil, e
			}
		}
	}
	if e := add("controller.json", b.head); e != nil {
		return nil, e
	}
	if e := z.Close(); e != nil {
		return nil, e
	}
	if buf.Len() > supportMaxBytes {
		return nil, problem(422, "请减少节点数")
	}
	return buf.Bytes(), nil
}
func (s *Server) supportAPI(m *http.ServeMux) {
	s.adminRoute(m, "POST /panel-logs", s.panelLogs)
	s.adminRoute(m, "GET /support-packs", func(r *http.Request) (any, error) {
		session := browserHash(r, cookieName)
		s.mu.Lock()
		defer s.mu.Unlock()
		now := time.Now()
		if s.support == nil || s.support.data.Expires <= now.Unix() || s.support.owner != session {
			return supportView{}, nil
		}
		return s.support.view(now), nil
	})
	s.adminRoute(m, "POST /support-packs", func(r *http.Request) (any, error) {
		var cmd supportCommand
		if e := decode(r, &cmd); e != nil {
			return nil, e
		}
		session := browserHash(r, cookieName)
		s.mu.Lock()
		defer s.mu.Unlock()
		now := time.Now()
		if !now.Before(s.sessions[session]) {
			return nil, problem(401, "管理员登录已过期")
		}
		b := s.support
		if b != nil && !now.Before(s.sessions[b.owner]) {
			b = nil
			s.support = nil
		}
		if cmd.Action == "preview" {
			if b != nil && b.data.Expires > now.Unix() && b.owner != session {
				return nil, problem(409, "另一会话正在准备诊断包")
			}
			if b != nil && b.data.Started > 0 && b.data.Expires > now.Unix() {
				return nil, problem(409, "请先清除当前诊断包")
			}
			var next *supportBatch
			e := s.db.Update(func(tx *sql.Tx) error { var e error; next, e = newSupport(tx, cmd.Nodes, session, now); return e })
			if e != nil {
				return nil, e
			}
			s.support = next
			s.expireSupport(next.data.ID, next.data.Expires)
			return next.view(now), nil
		}
		if b == nil || b.owner != session || b.data.ID != cmd.ID || now.Unix() >= b.data.Expires {
			return nil, problem(404, "未找到本次会话的诊断包")
		}
		switch cmd.Action {
		case "collect":
			if !cmd.Confirm || b.data.Started != 0 {
				return nil, problem(409, "请重新预览范围")
			}
			var h supportPackHeader
			e := s.db.Update(func(tx *sql.Tx) error {
				cur, e := current(tx)
				if e != nil {
					return e
				}
				if cur.Revision != b.data.Revision {
					return problem(409, "目录已变化，请重新预览")
				}
				features, e := readFeatures(tx)
				if e != nil {
					return e
				}
				for id := range b.nodes {
					if e = features.allow(id, "support"); e != nil {
						return e
					}
				}
				for id, fp := range b.keys {
					next, e := streamPeerID(tx, id)
					if e != nil || next != fp {
						return problem(409, "节点身份已变化，请重新预览")
					}
				}
				h, e = s.supportHead(tx, now)
				if e != nil {
					return e
				}
				return audit(tx, "admin", "support_collect", fmt.Sprint(len(b.nodes)))
			})
			if e != nil {
				return nil, e
			}
			h.Panel = s.journal.read(panelFilter{Since: now.Add(-24 * time.Hour).Unix()}, 100).Rows
			b.head = h
			b.data.Started = now.Unix()
			b.data.Until = now.Unix() + 90
			b.data.Expires = now.Unix() + 1800
			s.expireSupport(b.data.ID, b.data.Expires)
			for id, i := range b.nodes {
				if b.data.Rows[i].State == "ready" {
					b.data.Rows[i].State = "waiting"
					s.wakeNode(id)
				}
			}
			return b.view(now), nil
		case "download":
			if b.data.Started == 0 {
				return nil, problem(409, "请先确认收集")
			}
			archive, e := b.zip(now)
			if e != nil {
				return nil, e
			}
			if e = audit(s.db, "admin", "support_download", fmt.Sprint(len(b.details))); e != nil {
				return nil, e
			}
			return map[string]any{"zip": archive, "bytes": len(archive)}, nil
		case "discard":
			if e := audit(s.db, "admin", "support_discard", fmt.Sprint(len(b.nodes))); e != nil {
				return nil, e
			}
			s.support = nil
			return supportView{}, nil
		default:
			return nil, problem(422, "无效操作")
		}
	})
}
func (s *Server) expireSupport(id string, until int64) {
	if s.supportTimer != nil {
		s.supportTimer.Stop()
	}
	s.supportTimer = time.AfterFunc(time.Until(time.Unix(until, 0)), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.support != nil && s.support.data.ID == id && s.support.data.Expires == until {
			s.support = nil
		}
	})
}
func init() { register(module{Routes: (*Server).supportAPI}) }
