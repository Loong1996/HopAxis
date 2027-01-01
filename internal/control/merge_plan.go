package control

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"maps"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type MergeCount struct {
	Created int `json:"created"`
	Reused  int `json:"reused"`
	Held    int `json:"held"`
	Omitted int `json:"omitted"`
}
type MergeConflict struct {
	Key      string         `json:"key"`
	Kind     string         `json:"kind"`
	Source   string         `json:"source"`
	Email    string         `json:"email,omitempty"`
	Target   string         `json:"target,omitempty"`
	Reason   string         `json:"reason"`
	Options  []string       `json:"options"`
	Decision *MergeDecision `json:"decision,omitempty"`
	Resolved bool           `json:"resolved"`
}
type MergeMapping struct {
	Kind   string `json:"kind"`
	From   string `json:"from"`
	To     string `json:"to,omitempty"`
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
}

const mergeMappingPageSize = 500

type MergeReport struct {
	ID              string                `json:"id,omitempty"`
	Origin          MergeOrigin           `json:"origin"`
	Target          string                `json:"target"`
	Revision        int64                 `json:"revision"`
	Next            int64                 `json:"next,omitempty"`
	Status          string                `json:"status"`
	Preview         string                `json:"preview,omitempty"`
	Digest          string                `json:"digest"`
	Expires         int64                 `json:"expires,omitempty"`
	Backup          MergeBackup           `json:"backup"`
	Counts          map[string]MergeCount `json:"counts"`
	Mapping         []MergeMapping        `json:"mapping"`
	More            int                   `json:"more,omitempty"`
	Mapped          int                   `json:"mapped"`
	MappingPage     int                   `json:"mapping_page"`
	Problems        []MergeConflict       `json:"conflicts"`
	Risks           []string              `json:"risks"`
	Balances        string                `json:"balance_delta_cents"`
	Commission      string                `json:"commission_delta_cents"`
	Payments        map[string]string     `json:"receipts"`
	AttachmentBytes int64                 `json:"attachment_bytes"`
	RX              string                `json:"rx_bytes"`
	TX              string                `json:"tx_bytes"`
}

type mergeMarker struct {
	Target string `json:"t,omitempty"`
	Digest string `json:"h"`
	RX, TX int64  `json:",omitempty"`
	Gap    bool   `json:",omitempty"`
}
type mergeBase struct {
	Revision           int64
	Origin, LastDigest string
}
type mergeAmounts struct {
	balances, commission, up, down big.Int
	receipts                       map[string]*big.Rat
	scale                          map[string]int
}
type mergePlan struct {
	ctx           context.Context
	tx            *sql.Tx
	src           *mergeSource
	cur           snapshot
	next          snapshot
	base          mergeBase
	report        MergeReport
	decisions     map[string]MergeDecision
	seen          map[string]bool
	stores        map[string]map[string]mergeMarker
	dirty         map[string]bool
	writes        []func() error
	commit        bool
	hash          hash.Hash
	amounts       mergeAmounts
	names         map[string]map[string]string
	accounts      map[string]*mergeAccount
	skipped       map[string]bool
	paySkip       map[string]bool
	receipts      map[string]*mergePaymentLink
	plans         map[string]commercePlan
	fixed         map[string]bool
	catalogDirty  bool
	extraMappings []MergeMapping
}

func (p *mergePlan) key(suffix string) string {
	return "merge/v1/" + p.src.origin.Namespace + "/" + suffix
}
func (p *mergePlan) stable(kind, id string) string { return identity.Hash(p.key(kind + "/" + id)) }
func (p *mergePlan) name(kind, old string) string {
	if old == "" {
		return ""
	}
	if name := p.names[kind][old]; name != "" {
		return name
	}
	prefix := map[string]string{"vendorpool": "mv-", "node": "mn-", "access": "ma-", "template": "mt-", "service": "mr-", "entry": "me-", "exit": "mx-", "mapping": "mm-", "destination": "md-", "plan": "mp-", "account": "mu-", "payment": "HM", "ticket": "mi-", "group": "mg-", "grant": "sg-", "tunnel": "mw-", "schedule": "ms-"}[kind]
	if kind == "service" {
		switch {
		case strings.HasPrefix(old, "ss-"):
			prefix = "ss-"
		case strings.HasPrefix(old, "cs-"):
			prefix = "cs-"
		case strings.HasPrefix(old, "sg-"):
			prefix = "sg-"
		}
	}
	hash := p.stable(kind, old)
	if prefix != "" {
		return prefix + hash[:26]
	}
	return hash
}
func (p *mergePlan) alias(kind, from, to string) {
	if p.names[kind] == nil {
		p.names[kind] = map[string]string{}
	}
	p.names[kind][from] = to
}
func (p *mergePlan) trace(v any) { _ = json.NewEncoder(p.hash).Encode(v) }
func (p *mergePlan) note(kind, from, to, status, detail string) {
	n := p.report.Counts[kind]
	switch status {
	case "new":
		n.Created++
	case "reuse":
		n.Reused++
	case "hold":
		n.Held++
	case "omit":
		n.Omitted++
	}
	p.report.Counts[kind] = n
	info := MergeMapping{Kind: kind, From: from, To: to, Status: status, Note: detail}
	p.trace(info)
	if from == "" {
		return
	}
	p.report.Mapped++
	page := 1 + (p.report.Mapped-1)/mergeMappingPageSize
	if page == p.report.MappingPage {
		p.report.Mapping = append(p.report.Mapping, info)
	} else if page > p.report.MappingPage {
		p.report.More++
		if p.commit {
			p.extraMappings = append(p.extraMappings, info)
		}
	}
}
func (p *mergePlan) risk(value string) {
	if !slices.Contains(p.report.Risks, value) {
		p.report.Risks = append(p.report.Risks, value)
	}
}
func (p *mergePlan) conflict(kind, from, target, reason string, options ...string) MergeDecision {
	key := kind + "-" + p.stable("conflict", kind+"/"+from)[:28]
	action := p.decisions[key]
	valid := slices.Contains(options, action.Action) && commerceText(action.Reason, 160)
	p.seen[key] = true
	if !valid {
		p.report.Status = "blocked"
		action = MergeDecision{}
	}
	issue := MergeConflict{Key: key, Kind: kind, Source: from, Target: target, Reason: reason, Options: options, Resolved: valid}
	if valid {
		issue.Decision = &action
	}
	if kind == "account" || kind == "payment-owner" {
		issue.Email = p.accounts[from].Original
	}
	p.report.Problems = append(p.report.Problems, issue)
	p.trace([]any{issue, action})
	return action
}
func (p *mergePlan) block(kind, source, reason string) { p.conflict(kind, source, "", reason) }
func (p *mergePlan) stage(write func() error) {
	if p.commit {
		p.writes = append(p.writes, write)
	}
}
func (p *mergePlan) save(key string, v any) {
	p.stage(func() error { return persist.Save(p.tx, key, v) })
}
func (p *mergePlan) find(kind, old string) (mergeMarker, bool, error) {
	id := p.stable(kind, old)
	bucket := id[:2]
	items := p.stores[bucket]
	if items == nil {
		items = map[string]mergeMarker{}
		if p.base.Origin != "" {
			if e := persist.Load(p.tx, p.key("links/"+bucket), &items); e != nil && !errors.Is(e, sql.ErrNoRows) {
				return mergeMarker{}, false, e
			}
			if items == nil {
				return mergeMarker{}, false, errors.New("来源映射索引损坏")
			}
		}
		p.stores[bucket] = items
	}
	mark, ok := items[id]
	return mark, ok, nil
}
func (p *mergePlan) mark(kind, old string, row mergeMarker) {
	id := p.stable(kind, old)
	bucket := id[:2]
	p.stores[bucket][id] = row
	p.dirty[bucket] = true
}
func (p *mergePlan) claim(kind, old, name string, v any) (string, bool, error) {
	prior, ok, e := p.find(kind, old)
	if e != nil {
		return "", false, e
	}
	digest := paymentFingerprint(v)
	if digest == "" {
		return "", false, problem(422, "来源记录不能编码")
	}
	if ok {
		if prior.Digest != digest {
			switch kind {
			case "ledger", "commission", "order", "payment", "payout", "reply", "attachment":
				p.block(kind, old, "已合并的业务流水发生变化，请先核查原始凭据，禁止覆盖或重复入账")
			default:
				if p.conflict("changed-"+kind, old, prior.Target, "来源记录已修改，目标记录和独立配置不会被覆盖", "keep").Action == "keep" {
					prior.Digest = digest
					p.mark(kind, old, prior)
				}
			}
		}
		p.alias(kind, old, prior.Target)
		return prior.Target, false, nil
	}
	p.mark(kind, old, mergeMarker{Target: name, Digest: digest})
	p.alias(kind, old, name)
	return name, true, nil
}
func (p *mergePlan) once(kind, from, target string, value any, hold bool) (bool, error) {
	mapped, add, e := p.claim(kind, from, target, value)
	if e != nil {
		return false, e
	}
	state := "reuse"
	if add {
		state = "new"
		if hold {
			state = "hold"
		}
	}
	label := from
	switch kind {
	case "ledger", "audit", "usage", "reply", "plan-history", "identity", "attachment", "commission":
		label = ""
	}
	p.note(kind, label, mapped, state, "")
	return add, nil
}
func (p *mergePlan) readSource(query string, fn func(*sql.Rows) error, args ...any) error {
	if p.src.db == nil {
		return nil
	}
	rows, e := p.src.db.QueryContext(p.ctx, query, args...)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		if e = fn(rows); e != nil {
			return e
		}
	}
	return rows.Err()
}
func (p *mergePlan) hold(kind, key string, value any) {
	p.save(p.key("held/"+kind+"/"+p.stable(kind, key)), value)
}
func (p *mergePlan) execute() error {
	if !p.commit || p.report.Status == "blocked" {
		return problem(409, "请先完成映射和冲突裁决")
	}
	if len(p.dirty) == 0 {
		p.report.Status = "unchanged"
		p.report.Next = p.cur.Revision
		return nil
	}
	for _, write := range p.writes {
		if e := p.ctx.Err(); e != nil {
			return e
		}
		if e := write(); e != nil {
			return e
		}
	}
	if p.catalogDirty {
		// A merge adds inactive inventory only. No Node job, assignment, event
		// wake-up, enrollment credential or live listener may be generated.
		id := "merge-" + p.report.ID
		result, e := p.tx.Exec("INSERT INTO jobs(id,body) VALUES(?,?)", id, "{}")
		if e != nil {
			return e
		}
		revision, e := result.LastInsertId()
		if e != nil {
			return e
		}
		j := spec.Job{ID: id, Actor: "admin", Revision: revision, Status: "succeeded", CreatedAt: time.Now().UTC(), Changes: []string{"增量合并 · 新增资源未启用"}}
		j.UpdatedAt = j.CreatedAt
		p.next.Revision = revision
		if e = commitVersion(p.tx, p.next, j); e != nil {
			return e
		}
		raw, e := json.Marshal(j)
		if e != nil {
			return e
		}
		if _, e = p.tx.Exec("UPDATE jobs SET body=? WHERE id=?", raw, id); e != nil {
			return e
		}
	}
	for _, bucket := range slices.Sorted(maps.Keys(p.dirty)) {
		if e := persist.Save(p.tx, p.key("links/"+bucket), p.stores[bucket]); e != nil {
			return e
		}
	}
	p.base = mergeBase{Origin: p.src.origin.Namespace, LastDigest: p.src.origin.SHA256, Revision: p.src.origin.Revision}
	if e := persist.Save(p.tx, p.key("head"), p.base); e != nil {
		return e
	}
	if e := p.markRestrictedImport(); e != nil {
		return e
	}
	p.report.Next, p.report.Status = p.next.Revision, "applied"
	return audit(p.tx, "admin", "merge_commit", p.report.ID+"/"+p.report.Digest)
}

func (s *Server) buildMerge(ctx context.Context, tx *sql.Tx, src *mergeSource, request MergeRequest, backup MergeBackup, apply bool) (*mergePlan, error) {
	p := &mergePlan{ctx: ctx, tx: tx, src: src, commit: apply, hash: sha256.New(), decisions: map[string]MergeDecision{}, seen: map[string]bool{}, stores: map[string]map[string]mergeMarker{}, dirty: map[string]bool{}, names: map[string]map[string]string{}, accounts: map[string]*mergeAccount{}, skipped: map[string]bool{}, plans: map[string]commercePlan{}, paySkip: map[string]bool{}, fixed: map[string]bool{}}
	p.amounts.receipts = map[string]*big.Rat{}
	p.amounts.scale = map[string]int{}
	p.report = MergeReport{Origin: src.origin, Target: s.fingerprint, Status: "review", Backup: backup, Counts: map[string]MergeCount{}, Mapping: []MergeMapping{}, Problems: []MergeConflict{}, Payments: map[string]string{}, MappingPage: max(1, request.MappingPage)}
	if len(request.Decisions) > 10000 {
		return nil, problem(422, "单次裁决不能超过 10000 项")
	}
	for _, choice := range request.Decisions {
		if !mergeLabel.MatchString(choice.Key) || !mergeLabel.MatchString(choice.Action) || len(choice.Target) > 254 || !commerceText(choice.Reason, 160) || p.decisions[choice.Key].Key != "" {
			return nil, problem(422, "冲突裁决缺失、重复或格式无效")
		}
		p.decisions[choice.Key] = choice
	}
	if e := persist.Load(tx, p.key("head"), &p.base); e != nil && !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	if p.base.Origin != "" && (p.base.Origin != src.origin.Namespace || p.base.Revision > src.origin.Revision) {
		return nil, problem(409, "所选来源早于已接收版本或映射身份不一致")
	}
	var e error
	p.cur, e = current(tx)
	if e != nil {
		return nil, e
	}
	p.report.Revision = p.cur.Revision
	p.next = p.cur
	p.trace([]any{s.fingerprint, p.cur.Revision, src.origin, p.base})
	p.risk("新增节点没有登记凭据，新增规则、套餐、授权与计划默认停用。不会复制管理员或客户会话。")
	for _, step := range []func() error{p.people, p.resources, p.products, p.finances, p.entitlements, p.tickets, p.history} {
		if e = step(); e != nil {
			return nil, e
		}
		if e = ctx.Err(); e != nil {
			return nil, e
		}
	}
	// An old decision for an already-accepted identity is harmless on replay.
	// A decision for any other source or a vanished conflict is never applied.
	for key := range p.decisions {
		if !p.seen[key] && p.base.Origin == "" {
			return nil, problem(409, "发现与当前预览无关的裁决，请刷新冲突列表")
		}
	}
	if p.catalogDirty && p.report.Status != "blocked" {
		next, e := planner.ResolveCatalog(p.next.Catalog)
		if e != nil {
			return nil, problem(409, "目标目录存在不可合并的引用或数量冲突")
		}
		if err := guardForwardChildren("merge", p.cur.Catalog, next); err != nil {
			return nil, err
		}
		if err := guardTargetPolicy(tx, p.cur.Catalog, next); err != nil {
			return nil, err
		}
		p.next.Catalog = next
		planned, e := planner.Build(next, p.cur.Plan)
		if e != nil {
			return nil, problem(409, "新旧目录组合无法通过路由与端口预检，请核对资源映射")
		}
		if (len(planned.Listeners)+len(p.cur.Plan.Listeners) > 0 && !reflect.DeepEqual(planned.Listeners, p.cur.Plan.Listeners)) || (len(planned.Routes)+len(p.cur.Plan.Routes) > 0 && !reflect.DeepEqual(planned.Routes, p.cur.Plan.Routes)) {
			return nil, problem(409, "合并将影响现有监听或端点，已阻止提交")
		}
		p.next.Plan = planned
	}
	p.report.Balances = p.amounts.balances.String()
	if p.report.MappingPage > 1 && len(p.report.Mapping) == 0 {
		return nil, problem(422, "映射页码超出当前范围")
	}
	p.report.Commission = p.amounts.commission.String()
	p.report.RX, p.report.TX = p.amounts.up.String(), p.amounts.down.String()
	for currency, n := range p.amounts.receipts {
		p.report.Payments[currency] = n.FloatString(p.amounts.scale[currency])
	}
	p.trace([]any{p.report.Balances, p.report.Commission, p.report.RX, p.report.TX, p.report.Payments, p.report.AttachmentBytes, p.report.Risks})
	p.report.Digest = hex.EncodeToString(p.hash.Sum(nil))
	return p, nil
}
