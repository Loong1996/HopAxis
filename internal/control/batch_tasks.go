package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	batchIndexKey     = "batch-tasks/v1"
	batchTicketKey    = "batch-tasks/preview/v1"
	batchHistory      = 32
	batchHistoryRows  = 20000
	batchHistoryBytes = 64 << 20
	batchLimit        = 5000
	batchBlock        = 128
)

func init() {
	register(module{Routes: (*Server).batchRoutes, Run: func(ctx context.Context, s *Server) {
		tick := time.NewTicker(750 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := s.batchStep(); err != nil {
					log.Printf("batch tasks: %v", err)
				}
			}
		}
	}})
}

type batchItem struct {
	Service  spec.Service `json:"service"`
	Source   string       `json:"source,omitempty"`
	State    string       `json:"state"`
	Reason   string       `json:"reason,omitempty"`
	Attempts int          `json:"attempts"`
	Port     int          `json:"port,omitempty"`
	Job      string       `json:"job,omitempty"`
	Revision int64        `json:"job_revision,omitempty"`
	Nodes    int          `json:"nodes,omitempty"`
	Finished int          `json:"finished_nodes,omitempty"`
}

type batchRecord struct {
	batchItem
	Binding, Endpoints string
	KernelProof        string `json:"kernel_proof,omitempty"`
}

type batchSummary struct {
	Trial     *batchTrial    `json:"trial,omitempty"`
	ID        string         `json:"id"`
	Operation string         `json:"operation"`
	Revision  int64          `json:"revision"`
	Run       int            `json:"run"`
	Version   int64          `json:"version"`
	Total     int            `json:"total"`
	Counts    map[string]int `json:"counts"`
	Active    bool           `json:"active"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

type batchDetail struct {
	batchSummary
	Items []batchItem `json:"items"`
}

// The small index is all an idle scheduler or a history listing needs.
// Fixed slots bound disk usage without requiring an additional SQL dialect.
type batchPart struct {
	Version int64
	Counts  map[string]int
	Bytes   int
}

func (p batchPart) pending() bool {
	return p.Counts["queued"]+p.Counts["applying"]+p.Counts["rolling_back"] > 0
}

type batchEntry struct {
	batchSummary
	Slot            int
	Parts           []batchPart
	Session, Digest string
}

type batchIndex []batchEntry

func loadBatchIndex(db persist.DB) (batchIndex, error) {
	var list batchIndex
	err := persist.Load(db, batchIndexKey, &list)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return list, err
}

func (list batchIndex) find(id string) int {
	return slices.IndexFunc(list, func(b batchEntry) bool { return b.ID == id })
}

func (list batchIndex) active() bool {
	return len(list) > 0 && list[0].Active
}

func (b batchEntry) key(part int) string { return fmt.Sprintf("%s/%d/%d", batchIndexKey, b.Slot, part) }
func (b batchEntry) actor() string       { return "batch:" + b.ID }

func (b batchEntry) part(db persist.DB, index int) ([]batchRecord, error) {
	var rows []batchRecord
	if err := persist.Load(db, b.key(index), &rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 || len(rows) != min(batchBlock, b.Total-index*batchBlock) {
		return nil, errors.New("批量任务索引与记录不匹配")
	}
	return rows, nil
}

func (b batchEntry) records(db persist.DB) ([]batchRecord, error) {
	all := make([]batchRecord, 0, b.Total)
	for i := range b.Parts {
		rows, err := b.part(db, i)
		if err != nil {
			return nil, err
		}
		all = append(all, rows...)
	}
	if len(all) == 0 || len(all) != b.Total {
		return nil, errors.New("批量任务记录不完整")
	}
	return all, nil
}

func (b batchEntry) detail(rows []batchRecord) batchDetail {
	out := batchDetail{batchSummary: b.batchSummary, Items: make([]batchItem, len(rows))}
	for i, r := range rows {
		out.Items[i] = r.batchItem
	}
	return out
}

// Only the current 128-row block is read and rewritten as a job advances.
func (b *batchEntry) savePart(tx *sql.Tx, index int, rows []batchRecord) error {
	raw, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	p := batchPart{Version: b.Version + 1, Counts: map[string]int{}, Bytes: len(raw)}
	for _, r := range rows {
		p.Counts[r.State]++
	}
	b.Parts[index] = p
	return persist.Save(tx, b.key(index), json.RawMessage(raw))
}

func (list batchIndex) save(tx *sql.Tx, rows []batchRecord) error {
	b := &list[0]
	b.Total = len(rows)
	b.Parts = make([]batchPart, (b.Total+batchBlock-1)/batchBlock)
	i := 0
	for part := range slices.Chunk(rows, batchBlock) {
		if err := b.savePart(tx, i, part); err != nil {
			return err
		}
		i++
	}
	return list.finish(tx)
}

func (list batchIndex) finish(tx *sql.Tx) error {
	b := &list[0]
	b.Version++
	b.Counts, b.Active, b.UpdatedAt = map[string]int{}, false, time.Now().UTC()
	for _, part := range b.Parts {
		b.Active = b.Active || part.pending()
		for k, v := range part.Counts {
			b.Counts[k] += v
		}
	}
	rows, bytes := 0, 0
	for i, entry := range list {
		rows += entry.Total
		for _, part := range entry.Parts {
			bytes += part.Bytes
		}
		if i > 0 && (i >= batchHistory || rows > batchHistoryRows || bytes > batchHistoryBytes) {
			for _, old := range list[i:] {
				for j := range old.Parts {
					if err := persist.Save(tx, old.key(j), nil); err != nil {
						return err
					}
				}
			}
			list = list[:i]
			break
		}
	}
	return persist.Save(tx, batchIndexKey, list)
}

func (r *batchRecord) updateJob(job spec.Job) error {
	r.Job, r.Revision, r.Reason = job.ID, job.Revision, job.Error
	r.Nodes, r.Finished = len(job.Nodes), job.Completed
	switch job.Status {
	case "pending":
		r.State = "applying"
	case "rolling_back", "succeeded", "failed":
		r.State = job.Status
		if job.Status == "failed" && job.Error == "管理员取消变更" {
			r.State = "cancelled"
		}
	default:
		return errors.New("批量线路作业状态异常")
	}
	return nil
}

func (r *batchRecord) reconcile(db persist.DB, actor string) (bool, error) {
	job, err := read[spec.Job](db, "SELECT body FROM jobs WHERE id=?", r.Job)
	if err != nil {
		return false, fmt.Errorf("读取批量线路作业: %w", err)
	}
	if job.Actor != actor || job.ID != r.Job || job.Revision != r.Revision {
		return false, errors.New("批量任务与作业不匹配")
	}
	oldState, oldFinished, oldReason := r.State, r.Finished, r.Reason
	if err := r.updateJob(job); err != nil {
		return false, err
	}
	return oldState != r.State || oldFinished != r.Finished || oldReason != r.Reason, nil
}

// A planner/availability failure before startDeployment has no side effects.
// Guard denials never become retryable permissions. Unexpected database or
// deployment errors must instead abort the whole transaction.
func (r *batchRecord) reject(err error, availability bool) error {
	var f *fail
	if !errors.As(err, &f) || f.code != 409 && f.code != 403 && f.code != 422 {
		return err
	}
	r.State, r.Reason = "skipped", f.msg
	if availability || f.code == 422 {
		r.State = "failed"
	}
	return nil
}

func dispatchBatch(tx *sql.Tx, b batchEntry, rows []batchRecord) error {
	cur, err := current(tx)
	if err != nil {
		return err
	}
	reserved, err := batchReserved(tx)
	if err != nil {
		return err
	}
	n := 1
	rows[0].Attempts++
	if b.Total >= batchBlock {
		for n < len(rows) && n < batchBlock && rows[n].State == "queued" && rows[n-1].catalogOnly(b.Operation) && rows[n].catalogOnly(b.Operation) {
			n++
		}
	}
	var next snapshot
	for {
		next, err = batchPlan(tx, cur, b.Operation, b.actor(), rows[:n], reserved)
		if err == nil {
			break
		}
		if n == 1 {
			return rows[0].reject(err, false)
		}
		var f *fail
		if !errors.As(err, &f) {
			return err
		}
		n /= 2
	}
	if rows[0].KernelProof != "" {
		approved, e := batchTemplateKernels(tx, next.Catalog, rows[0].Service.TemplateID)
		if e != nil {
			return rows[0].reject(e, true)
		}
		if rows[0].KernelProof != approved.Proof {
			return rows[0].reject(problem(409, "节点、内核或授权已变化，请重新预览"), true)
		}
	}
	nodes, err := required(tx, cur.Plan, next.Plan)
	if err != nil {
		return rows[0].reject(err, true)
	}
	if n > 1 && len(nodes) != 0 {
		return errors.New("批量目录操作意外触发下发")
	}
	job, err := startDeployment(tx, b.actor(), identity.Random(), cur, next, nodes)
	if err != nil {
		return err
	}
	for i := range n {
		if i > 0 {
			rows[i].Attempts++
		}
		if err := rows[i].updateJob(job); err != nil {
			return err
		}
	}
	return nil
}

// Queue state, job ID and the first assignment commit together. After restart
// an in-flight item only follows the original job through ACK or compensation.
// Never hold a transaction while waiting for a Node.
func (s *Server) batchStep() error {
	list, err := loadBatchIndex(s.db)
	if err != nil || !list.active() {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		list, err := loadBatchIndex(tx)
		if err != nil || !list.active() {
			return err
		}
		b := list[0]
		if b.Trial != nil {
			return s.trialStep(tx, list)
		}
		index := slices.IndexFunc(b.Parts, batchPart.pending)
		if index < 0 {
			return errors.New("找不到待处理的批量任务分块")
		}
		rows, err := b.part(tx, index)
		if err != nil {
			return err
		}
		save := func() error {
			if err := list[0].savePart(tx, index, rows); err != nil {
				return err
			}
			return list.finish(tx)
		}
		for i := range rows {
			r := &rows[i]
			if r.State == "applying" || r.State == "rolling_back" {
				changed, err := r.reconcile(tx, b.actor())
				if err != nil || !changed {
					return err
				}
				return save()
			}
		}
		d, err := active(tx)
		if err != nil || d.Job.ID != "" {
			return err
		}
		for i := range rows {
			if rows[i].State == "queued" {
				if err = dispatchBatch(tx, b, rows[i:]); err != nil {
					return err
				}
				return save()
			}
		}
		return errors.New("批量任务缺少待处理的线路")
	})
}
