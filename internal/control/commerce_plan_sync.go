package control

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// One durable worker queue shares the controller deployment mutex with
// ordinary sales. Every row owns its own receipt and immutable prior contract.
const planQueueKey = "commerce/plan-queue/v1"

func planBatchKey(id string) string             { return "commerce/plan-batch/" + id }
func planReceiptKey(id, account string) string  { return "commerce/plan-result/" + id + "/" + account }
func planBaselineKey(id, account string) string { return "commerce/plan-before/" + id + "/" + account }
func planRecentKey(id string) string            { return "commerce/plan-history/" + id }

type planQueue struct {
	Active map[string]string
	Order  []string
}
type planBatchSummary struct {
	ID        string `json:"id"`
	Plan      string `json:"plan"`
	Version   int64  `json:"version"`
	Mode      string `json:"mode"`
	At        int64  `json:"at"`
	Total     int    `json:"total"`
	Queued    int    `json:"queued"`
	Completed int    `json:"completed"`
	Failed    int    `json:"failed"`
	Retained  int    `json:"retained"`
	Restored  int    `json:"restored"`
}
type planBatch struct {
	Plan, Digest string
	Info         planBatchSummary
	Accounts     []string
	Work         []string
}
type planReceipt struct {
	Item     editImpact `json:"item"`
	Revision int64      `json:"revision"`
	Updated  int64      `json:"updated"`
	Order    string     `json:"order,omitempty"`
	Attempts int        `json:"attempts"`
	Restore  bool       `json:"restore"`
}

func readPlanQueue(db persist.DB) (planQueue, error) {
	var out planQueue
	e := persist.Load(db, planQueueKey, &out)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	if out.Active == nil {
		out.Active = map[string]string{}
	}
	if len(out.Order) != len(out.Active) {
		return out, errors.New("套餐同步队列不完整")
	}
	return out, e
}
func planHistory(db persist.DB, id string) ([]string, error) {
	var history []string
	e := persist.Load(db, planRecentKey(id), &history)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return history, e
}
func updatePlanQueue(tx *sql.Tx, b planBatch, rotate bool) error {
	queue, e := readPlanQueue(tx)
	if e != nil {
		return e
	}
	id := queue.Active[b.Plan]
	if id != "" && id != b.Info.ID {
		return problem(409, "本套餐尚有存量同步任务")
	}
	if len(b.Work) > 0 {
		if id == "" {
			queue.Active[b.Plan] = b.Info.ID
			queue.Order = append(queue.Order, b.Plan)
		}
		if rotate && len(queue.Order) > 1 && queue.Order[0] == b.Plan {
			queue.Order = append(queue.Order[1:], b.Plan)
		}
	} else if id != "" {
		delete(queue.Active, b.Plan)
		queue.Order = slices.DeleteFunc(queue.Order, func(i string) bool { return i == b.Plan })
	}
	if e = persist.Save(tx, planQueueKey, queue); e != nil {
		return e
	}
	return persist.Save(tx, planBatchKey(b.Info.ID), b)
}
func (b *planBatch) tally(state string, delta int) {
	switch state {
	case "queued", "pending":
		b.Info.Queued += delta
	case "completed":
		b.Info.Completed += delta
	case "restored":
		b.Info.Restored += delta
	case "blocked", "failed":
		b.Info.Failed += delta
	default:
		b.Info.Retained += delta
	}
}
func startPlanBatch(tx *sql.Tx, id string, preview editPreview, in planEdit, now time.Time) (planBatchSummary, error) {
	plan := preview.Next
	b := planBatch{Plan: plan.ID, Digest: paymentFingerprint(in), Info: planBatchSummary{ID: id, Plan: plan.ID, Version: plan.Revision, Mode: in.Mode, At: now.Unix(), Total: len(preview.Items)}}
	previous, e := planHistory(tx, b.Plan)
	if e != nil {
		return b.Info, e
	}
	for _, v := range preview.Items {
		old, e := effectivePlan(tx, v.Service, preview.Current)
		if e != nil {
			return b.Info, e
		}
		// Materialize legacy subscriptions before the old plan can be lost. A
		// later renewal keeps this resource contract even at a new price.
		if e = persist.Save(tx, "commerce-effective/"+v.Service, old); e != nil {
			return b.Info, e
		}
		b.Accounts = append(b.Accounts, v.Account)
		if v.State == "queued" || v.State == "blocked" {
			if e = persist.Save(tx, planBaselineKey(id, v.Account), old); e != nil {
				return b.Info, e
			}
			if v.State == "queued" {
				b.Work = append(b.Work, v.Account)
			}
		}
		b.tally(v.State, 1)
		if e = persist.Save(tx, planReceiptKey(id, v.Account), planReceipt{Item: v, Revision: 1, Updated: now.Unix()}); e != nil {
			return b.Info, e
		}
	}
	history := append([]string{id}, previous[:min(len(previous), 31)]...)
	if e = persist.Save(tx, planRecentKey(b.Plan), history); e != nil {
		return b.Info, e
	}
	if e = persist.Save(tx, "commerce/plan-version/"+b.Plan+"/"+strconv.FormatInt(plan.Revision, 10), plan); e != nil {
		return b.Info, e
	}
	if len(previous) == 0 {
		old := preview.Current
		old.Revision = max(1, old.Revision)
		if e = persist.Save(tx, "commerce/plan-version/"+b.Plan+"/"+strconv.FormatInt(old.Revision, 10), old); e != nil {
			return b.Info, e
		}
	}
	return b.Info, updatePlanQueue(tx, b, false)
}
func syncCandidate(tx *sql.Tx, b planBatch, row planReceipt, restore bool, now time.Time) (preparedSync, commercePlan, snapshot, error) {
	var prepared preparedSync
	var cur snapshot
	v := row.Item
	next, e := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", b.Plan)
	if e != nil {
		return prepared, next, cur, e
	}
	if b.Info.Version != next.Revision {
		return prepared, next, cur, problem(409, "该套餐已有其他版本，请使用最新版本重新预览")
	}
	cur, e = current(tx)
	if e != nil {
		return prepared, next, cur, e
	}
	var prior commercePlan
	if e = persist.Load(tx, planBaselineKey(b.Info.ID, v.Account), &prior); e != nil {
		return prepared, next, cur, e
	}
	if prior.ID != next.ID {
		return prepared, next, cur, problem(409, "订阅与原始快照不匹配")
	}
	if restore {
		prior, next = next, prior
	}
	hash, e := commerceBinding(cur.Catalog, next)
	if e != nil || hash != next.Binding {
		return prepared, next, cur, problem(409, "目标资源发生变化，请重新预览并核对")
	}
	sid, until, version, e := readSubscription(tx, v.Account, b.Plan)
	if e != nil {
		return prepared, next, cur, e
	}
	if sid != v.Service || until != v.Expires || version != v.Version {
		return prepared, next, cur, problem(409, "订阅已更新，请以当前权益重新预览")
	}
	currentPlan, e := effectivePlan(tx, sid, prior)
	if e != nil {
		return prepared, next, cur, e
	}
	if currentPlan.contractHash() != prior.contractHash() {
		return prepared, next, cur, problem(409, "原权益已变化，未覆盖当前配置")
	}
	prepared, e = preparePlanChange(tx, cur, prior, next, editImpact{Account: v.Account, Service: v.Service, Expires: v.Expires}, true, now)
	if e == nil && prepared.effect.State != "queued" {
		e = problem(409, "该订阅已过期、权益已一致或没有可同步的规则")
	}
	return prepared, next, cur, e
}

func runSyncOrder(tx *sql.Tx, b planBatch, r *planReceipt, now time.Time) error {
	p, target, cur, e := syncCandidate(tx, b, *r, r.Restore, now)
	if e != nil {
		return e
	}
	if r.Item.Signature != p.effect.Signature {
		return problem(409, "规则、端口或目标资源与已确认的预览不一致，请重新核对")
	}
	o := commerceOrder{ID: identity.Hash(fmt.Sprintf("sync/%s/%s/%d", b.Info.ID, r.Item.Account, r.Attempts)), Account: r.Item.Account, Plan: b.Plan, Service: r.Item.Service, Expires: r.Item.Expires, Kind: "sync", State: "pending", Created: now.Unix()}
	if _, e = provisionSubscription(tx, cur, target, o, p.service, renewalQuote{}, o.Expires, now, p.effect.Signature, false); e != nil {
		return e
	}
	r.Order = o.ID
	r.Item.State = "pending"
	r.Item.Detail = "已提交，等待节点确认"
	return nil
}
func settledSyncOrder(tx *sql.Tx, b planBatch, r *planReceipt) error {
	o, _, e := commerceLookupOrder(tx, r.Order)
	if e != nil {
		return e
	}
	if o.Kind != "sync" || o.Account != r.Item.Account || o.Plan != b.Plan || o.Service != r.Item.Service {
		return errors.New("同步订单归属不匹配")
	}
	switch o.State {
	case "pending":
		return nil
	case "failed":
		r.Item.State, r.Item.Detail = "failed", "节点未确认，已回退到下发前的配置"
	case "completed":
		if r.Restore {
			r.Item.State, r.Item.Detail = "restored", "已补偿恢复至原权益"
		} else {
			r.Item.State, r.Item.Detail = "completed", "订阅权益已生效"
		}
		// Derive the exact post-sync stamp, not a possibly newer purchase's
		// version, so one-click compensation can never undo that purchase.
		stamp := []byte(strconv.Quote(o.ID))
		r.Item.Version = subscriptionVersion(o.Service, o.Expires, stamp)
	default:
		return errors.New("未知同步订单状态")
	}
	return nil
}
func processPlanMember(tx *sql.Tx, now time.Time) (bool, error) {
	q, e := readPlanQueue(tx)
	if e != nil || len(q.Order) == 0 {
		return false, e
	}
	d, e := active(tx)
	if e != nil || d.Job.ID != "" {
		return false, e
	}
	id := q.Active[q.Order[0]]
	var b planBatch
	if e = persist.Load(tx, planBatchKey(id), &b); e != nil {
		return false, e
	}
	if b.Info.ID != id || len(b.Work) == 0 || b.Plan != q.Order[0] {
		return false, errors.New("套餐同步批次损坏")
	}
	key := planReceiptKey(id, b.Work[0])
	var r planReceipt
	if e = persist.Load(tx, key, &r); e != nil {
		return false, e
	}
	start := r.Item.State
	if r.Item.Account != b.Work[0] || start != "queued" && start != "pending" {
		return false, errors.New("套餐同步回执归属错误")
	}
	if start == "queued" {
		if _, e = tx.Exec("SAVEPOINT commerce_item"); e != nil {
			return false, e
		}
		r.Attempts++
		err := runSyncOrder(tx, b, &r, now)
		if err != nil {
			if _, e = tx.Exec("ROLLBACK TO SAVEPOINT commerce_item"); e != nil {
				return false, e
			}
		}
		if _, e = tx.Exec("RELEASE SAVEPOINT commerce_item"); e != nil {
			return false, e
		}
		if err != nil {
			var issue *fail
			r.Item.State, r.Item.Detail = "blocked", "检查或下发失败，请核对资源与节点状态后重试"
			if errors.As(err, &issue) && issue.code < 500 {
				r.Item.Detail = issue.msg
			}
		}
	}
	if r.Item.State == "pending" {
		if e = settledSyncOrder(tx, b, &r); e != nil {
			return false, e
		}
		if start == "pending" && r.Item.State == "pending" {
			return false, nil
		}
	}
	b.tally(start, -1)
	b.tally(r.Item.State, 1)
	if r.Item.State != "pending" {
		b.Work = b.Work[1:]
	}
	r.Revision++
	r.Updated = now.Unix()
	if e = persist.Save(tx, key, r); e != nil {
		return false, e
	}
	if e = updatePlanQueue(tx, b, true); e != nil {
		return false, e
	}
	if e = audit(tx, "system", "plan_sync_"+r.Item.State, id+"/"+r.Item.Account+"/"+r.Order); e != nil {
		return false, e
	}
	return r.Item.State != "pending", nil
}
func (s *Server) processPlanQueue() error {
	q, e := readPlanQueue(s.db)
	if e != nil || len(q.Order) == 0 {
		return e
	}
	for range 8 {
		s.mu.Lock()
		more := false
		e = s.db.Update(func(tx *sql.Tx) error { var err error; more, err = processPlanMember(tx, time.Now().UTC()); return err })
		s.mu.Unlock()
		if e != nil || !more {
			return e
		}
	}
	return nil
}

type syncRequest struct {
	Account  string `json:"account"`
	Revision int64  `json:"revision"`
	Action   string `json:"action"`
	Key      string `json:"key"`
	Preview  string `json:"preview,omitempty"`
	Confirm  bool   `json:"confirm,omitempty"`
	Ports    bool   `json:"confirm_ports,omitempty"`
}

func (s *Server) syncAction(r *http.Request, apply bool) (any, error) {
	var in syncRequest
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	session, batch, id := sshSession(r), r.PathValue("batch"), r.PathValue("id")
	if session == "" || !commerceKey.MatchString(in.Account) || !commerceKey.MatchString(batch) || !commerceKey.MatchString(id) || !commerceKey.MatchString(in.Key) || in.Action != "retry" && in.Action != "restore" {
		return nil, problem(422, "请核对套餐、批次、账户和操作")
	}
	if apply && (!in.Confirm || !commerceKey.MatchString(in.Preview)) {
		return nil, problem(400, "请确认单个账户的影响")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result any
	e := s.db.Update(func(tx *sql.Tx) error {
		now := time.Now().UTC()
		var b planBatch
		if e := persist.Load(tx, planBatchKey(batch), &b); e != nil {
			return e
		}
		if b.Plan != id || b.Info.ID != batch {
			return problem(404, "未找到该套餐的同步批次")
		}
		key := "commerce/plan-action/" + identity.Hash(session+"/"+id+"/"+batch+"/"+in.Key)
		if apply {
			var hash string
			if e := persist.Load(tx, key, &hash); e == nil {
				if hash != paymentFingerprint(in) {
					return problem(409, "该请求编号已用于其他操作")
				}
				result = b.Info
				return nil
			} else if !errors.Is(e, sql.ErrNoRows) {
				return e
			}
		}
		receiptKey := planReceiptKey(batch, in.Account)
		var prior planReceipt
		if e := persist.Load(tx, receiptKey, &prior); e != nil {
			return e
		}
		if prior.Revision != in.Revision || prior.Item.Account != in.Account {
			return problem(409, "账号状态已变更，请刷新进度")
		}
		if in.Action == "retry" && prior.Item.State != "blocked" && prior.Item.State != "failed" || in.Action == "restore" && prior.Item.State != "completed" {
			return problem(409, "此账户当前不可执行所选操作")
		}
		restore := in.Action == "restore" || prior.Restore
		p, target, _, e := syncCandidate(tx, b, prior, restore, now)
		if e != nil {
			return e
		}
		effect := p.effect
		digest := paymentFingerprint([]any{id, batch, in.Revision, in.Key, in.Action, effect, target.contract()})
		if !apply {
			token := identity.Random()
			result = map[string]any{"preview": token, "item": effect, "next": target.contract(), "restore": restore, "ports": !slices.Equal(effect.Before, effect.After)}
			return s.portalAuth.issue("plan-retry/"+token, portalProof{Purpose: "plan-retry", Browser: session, Digest: digest, Expires: now.Add(5 * time.Minute).Unix()})
		}
		proof, ok := s.portalAuth.lookup("plan-retry/"+in.Preview, false)
		if !ok || proof.Purpose != "plan-retry" || proof.Browser != session || proof.Digest != digest {
			return problem(409, "单账户预览已过期或资源发生变化")
		}
		if !in.Ports && !slices.Equal(effect.Before, effect.After) {
			return problem(400, "请明确确认端口或入口变化")
		}
		b.tally(prior.Item.State, -1)
		b.tally("queued", 1)
		b.Work = append(b.Work, in.Account)
		prior.Item = effect
		prior.Order = ""
		prior.Revision++
		prior.Updated = now.Unix()
		prior.Restore = restore
		if e = persist.Save(tx, receiptKey, prior); e != nil {
			return e
		}
		if e = updatePlanQueue(tx, b, false); e != nil {
			return e
		}
		if e = persist.Save(tx, key, paymentFingerprint(in)); e != nil {
			return e
		}
		result = b.Info
		return audit(tx, "admin", "plan_sync_"+in.Action, batch+"/"+in.Account)
	})
	if e == nil && apply {
		s.portalAuth.lookup("plan-retry/"+in.Preview, true)
	}
	return result, e
}

func (s *Server) planProgress(r *http.Request) (any, error) {
	q := r.URL.Query()
	id, batch := r.PathValue("id"), q.Get("batch")
	offset := 0
	if value := q.Get("offset"); value != "" {
		n, e := strconv.Atoi(value)
		if e != nil || n < 0 || n > 1_000_000 {
			return nil, problem(400, "请核对分页位置")
		}
		offset = n
	}
	if !commerceKey.MatchString(id) || batch != "" && !commerceKey.MatchString(batch) {
		return nil, problem(400, "套餐或批次无效")
	}
	var result any
	e := s.db.Update(func(tx *sql.Tx) error {
		history, e := planHistory(tx, id)
		if e != nil {
			return e
		}
		if batch == "" && len(history) > 0 {
			batch = history[0]
		}
		if batch == "" {
			return problem(404, "该套餐尚无版本记录")
		}
		var b planBatch
		if e = persist.Load(tx, planBatchKey(batch), &b); e != nil {
			return e
		}
		if b.Plan != id || b.Info.ID != batch {
			return problem(404, "未找到该套餐的同步批次")
		}
		if offset > len(b.Accounts) {
			return problem(400, "分页位置已变化")
		}
		values := []planReceipt{}
		remaining := b.Accounts[offset:]
		for _, account := range remaining[:min(len(remaining), 50)] {
			var row planReceipt
			if e = persist.Load(tx, planReceiptKey(batch, account), &row); e != nil {
				return e
			}
			if row.Item.State == "pending" {
				d, err := active(tx)
				if err != nil {
					return err
				}
				if d.Job.ID == row.Order && d.Job.Status == "rolling_back" {
					row.Item.Detail = "正在补偿回退，等待节点确认"
				}
			}
			values = append(values, row)
		}
		result = map[string]any{"batch": b.Info, "items": values, "history": history, "offset": offset, "more": len(remaining) > len(values)}
		return nil
	})
	return result, e
}

func init() {
	register(module{App: "commerce", Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "POST /commerce/plans/{id}/preview", func(r *http.Request) (any, error) { return s.editPlan(r, false) })
		s.adminRoute(m, "POST /commerce/plans/{id}/apply", func(r *http.Request) (any, error) { return s.editPlan(r, true) })
		s.adminRoute(m, "GET /commerce/plans/{id}/batches", s.planProgress)
		s.adminRoute(m, "POST /commerce/plans/{id}/batches/{batch}/preview", func(r *http.Request) (any, error) { return s.syncAction(r, false) })
		s.adminRoute(m, "POST /commerce/plans/{id}/batches/{batch}/apply", func(r *http.Request) (any, error) { return s.syncAction(r, true) })
	}})
}
