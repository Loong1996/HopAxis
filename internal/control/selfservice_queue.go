package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Each account has a bounded history and one FIFO head. The global list
// contains only accounts with work, never their rules or session credentials.
const selfReady = "self-queue/ready"
const selfHistory = 16

type selfTaskHead struct {
	ID      string `json:"id"`
	At      int64  `json:"at"`
	Total   int    `json:"total"`
	Pending int    `json:"pending"`
	Failed  int    `json:"failed"`
	Slot    int    `json:"slot"`
}
type selfTask struct {
	ID        string
	Protected []string
	Rows      []selfBatchResult
	Order     []int
	Input     []selfBatchRow `json:"-"`
	Binding   []string
	Job       string
}

func selfQueueKey(account string) string { return "self-queue/" + identity.Hash(account) }
func (h selfTaskHead) key(account string) string {
	return fmt.Sprintf("%s/%d", selfQueueKey(account), h.Slot)
}
func (h selfTaskHead) load(db persist.DB, account string) (selfTask, error) {
	var task selfTask
	if err := persist.Load(db, h.key(account), &task); err != nil {
		return task, err
	}
	if task.ID != h.ID || len(task.Rows) != h.Total || len(task.Order) != h.Pending || len(task.Binding) != h.Total {
		return task, errors.New("客户批量记录不完整")
	}
	return task, nil
}

// Inputs can be as large as 2 MiB. Keep them immutable and read only the
// block containing the current item. Reusing a history slot erases the tail.
const selfInputSize = 32

type selfInputBlock struct {
	Task string
	Rows []selfBatchRow
}

func (h selfTaskHead) block(account string, i int) string {
	return fmt.Sprintf("%s/input/%d", h.key(account), i)
}
func (h selfTaskHead) input(db persist.DB, account string, n int) ([]selfBatchRow, error) {
	var block selfInputBlock
	if err := persist.Load(db, h.block(account, n), &block); err != nil {
		return nil, err
	}
	if block.Task != h.ID || len(block.Rows) != min(selfInputSize, h.Total-n*selfInputSize) {
		return nil, errors.New("客户任务输入已变化")
	}
	return block.Rows, nil
}

func selfTaskBinding(cur snapshot, rec selfRecord, item selfCommand) string {
	prior, _ := meteredService(cur.Catalog, item.ID)
	src := rec.sourceHandle(item.Account, item.Source)
	if item.ID != "" && item.Source == "" {
		src = rec.source(selfSourceID(prior))
	}
	// Manual grants share the account revision with grouping and previous
	// jobs. Pin the actual grant and epoch instead of unrelated mutations.
	if src.ID == manualSelfSource {
		src.Version = rec.ManualReview
	}
	return memberHash([]any{prior, src})
}
func (task selfTask) save(tx *sql.Tx, account string, heads []selfTaskHead, i int) error {
	h := &heads[i]
	h.Pending = len(task.Order)
	h.Failed = 0
	for _, r := range task.Rows {
		if r.State == "failed" {
			h.Failed++
		}
	}
	if err := persist.Save(tx, h.key(account), task); err != nil {
		return err
	}
	if err := persist.Save(tx, selfQueueKey(account), heads); err != nil {
		return err
	}
	var ready []string
	if err := tgLoad(tx, selfReady, &ready); err != nil {
		return err
	}
	ready = slices.DeleteFunc(ready, func(s string) bool { return s == account })
	if slices.ContainsFunc(heads, func(h selfTaskHead) bool { return h.Pending > 0 }) {
		ready = append(ready, account)
	}
	return persist.Save(tx, selfReady, ready)
}
func selfTaskRule(item selfCommand) (json.RawMessage, error) {
	item.Account = ""
	item.Revision = 0
	item.Version = 0
	item.Preview = false
	raw, err := json.Marshal(item)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	for _, k := range []string{"account", "revision", "version"} {
		delete(fields, k)
	}
	return json.Marshal(fields)
}
func enqueueSelf(tx *sql.Tx, cmd selfCommand, cur snapshot, rec selfRecord, scope selfScope, rows []selfBatchResult, items []selfCommand, order []int) (any, error) {
	var heads []selfTaskHead
	if err := tgLoad(tx, selfQueueKey(cmd.Account), &heads); err != nil {
		return nil, err
	}
	slot := len(heads)
	if slot >= selfHistory {
		i := slices.IndexFunc(heads, func(h selfTaskHead) bool { return h.Pending == 0 })
		if i < 0 {
			return nil, problem(429, "后台任务较多，请等待当前任务完成")
		}
		slot = heads[i].Slot
		for n := (len(rows) + selfInputSize - 1) / selfInputSize; n*selfInputSize < heads[i].Total; n++ {
			if err := persist.Save(tx, heads[i].block(cmd.Account, n), nil); err != nil {
				return nil, err
			}
		}
		heads = slices.Delete(heads, i, i+1)
	}
	t := selfTask{ID: identity.Random(), Protected: scope.protected, Rows: rows, Input: slices.Clone(cmd.Batch.Rows), Binding: make([]string, len(rows))}
	for i, item := range items {
		if item.Action == "" {
			t.Input[i].Rule = json.RawMessage(`{}`)
		}
	}
	for _, i := range order {
		item := items[i]
		// Persist resolved list entries for retries. Do not retain authentication
		// fields in commands, even though the original submitter was authenticated.
		if item.Action != "" {
			var e error
			t.Input[i].Rule, e = selfTaskRule(item)
			if e != nil {
				return nil, e
			}
		}
		t.Rows[i].Input = nil
		if t.Rows[i].State != "ready" {
			continue
		}
		t.Binding[i] = selfTaskBinding(cur, rec, items[i])
		t.Rows[i].State = "queued"
		t.Rows[i].ID = ""
		t.Order = append(t.Order, i)
	}
	heads = append(heads, selfTaskHead{ID: t.ID, At: time.Now().Unix(), Total: len(rows), Slot: slot})
	for i := 0; i < len(t.Input); i += selfInputSize {
		block := selfInputBlock{t.ID, t.Input[i:min(i+selfInputSize, len(t.Input))]}
		if err := persist.Save(tx, heads[len(heads)-1].block(cmd.Account, i/selfInputSize), block); err != nil {
			return nil, err
		}
	}
	if err := t.save(tx, cmd.Account, heads, len(heads)-1); err != nil {
		return nil, err
	}
	if err := audit(tx, "selfservice:portal:"+cmd.Account, "self_batch_queue", fmt.Sprintf("%s rows=%d", t.ID, len(t.Order))); err != nil {
		return nil, err
	}
	reply := map[string]any{"status": "queued", "task": t.ID, "accepted": len(t.Order)}
	raw, err := json.Marshal(reply)
	if err != nil {
		return nil, err
	}
	return reply, persist.Save(tx, selfReceiptKey(cmd, false), selfReceipt{Digest: selfServiceRequestHash(cmd), Response: raw})
}

func init() {
	register(module{App: "commerce", Run: runSelfQueue, Routes: func(s *Server, m *http.ServeMux) {
		m.HandleFunc("POST /api/v2/portal/selfservice/tasks", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			r.Body = http.MaxBytesReader(w, r.Body, 16384)
			result, e := s.selfTasks(r)
			write(w, result, e)
		})
	}})
}
func (s *Server) selfTasks(r *http.Request) (any, error) {
	var in struct {
		Account string `json:"account"`
		ID      string `json:"id"`
		Action  string `json:"action"`
		Lines   []int  `json:"lines,omitempty"`
	}
	if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind != "application/json" {
		return nil, problem(415, "需发送 application/json")
	}
	if supportMode(r) != nil {
		return nil, problem(403, "仅限客户本人管理任务")
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	var out any
	err := s.db.Update(func(tx *sql.Tx) error {
		uid, err := commercePrincipal(tx, r)
		if err != nil {
			return err
		}
		if uid != in.Account {
			return problem(401, "登录账户已变更")
		}
		if !allowSelfRequest(uid) {
			return problem(429, "操作过于频繁，请稍后再试")
		}
		var heads []selfTaskHead
		if err = tgLoad(tx, selfQueueKey(uid), &heads); err != nil {
			return err
		}
		if in.Action == "list" {
			slices.Reverse(heads)
			out = map[string]any{"tasks": heads}
			return nil
		}
		i := slices.IndexFunc(heads, func(h selfTaskHead) bool { return h.ID == in.ID })
		if i < 0 {
			return problem(404, "任务不存在或已超过保留范围")
		}
		task, err := heads[i].load(tx, uid)
		if err != nil {
			return err
		}
		lines := map[int]bool{}
		for _, n := range in.Lines {
			lines[n] = true
		}
		switch in.Action {
		case "cancel":
			n := 0
			task.Order = slices.DeleteFunc(task.Order, func(j int) bool {
				row := &task.Rows[j]
				if row.State != "queued" || len(lines) > 0 && !lines[row.Line] {
					return false
				}
				row.State = "cancelled"
				row.Message = "已取消，未下发"
				n++
				return true
			})
			if n == 0 {
				return problem(409, "所选行已开始执行或已结束")
			}
			if err = task.save(tx, uid, heads, i); err != nil {
				return err
			}
			if err = audit(tx, "selfservice:portal:"+uid, "self_batch_cancel", fmt.Sprintf("%s rows=%d", task.ID, n)); err != nil {
				return err
			}
		case "retry":
			var failed []selfBatchRow
			for n := 0; n*selfInputSize < len(task.Rows); n++ {
				block, e := heads[i].input(tx, uid, n)
				if e != nil {
					return e
				}
				task.Input = append(task.Input, block...)
			}
			for j, row := range task.Rows {
				if row.State == "failed" && (len(lines) == 0 || lines[row.Line]) {
					failed = append(failed, task.Input[j])
				}
			}
			if len(task.Order) != 0 || len(failed) == 0 || len(lines) > 0 && len(failed) != len(in.Lines) {
				return problem(409, "请选择已结束任务的失败行")
			}
			out = selfBatch{Version: 1, Background: true, Rows: failed}
			return nil
		case "read":
		default:
			return problem(400, "未知任务操作")
		}
		out = map[string]any{"head": heads[i], "rows": task.Rows}
		return nil
	})
	return out, err
}

func runSelfQueue(ctx context.Context, s *Server) {
	tick := time.NewTicker(650 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if !s.appEnabled("commerce") {
			continue
		}
		if err := s.selfQueueStep(); err != nil {
			log.Printf("selfservice queue: %v", err)
		}
	}
}

// Read and prepare heads in parallel. All writes, including cancellation,
// recheck the task and row in a fresh transaction. Deployment is globally
// serialized by active(), like every other catalog writer.
func (s *Server) selfQueueStep() error {
	var ready []string
	if err := tgLoad(s.db, selfReady, &ready); err != nil || len(ready) == 0 {
		return err
	}
	var wg sync.WaitGroup
	failures := make([]error, min(4, len(ready)))
	for i := range failures {
		wg.Go(func() { failures[i] = s.selfQueueAccount(ready[i]) })
	}
	wg.Wait()
	return errors.Join(failures...)
}
func (s *Server) selfQueueAccount(account string) error {
	var heads []selfTaskHead
	if err := tgLoad(s.db, selfQueueKey(account), &heads); err != nil {
		return err
	}
	idx := slices.IndexFunc(heads, func(h selfTaskHead) bool { return h.Pending > 0 })
	if idx < 0 {
		return nil
	}
	h := heads[idx]
	// Load the task independently. A cancel or slot reuse is checked below.
	var draft selfTask
	if err := persist.Load(s.db, h.key(account), &draft); err != nil {
		return err
	}
	if draft.ID != h.ID || len(draft.Order) == 0 {
		return nil
	}
	index := draft.Order[0]
	if index < 0 || index >= h.Total || len(draft.Rows) != h.Total {
		return errors.New("客户任务行号无效")
	}
	block, err := h.input(s.db, account, index/selfInputSize)
	if err != nil {
		return err
	}
	input := block[index%selfInputSize]
	cmd, parseErr := input.command(selfCommand{Account: account, Batch: &selfBatch{Background: true}})
	cmd.Batch = nil
	cmd.Preview = false
	// Validate the frozen service and grant independently of the deployment
	// lock. A later transaction still rechecks all live authority and charges.
	var prepared string
	personal := cmd.Action == "star" || cmd.Action == "unstar"
	if draft.Job == "" && !personal && draft.Rows[index].Message == "" {
		snap, e := current(s.db)
		if e != nil {
			return e
		}
		rec, e := selfLoad(s.db, account)
		if e != nil {
			return e
		}
		if len(draft.Binding) != h.Total {
			return errors.New("缺少客户任务授权记录")
		}
		if selfTaskBinding(snap, rec, cmd) != draft.Binding[index] {
			prepared = "规则或授权已变化，等待复核"
		} else {
			prepared = "已核对规则与授权，等待下发"
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var rejected string
	update := func(tx *sql.Tx) error {
		var list []selfTaskHead
		if err := persist.Load(tx, selfQueueKey(account), &list); err != nil {
			return err
		}
		i := slices.IndexFunc(list, func(h selfTaskHead) bool { return h.Pending > 0 })
		if i < 0 || list[i].ID != h.ID {
			return nil
		}
		task, err := list[i].load(tx, account)
		if err != nil {
			return err
		}
		if task.Order[0] != index {
			return nil
		}
		row := &task.Rows[index]
		actor := "selfservice:portal:" + account
		if rejected != "" {
			row.State = "failed"
			row.Message = rejected
		} else if parseErr == nil && personal {
			if err = updateDirectoryStar(tx, cmd); err != nil {
				return err
			}
			row.State = "succeeded"
		} else {
			if task.Job == "" {
				d, e := active(tx)
				if e != nil {
					return e
				}
				if d.Job.ID != "" {
					if prepared != "" {
						row.Message = prepared
						return task.save(tx, account, list, i)
					}
					return nil
				}
				row.Message = ""
				if parseErr != nil {
					return parseErr
				}
				if e = s.dispatchSelf(tx, account, cmd, input, index, &task); e != nil {
					return e
				}
			}
			job, e := read[spec.Job](tx, "SELECT body FROM jobs WHERE id=?", task.Job)
			if e != nil {
				return e
			}
			if job.ID != task.Job || job.Actor != actor {
				return errors.New("客户批量回执归属不符")
			}
			if job.Status == row.State {
				return nil
			}
			row.State = job.Status
			if row.State == "failed" {
				row.Message = "节点回退，该行未生效"
			}
		}
		if row.State == "failed" || row.State == "succeeded" {
			task.Order = task.Order[1:]
			task.Job = ""
		}
		return task.save(tx, account, list, i)
	}
	// A failed deployment may already have written billing or job records.
	// Roll back before recording a customer-readable rejection.
	err = s.db.Update(update)
	var f *fail
	if errors.As(err, &f) && f.code >= 400 && f.code < 500 {
		rejected = f.msg
		return s.db.Update(update)
	}
	return err
}
func (s *Server) dispatchSelf(tx *sql.Tx, account string, cmd selfCommand, input selfBatchRow, i int, t *selfTask) error {
	cur, err := current(tx)
	if err != nil {
		return err
	}
	rec, err := selfLoad(tx, account)
	if err != nil {
		return err
	}
	var enabled bool
	var sponsor sql.NullString
	if err = tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", account).Scan(&enabled, &sponsor); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if !enabled || rec.Pending != nil || selfTaskBinding(cur, rec, cmd) != t.Binding[i] {
		return problem(409, "账户、规则或授权已变化，请重新预览")
	}
	scope, err := s.selfScope(tx, cur, nil)
	if err != nil {
		return err
	}
	scope.protected = append(scope.protected, t.Protected...)
	slices.Sort(scope.protected)
	scope.protected = slices.Compact(scope.protected)
	scope.review = &selfPortReview{Port: t.Rows[i].Port}
	cmd.Revision = cur.Revision
	cmd.Version = rec.Version
	next, id, err := cmd.change(cur, rec, false, scope)
	if err != nil {
		return err
	}
	if reflect.DeepEqual(cur.Catalog.Services, next.Services) {
		return problem(409, "规则没有变化")
	}
	if input.Paused {
		for j := range next.Services {
			if next.Services[j].ID == id {
				selfPause(&next.Services[j], "user", true)
			}
		}
	}
	rec.cleanGroups(cur.Catalog, account)
	if err = rec.groupsForImport(input.Groups, id); err != nil {
		return err
	}
	if _, err = selfDeploy(tx, "selfservice:portal:"+account, cmd, cur, rec, next, id, false); err != nil {
		return err
	}
	rec, err = selfLoad(tx, account)
	if err != nil {
		return err
	}
	t.Job = rec.Job
	t.Rows[i].ID = id
	return nil
}
