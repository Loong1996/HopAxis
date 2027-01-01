package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/evidence"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const recordKey = "security/records-policy-v1"

type recordWindow struct {
	Epoch    string   `json:"epoch"`
	Base     int64    `json:"base"`
	Began    int64    `json:"began"`
	End      int64    `json:"end"`
	Nodes    []string `json:"nodes,omitempty"`
	Local    []string `json:"local,omitempty"`
	Services []string `json:"services,omitempty"`
}
type recordPolicy struct {
	Previous      *recordWindow `json:"previous,omitempty"`
	PurgedThrough int64         `json:"purged_through,omitempty"`
	Services      []string      `json:"services,omitempty"`
	Installed     bool          `json:"installed"`
	Generation    int64         `json:"generation"`
	Local         []string      `json:"local,omitempty"`
	LimitKbps     int           `json:"limit_kbps,omitempty"`
	WarnGiB       int64         `json:"warn_gib,omitempty"`

	Version int64    `json:"version"`
	Enabled bool     `json:"enabled"`
	Months  int      `json:"months"`
	Nodes   []string `json:"nodes"`
	Epoch   string   `json:"epoch,omitempty"`
	Began   int64    `json:"began,omitempty"`
	Ended   int64    `json:"ended,omitempty"`
	Base    int64    `json:"base,omitempty"`
	After   int64    `json:"after,omitempty"`
}

func (p *recordPolicy) allows(id string) bool {
	return p != nil && id != "" && (len(p.Nodes) == 0 || slices.Contains(p.Nodes, id))
}

type recordSource struct {
	Stream string `json:"-"`
	Last   uint64 `json:"last_seq,omitempty"`
	Local  bool   `json:"local,omitempty"`
	Count  int64  `json:"count,omitempty"`
	Bytes  int64  `json:"bytes,omitempty"`
	Sent   uint64 `json:"sent,omitempty"`
	Delay  int64  `json:"delay_ms,omitempty"`
	Fault  bool   `json:"fault,omitempty"`

	At     int64  `json:"at"`
	Queued int    `json:"queued"`
	Mode   string `json:"mode"`
	Lost   uint64 `json:"lost"`
}
type recordService struct {
	store      sync.Mutex
	lastClosed string
	wake       chan struct{}
	uploads    sync.RWMutex
	queries    map[string]*auditInquiry

	policy                       atomic.Pointer[recordPolicy]
	mu, cacheMu, history, change sync.Mutex
	archive                      *evidence.Archive
	cache                        []*recordIndex
	status                       map[string]recordSource
	fault                        bool
	capacity                     bool
	closing                      bool
}

func (s *recordService) permitted(id string) bool {
	p := s.policy.Load()
	return p != nil && p.Enabled && p.allows(id)
}
func (s *recordService) close() error {
	s.store.Lock()
	defer s.store.Unlock()
	s.closing = true
	if s.archive != nil {
		return s.archive.Close()
	}
	return nil
}
func (s *Server) archiveDB() (*evidence.Archive, error) {
	r := &s.records
	r.store.Lock()
	defer r.store.Unlock()
	if r.closing {
		return nil, errors.New("正在关闭审计存储")
	}
	if r.archive == nil {
		dir := s.options.AuditDir
		if dir == "" {
			dir = filepath.Join(s.options.DataDir, "security")
		}
		var a *evidence.Archive
		var e error
		if s.options.AuditServer != "" {
			a, e = evidence.OpenRemote(s.options.AuditServer, s.options.AuditClientDir)
		} else {
			a, e = evidence.Open(dir, s.auth.Root.Key)
		}
		if e != nil {
			return nil, e
		}
		r.archive = a
	}
	return r.archive, nil
}
func (s *Server) startRecords() error {
	p := &recordPolicy{Months: 6, Nodes: []string{}}
	if e := persist.Load(s.db, recordKey, p); e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if p.Version > 0 && p.Generation == 0 {
		p.Installed = true
		p.Generation = 1
	}
	s.records.wake = make(chan struct{}, 1)
	s.records.queries = map[string]*auditInquiry{}
	s.records.policy.Store(p)
	s.records.status = map[string]recordSource{}
	return nil
}

// Clamp month subtraction at month-end. time.AddDate alone rolls dates
// such as August 31 minus six months forward into March.
func recordCutoff(now time.Time, months int) int64 {
	now = now.UTC()
	last := time.Date(now.Year(), now.Month()-time.Month(months)+1, 0, now.Hour(), now.Minute(), now.Second(), now.Nanosecond(), time.UTC)
	return last.AddDate(0, 0, min(0, now.Day()-last.Day())).UnixMilli()
}
func (s *Server) runRecords(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	var gc time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-s.records.wake:
		}
		p := s.records.policy.Load()
		if p == nil || !p.Installed || p.Version == 0 {
			timer.Stop()
			continue
		}
		timer.Reset(3 * time.Second)
		s.records.uploads.RLock()
		if p != s.records.policy.Load() {
			s.records.uploads.RUnlock()
			continue
		}
		db, err := s.archiveDB()
		if err == nil {
			err = s.recordHistory(db, p)
		}
		if err == nil && time.Since(gc) > time.Minute {
			for range 16 {
				if ctx.Err() != nil || s.records.policy.Load() != p {
					break
				}
				var more bool
				more, err = db.Prune(recordCutoff(time.Now(), p.Months))
				if err != nil {
					break
				}
				if !more {
					gc = time.Now()
					break
				}
			}
		}
		capacity := false
		if err == nil && p.WarnGiB > 0 {
			var sum evidence.Summary
			sum, err = db.Summary()
			capacity = sum.Bytes >= p.WarnGiB*(1<<30)
		}
		s.records.mu.Lock()
		s.records.capacity = capacity
		s.records.fault = err != nil
		s.records.mu.Unlock()
		s.records.uploads.RUnlock()
	}
}
func init() {
	register(module{Run: func(ctx context.Context, s *Server) { s.runRecords(ctx) }, Routes: func(s *Server, mux *http.ServeMux) {
		mux.HandleFunc("POST "+spec.AuditPath, s.connectionUpload)
		mux.HandleFunc("POST "+spec.AuditReadPath, s.auditReply)
		s.adminRoute(mux, "GET /security/records", s.recordsOverview)
		s.adminRoute(mux, "POST /security/records", s.recordsAction)
	}})
}

func validConnection(v spec.ConnectionEvent) bool {
	if len(v.Session) < 8 || len(v.Session) > 64 || len(v.Listener) < 1 || len(v.Listener) > 96 || len(v.Branch) > 96 || v.Revision <= 0 || v.Start <= 0 || v.At < v.Start || v.At > time.Now().Add(10*time.Minute).UnixMilli() ||
		v.Protocol != "tcp" && v.Protocol != "udp" || !slices.Contains([]string{"open", "closed", "denied", "capacity", "limited", "setup_failed", "dial_failed", "filtered"}, v.Phase) {
		return false
	}
	if v.Peer == "" || v.Local == "" {
		return false
	}
	for _, x := range []string{v.Peer, v.Local, v.Remote, v.Outbound, v.Declared} {
		if x != "" {
			if a, e := netip.ParseAddrPort(x); e != nil || len(x) > 100 || a.Port() == 0 {
				return false
			}
		}
	}
	return true
}
func (s *Server) connectionUpload(w http.ResponseWriter, r *http.Request) {
	peer := nodePeer(r)
	if peer == nil || r.URL.RawQuery != "" || authorized(s.db, peer) != nil {
		write(w, nil, problem(403, "未授权的节点"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
	var u spec.AuditUpload
	var err error
	if r.Header.Get("Content-Type") == spec.AuditBinaryType {
		var raw []byte
		raw, err = io.ReadAll(r.Body)
		if err == nil {
			u, err = spec.DecodeAuditUpload(raw)
			if err == nil && r.Header.Get("X-HopAxis-Queue") != "" {
				u.Queued, err = strconv.Atoi(r.Header.Get("X-HopAxis-Queue"))
				if err == nil {
					u.Sent, err = strconv.ParseUint(r.Header.Get("X-HopAxis-Bytes"), 10, 64)
				}
				u.Mode = r.Header.Get("X-HopAxis-Mode")
				u.Fault = r.Header.Get("X-HopAxis-Fault") == "1"
			}
		}
	} else {
		err = decode(r, &u)
	}
	if err != nil || len(u.Stream) > 64 || u.LocalBytes < 0 || u.LocalCount < 0 || len(u.Causes) > 3 || len(u.Events) > 256 || u.Queued < 0 || u.Queued > 1025 || !slices.Contains([]string{"tcp", "https", "http", "mtls", "wss"}, u.Mode) ||
		(u.Batch == "") != (len(u.Events) == 0 && u.Lost == 0) || u.Batch != "" && (len(u.Batch) < 8 || len(u.Batch) > 80) {
		write(w, nil, problem(400, "无效的审计上报"))
		return
	}
	id := peer.Subject.CommonName
	s.records.uploads.RLock()
	defer s.records.uploads.RUnlock()
	if !s.records.policy.Load().Installed {
		write(w, nil, problem(403, "连接审计插件未安装"))
		return
	}
	if r.ContentLength > 0 {
		u.Sent += uint64(r.ContentLength)
	}
	ack, err := s.receiveRecords(id, u)
	if err != nil {
		write(w, nil, problem(503, "审计写入暂不可用"))
		return
	}
	write(w, ack, nil)
}
func (s *Server) receiveRecords(id string, u spec.AuditUpload) (spec.AuditAck, error) {
	svc := &s.records
	p := svc.policy.Load()
	now := time.Now().UTC().UnixMilli()
	ack := spec.AuditAck{Enabled: p != nil && p.Enabled && p.allows(id), Received: u.Batch}
	if p == nil || p.Version == 0 {
		if u.Batch != "" {
			return ack, errors.New("审计库尚未接管，保留节点批次")
		}
		return ack, nil
	}
	svc.mu.Lock()
	prev := svc.status[id]
	svc.mu.Unlock()
	missed := uint64(0)
	// A confirmed purge also fences old node queues, even after restart.
	if p.PurgedThrough > 0 && !p.Enabled {
		return ack, nil
	}
	if u.Batch != "" {
		if u.Stream != "" && prev.Stream == u.Stream && prev.Last > 0 && u.First > prev.Last+1 {
			missed = u.First - 1 - prev.Last
		}
		a, e := s.archiveDB()
		if e != nil {
			return ack, e
		}
		var records []evidence.Row
		indexes := map[int64]*recordIndex{}
		missing := u.Lost + missed
		var invalid, window, excess int
		cutoff := recordCutoff(time.Now(), p.Months)
		for i, v := range u.Events {
			// Never ingest an address outside its authorized collection window.
			if !validConnection(v) {
				missing++
				invalid++
				continue
			}
			if v.Start <= p.PurgedThrough {
				continue
			}
			services := p.Services
			allowed := p.allows(id) && !slices.Contains(p.Local, id) && v.Start >= p.Began && (p.Ended == 0 || v.At <= p.Ended)
			// Permit only the previous grant's in-flight tail when switching
			// storage. Local observations never enter the central archive.
			if prev := p.Previous; !allowed && prev != nil && v.Start >= prev.Began && v.At <= prev.End {
				allowed = (len(prev.Nodes) == 0 || slices.Contains(prev.Nodes, id)) && !slices.Contains(prev.Local, id)
				services = prev.Services
			}
			if !allowed || v.At < cutoff {
				window++
				missing++
				continue
			}
			idx, ok := indexes[v.Revision]
			if !ok {
				if len(indexes) >= 16 {
					excess++
					missing++
					continue
				}
				idx, e = s.recordLookup(v.Revision)
				if e != nil {
					return ack, e
				}
				indexes[v.Revision] = idx
			}
			row := evidence.Row{Kind: "connection", At: v.Start, Until: v.At, Received: now, Node: id, Revision: v.Revision, Event: &u.Events[i]}
			if idx == nil {
				row.Note = "未取得已提交版本，请结合任务回执核对"
			} else {
				idx.attribute(&row)
			}
			if len(services) > 0 && (len(row.Paths) != 1 || !slices.Contains(services, row.Paths[0].Service)) {
				window++
				missing++
				continue
			}
			if v.At > now+5000 {
				row.Note += " 节点时钟偏快"
			}
			records = append(records, row)
		}
		if missing > 0 {
			records = append(records, evidence.Row{Kind: "gap", At: now, Received: now, Node: id, Lost: missing, Note: fmt.Sprintf("内存 %d，磁盘队列 %d，写盘 %d，节点报告 %d，序号缺失 %d，格式或时间 %d，授权范围 %d，版本过多 %d", u.Causes["memory"], u.Causes["backlog"], u.Causes["disk"], u.Lost, missed, invalid, window, excess)})
		}
		missed = missing
		body, _ := json.Marshal([]any{u.Events, u.Lost})
		if err := a.Append("node/"+id+"/"+u.Batch, body, records); err != nil {
			return ack, err
		}
	}
	svc.mu.Lock()
	if u.Stream != "" && u.First > 0 && len(u.Events) > 0 {
		if prev.Stream != u.Stream {
			prev.Last = 0
		}
		prev.Stream = u.Stream
		prev.Last = max(prev.Last, u.First+uint64(len(u.Events))-1)
	}
	prev.At, prev.Mode, prev.Queued = now, u.Mode, u.Queued
	if u.Batch != "" {
		prev.Queued = max(0, u.Queued-1)
	}
	prev.Lost = max(prev.Lost, missed)
	prev.Fault, prev.Local, prev.Bytes, prev.Count, prev.Sent = u.Fault, u.Local, u.LocalBytes, u.LocalCount, u.Sent
	prev.Delay = 0
	if u.OldestMS > 0 {
		prev.Delay = max(0, now-u.OldestMS)
	}
	svc.status[id] = prev
	svc.mu.Unlock()
	return ack, nil
}

func (s *Server) recordsOverview(r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅主管理员可查阅审计档案")
	}
	p := s.records.policy.Load()
	var summary evidence.Summary
	s.records.mu.Lock()
	status, fault := maps.Clone(s.records.status), s.records.fault
	s.records.mu.Unlock()
	s.records.uploads.RLock()
	defer s.records.uploads.RUnlock()
	if p.Installed && p.Version > 0 && p == s.records.policy.Load() {
		a, e := s.archiveDB()
		if e != nil {
			fault = true
		} else if summary, e = a.Summary(); e != nil {
			fault = true
		}
	}
	return map[string]any{"policy": p, "summary": summary, "sources": status, "fault": fault, "remote": s.options.AuditServer != ""}, nil
}

type recordCommand struct {
	Local string `json:"local,omitempty"`
	lifecycleApproval
	Action string          `json:"action"`
	Reason string          `json:"reason"`
	Ref    string          `json:"ref"`
	Filter evidence.Filter `json:"filter"`
	Policy recordPolicy    `json:"policy"`
	IDs    []int64         `json:"ids"`
}

func (s *Server) recordsAction(r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅主管理员可查阅审计档案")
	}
	var cmd recordCommand
	if e := decode(r, &cmd); e != nil {
		return nil, e
	}
	cmd.Reason = strings.TrimSpace(cmd.Reason)
	cmd.Ref = strings.TrimSpace(cmd.Ref)
	if len(cmd.Reason) < 2 || len(cmd.Reason) > 240 || strings.ContainsAny(cmd.Reason+cmd.Ref, "\n\r\x00") || len(cmd.Ref) > 120 {
		return nil, problem(422, "请填写简短查询事由或变更说明")
	}
	svc := &s.records
	svc.change.Lock()
	defer svc.change.Unlock()
	p := svc.policy.Load()
	if cmd.Action == "install" || cmd.Action == "uninstall" || cmd.Action == "purge" && cmd.Local == "" {
		return s.auditLifecycle(r, cmd, p)
	}
	if !p.Installed {
		return nil, problem(409, "请在插件中心安装连接审计")
	}
	if cmd.Action == "policy" {
		if cmd.Policy.Version != p.Version {
			return nil, problem(409, "审计设置已更新")
		}
		next := recordPolicy{Previous: p.Previous, PurgedThrough: p.PurgedThrough, Services: cmd.Policy.Services, Installed: true, Generation: p.Generation, Enabled: cmd.Policy.Enabled, Months: cmd.Policy.Months, Version: p.Version + 1, Nodes: cmd.Policy.Nodes, Local: cmd.Policy.Local, LimitKbps: cmd.Policy.LimitKbps, WarnGiB: cmd.Policy.WarnGiB}
		if next.LimitKbps < 0 || next.LimitKbps > 10000000 || next.WarnGiB < 0 || next.WarnGiB > 10000000 || len(next.Local) > 1000 {
			return nil, problem(422, "请检查限速、容量和节点范围")
		}
		if len(next.Services) > 500 {
			return nil, problem(422, "最多可指定 500 条线路")
		}
		slices.Sort(next.Services)
		next.Services = slices.Compact(next.Services)
		slices.Sort(next.Local)
		next.Local = slices.Compact(next.Local)
		if next.Months < 1 || next.Months > 60 || len(next.Nodes) > 1000 {
			return nil, problem(422, "保留期为 1–60 个月，节点最多 1000 个")
		}
		if !next.Enabled && p.Enabled {
			next.Nodes = slices.Clone(p.Nodes)
			next.Local = slices.Clone(p.Local)
			next.Services = slices.Clone(p.Services)
		}
		slices.Sort(next.Nodes)
		if len(slices.Compact(slices.Clone(next.Nodes))) != len(next.Nodes) {
			return nil, problem(422, "节点选择重复")
		}
		// Revoking collection must work even if the remote archive is down.
		var a *evidence.Archive
		var err error
		if next.Enabled {
			if a, err = s.archiveDB(); err != nil {
				return nil, problem(503, "无法打开审计库")
			}
			if err = s.recordHistory(a, p); err != nil {
				return nil, problem(503, "审计归档尚未同步，请检查存储")
			}
		}
		next.Epoch, next.Began, next.Ended, next.After, next.Base = p.Epoch, p.Began, p.Ended, p.After, p.Base
		changed := next.Enabled != p.Enabled || !slices.Equal(next.Nodes, p.Nodes) || !slices.Equal(next.Local, p.Local) || !slices.Equal(next.Services, p.Services)
		now := time.Now().UnixMilli()
		err = s.approveLifecycle(r, cmd.lifecycleApproval, func(tx *sql.Tx) error {
			cur, e := current(tx)
			if e != nil {
				return e
			}
			for _, id := range next.Services {
				if next.Enabled && !slices.ContainsFunc(cur.Catalog.Services, func(v spec.Service) bool { return v.ID == id }) {
					return problem(422, "请选择现有线路")
				}
			}
			for _, id := range next.Local {
				if _, ok := getNode(cur.Catalog, id); next.Enabled && (!ok || !next.allows(id)) {
					return problem(422, "本地留存节点必须在采集范围内")
				}
			}
			for _, id := range next.Nodes {
				if _, ok := getNode(cur.Catalog, id); next.Enabled && !ok {
					return problem(422, "请选择现有节点")
				}
			}
			if changed && p.Enabled {
				next.Previous = &recordWindow{Epoch: p.Epoch, Base: p.Base, Began: p.Began, End: now, Nodes: p.Nodes, Local: p.Local, Services: p.Services}
			}
			if changed && next.Enabled {
				next.Epoch = identity.Random()
				next.Began = now
				next.Ended = 0
				next.Base = cur.Revision
				if e = tx.QueryRow("SELECT coalesce(max(seq),0) FROM events").Scan(&next.After); e != nil {
					return e
				}
			} else if changed {
				next.Ended = now
			}
			if e = persist.Save(tx, recordKey, next); e != nil {
				return e
			}
			if e = audit(tx, "admin", "records_policy", fmt.Sprintf("version=%d enabled=%t months=%d nodes=%d %s", next.Version, next.Enabled, next.Months, len(next.Nodes), cmd.Reason)); e != nil {
				return e
			}
			for _, n := range cur.Catalog.Nodes {
				persist.Notify(tx, "task", n.ID)
			}
			return nil
		}, func() { svc.policy.Store(&next) })
		if err != nil {
			return nil, err
		}
		svc.kick()
		if next.Enabled {
			if e := s.recordHistory(a, &next); e != nil {
				return nil, e
			}
		}
		return next, nil
	}
	if p.Version == 0 {
		return nil, problem(409, "尚未建立审计档案")
	}
	scope := memberHash([]any{cmd.Filter, cmd.IDs})
	object := cmd.Reason + " case=" + cmd.Ref + " scope=" + scope
	if cmd.Local != "" {
		return s.localRecords(r, cmd, object, p)
	}
	a, err := s.archiveDB()
	if err != nil {
		return nil, err
	}
	if err = s.recordHistory(a, p); err != nil {
		return nil, err
	}
	switch cmd.Action {
	case "search":
		if e := cmd.Filter.Validate(); e != nil {
			return nil, problem(422, e.Error())
		}
		if err = audit(s.db, "admin", "records_search", object); err != nil {
			return nil, err
		}
		rows, e := a.Search(cmd.Filter, 101)
		if e != nil {
			return nil, e
		}
		more := len(rows) > 100
		return map[string]any{"rows": rows[:min(100, len(rows))], "more": more}, nil
	case "hold", "release", "export":
		if cmd.Ref == "" {
			return nil, problem(422, "请填写调查或保全编号")
		}
		if err = s.approveLifecycle(r, cmd.lifecycleApproval, func(tx *sql.Tx) error { return audit(tx, "admin", "records_"+cmd.Action+"_review", object) }); err != nil {
			return nil, err
		}
		if cmd.Action == "export" {
			if err = cmd.Filter.Validate(); err != nil {
				return nil, problem(422, err.Error())
			}
			return s.exportRecords(a, cmd, object)
		}
		if err = a.Hold(cmd.IDs, cmd.Ref, cmd.Action == "release"); err != nil {
			return nil, problem(409, "请检查所选记录及其保全编号")
		}
		return map[string]int{"affected": len(cmd.IDs)}, audit(s.db, "admin", "records_"+cmd.Action, object)
	}
	return nil, problem(400, "未知审计操作")
}
