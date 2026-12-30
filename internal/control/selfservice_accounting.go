package control

import (
	"database/sql"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type selfBaseline struct {
	Day    string
	At     int64
	RX, TX uint64
}
type selfReset struct {
	Scope  string `json:"scope"`
	Source string `json:"source,omitempty"`
	Rule   string `json:"rule,omitempty"`
	Reason string `json:"reason"`
	Ticket string `json:"ticket,omitempty"`
}
type selfMeterRead struct {
	Visible  map[string]selfUsage
	Raw      map[string]selfUsage
	Today    map[string]selfUsage
	BySource map[string]selfUsage
}

func (b selfBaseline) after(day string, rx, tx uint64) (uint64, uint64) {
	switch {
	case b.Day == "" || day > b.Day:
		return rx, tx
	case day < b.Day:
		return 0, 0
	default:
		return rx - min(rx, b.RX), tx - min(tx, b.TX)
	}
}
func (v selfUsage) add(rx, tx uint64, gap bool) selfUsage {
	v.RX += rx
	v.TX += tx
	v.Incomplete = v.Incomplete || gap
	return v
}

// A reset changes the display baseline, never the immutable batch ledger.
// Omit older UTC days; the same-day delta includes records arriving after
// the reset, because batches do not claim sub-day sampling boundaries.
func readSelfUsage(db persist.DB, rec selfRecord, now time.Time) (selfMeterRead, error) {
	u := selfMeterRead{Visible: map[string]selfUsage{}, Raw: map[string]selfUsage{}, Today: map[string]selfUsage{}, BySource: map[string]selfUsage{}}
	if len(rec.Owned) == 0 && len(rec.History) == 0 {
		return u, nil
	}
	rows, e := db.Query("SELECT day,service,SUM(rx),SUM(tx),MAX(incomplete) FROM usage WHERE role='entry' AND service LIKE 'ss-%' GROUP BY day,service ORDER BY day")
	if e != nil {
		return u, e
	}
	defer rows.Close()
	today := now.UTC().Format(time.DateOnly)
	for rows.Next() {
		var day, id string
		var rx, tx uint64
		var gap bool
		if e := rows.Scan(&day, &id, &rx, &tx, &gap); e != nil {
			return u, e
		}
		sid, known := rec.History[id]
		if !known && !rec.Owned[id] {
			continue
		}
		if sid == "" {
			sid = manualSelfSource
		}
		u.Raw[id] = u.Raw[id].add(rx, tx, gap)
		u.BySource[sid] = u.BySource[sid].add(rx, tx, gap)
		if day == today {
			u.Today[id] = u.Today[id].add(rx, tx, gap)
		}
		base := rec.Baselines[id]
		if base.Day == "" || day >= base.Day {
			rx, tx = base.after(day, rx, tx)
			u.Visible[id] = u.Visible[id].add(rx, tx, gap)
		}
	}
	return u, rows.Err()
}

type selfQuotaDisplay struct {
	Quota      uint64 `json:"quota"`
	Consumed   uint64 `json:"consumed"`
	Remaining  uint64 `json:"remaining"`
	Reserved   uint64 `json:"reserved"`
	Window     int64  `json:"window"`
	Gap        bool   `json:"gap,omitempty"`
	Exhausted  bool   `json:"exhausted"`
	Direction  string `json:"direction"`
	Multiplier int    `json:"multiplier_milli"`
	Reset      string `json:"reset"`
}

// Reconstruct a read-only summary from the durable ledger. All rules can be
// stopped or removed without erasing the entitlement's outstanding usage.
func selfQuotaSummary(db persist.DB, id string, q spec.SharedQuota, now time.Time) (selfQuotaDisplay, error) {
	p, err := loadBudget(db, id)
	if err != nil {
		return selfQuotaDisplay{}, err
	}
	q.PoolID = ""
	// Project the current cycle on this private copy. A policy conflict must
	// never be represented as a full fresh allowance.
	gap := resetBudget(&p, q, now) != nil
	x := budgetViewOf(p, "", "")
	// Rounding a weighted charge can leave a nominal billed byte even
	// when no whole raw byte is still available to the forwarding engine.
	used, _ := p.totals()
	exhausted := false
	for i, limit := range p.effectiveBudget() {
		if limit > 0 && used[i] >= limit {
			exhausted = true
		}
	}
	m := p.Policy.MultiplierMilli
	if m == 0 {
		m = 1000
	}
	return selfQuotaDisplay{Quota: x.Quota, Consumed: x.Consumed, Reserved: x.Held - min(x.Held, x.Consumed),
		Remaining: x.Remaining, Window: x.Window, Gap: x.Gap || gap,
		Direction: p.Policy.Direction, Multiplier: m, Reset: p.Policy.Reset, Exhausted: exhausted}, nil
}

func selfAccountQuotaPaused(db persist.DB, account string) (bool, error) {
	rules, e := accountLimitRules(db)
	if e != nil {
		return false, e
	}
	r := rules[account]
	if r.expired(time.Now()) {
		return true, nil
	}
	if !r.Enabled || r.QuotaBytes == 0 || r.OverMbps > 0 {
		return false, nil
	}
	var state accountPoolState
	if e := tgLoad(db, accountLimitKey+"/"+account, &state); e != nil {
		return false, e
	}
	if state.Version != r.Version || state.PausedSince == "" {
		return false, nil
	}
	start, _ := (dispatchRule{Cycle: r.Cycle, ResetDay: r.ResetDay}).window(time.Now().UTC())
	return state.PausedSince == start, nil
}

func selfQuotas(db persist.DB, cur snapshot, rec selfRecord, account string) (map[string]selfQuotaDisplay, map[string]selfQuotaDisplay, error) {
	byRule, byGrant := map[string]selfQuotaDisplay{}, map[string]selfQuotaDisplay{}
	now := time.Now()
	for _, v := range cur.Catalog.Services {
		if v.SharedQuota == nil || !rec.owns(account, v) {
			continue
		}
		id := planner.ServiceQuotaID(v.ID, v.Owner, v.SharedQuota.Epoch)
		summary, e := selfQuotaSummary(db, id, *v.SharedQuota, now)
		if e != nil {
			return nil, nil, e
		}
		byRule[v.ID] = summary
	}
	owner := "selfservice-" + account
	add := func(src selfSource) error {
		q := selfGrantQuota(owner, src)
		if q == nil || src.Suspended {
			return nil
		}
		id := planner.GrantQuotaID(owner, q.PoolID, q.Epoch)
		summary, e := selfQuotaSummary(db, id, *q, now)
		if e == nil {
			byGrant[src.ID] = summary
		}
		return e
	}
	if e := add(rec.source(manualSelfSource)); e != nil {
		return nil, nil, e
	}
	for _, src := range rec.Sources {
		if e := add(src); e != nil {
			return nil, nil, e
		}
	}
	return byRule, byGrant, nil
}

func (rec *selfRecord) setEpoch(source, epoch string) {
	if source == manualSelfSource {
		rec.ManualEpoch = epoch
		return
	}
	src := rec.Sources[source]
	src.Epoch = epoch
	rec.Sources[source] = src
}

func selfResetUsage(tx *sql.Tx, r *http.Request, cmd selfCommand, cur snapshot, rec selfRecord, admin bool) (any, error) {
	if r == nil {
		return nil, problem(403, "需要浏览器会话")
	}
	if !admin {
		q := cmd.Reset
		rules, e := accountLimitRules(tx)
		if e != nil {
			return nil, e
		}
		rule := rules[cmd.Account]
		if supportMode(r) != nil || !rule.Enabled || !rule.AllowReset || rule.expired(time.Now()) || q == nil || q.Scope != "display" || q.Rule == "" || q.Source != "" {
			return nil, problem(403, "没有此项重置权限")
		}
		cookie, e := r.Cookie(commerceCookie)
		if e != nil {
			return nil, problem(401, "请重新登录")
		}
		for _, v := range cur.Catalog.Services {
			if v.ID == q.Rule && rec.owns(cmd.Account, v) && v.SharedQuota == nil && (v.Limits == nil || v.Limits.QuotaBytes == 0) && (v.Self == nil || !v.Self.Managed) {
				return selfResetAuthorized(tx, cmd, cur, rec, identity.Hash(cookie.Value), "portal:"+cmd.Account)
			}
		}
		return nil, problem(403, "仅可重置本人无独立额度的自助规则展示值")
	}
	return selfResetAuthorized(tx, cmd, cur, rec, sshSession(r), "admin")
}

// A DM has no browser cookie. It must supply a verified principal, current
// declaration and a private challenge for this channel, never a synthetic HTTP session.
func selfResetAuthorized(tx *sql.Tx, cmd selfCommand, cur snapshot, rec selfRecord, session, actor string) (any, error) {
	q := cmd.Reset
	if q == nil || !commerceKey.MatchString(cmd.Key) || !selfName(q.Reason) {
		return nil, problem(400, "请填写具体重置范围、原因与请求标识")
	}
	now := time.Now().UTC()
	src := rec.sourceHandle(cmd.Account, q.Source)
	if q.Source != "" && src.ID == "" {
		return nil, problem(404, "授权不存在")
	}
	ids := []string{}
	c := cur.Catalog
	c.Services = slices.Clone(c.Services)
	u, e := readSelfUsage(tx, rec, now)
	if e != nil {
		return nil, e
	}
	var raw selfUsage
	epoch := "reset:" + identity.Hash(cmd.Account + "/" + cmd.Key)[:32]
	for i, v := range c.Services {
		if !rec.owns(cmd.Account, v) || q.Source != "" && selfSourceID(v) != src.ID || q.Rule != "" && q.Rule != v.ID {
			continue
		}
		ids = append(ids, v.ID)
		n := u.Visible[v.ID]
		raw = raw.add(n.RX, n.TX, n.Incomplete)
		if q.Scope == "rule" {
			if v.SharedQuota == nil || q.Rule == "" {
				return nil, problem(422, "该规则没有独立共享额度")
			}
			next := *v.SharedQuota
			next.Epoch = epoch
			c.Services[i].SharedQuota = &next
		}
		if q.Scope == "grant" && v.GrantQuota != nil {
			next := *v.GrantQuota
			next.Epoch = epoch
			c.Services[i].GrantQuota = &next
		}
	}
	switch q.Scope {
	case "display":
		if len(ids) == 0 {
			return nil, problem(422, "没有符合条件的展示统计")
		}
	case "grant":
		if q.Rule != "" || q.Source == "" || src.Grant.Limits == nil || src.Grant.Limits.QuotaBytes == 0 {
			return nil, problem(422, "此授权没有可重置的共享额度")
		}
	case "rule":
		if len(ids) != 1 || q.Rule == "" {
			return nil, problem(422, "请选择一条有独立额度的规则")
		}
	case "metered":
		if q.Rule != "" || src.Kind != "metered" {
			return nil, problem(422, "请选择一份按量自助授权")
		}
	default:
		return nil, problem(422, "未知重置范围")
	}
	proof := memberHash([]any{session, cmd.Account, cmd.Revision, cmd.Version, cmd.Key, q.Scope, q.Source, q.Rule, q.Reason, ids})
	key := "self-reset/" + cmd.Account
	if actor == "portal:"+cmd.Account {
		key += "/portal"
	} else if actor != "admin" {
		key += "/bot/" + identity.Hash(actor)
	}
	if cmd.Preview {
		token := identity.Random()
		if err := persist.Save(tx, key, selfBatchTicket{Digest: proof, Token: identity.Hash(token), Expires: now.Add(5 * time.Minute).Unix()}); err != nil {
			return nil, err
		}
		return map[string]any{"status": "preview", "ticket": token, "scope": q.Scope, "count": len(ids), "rules": ids, "usage": raw}, nil
	}
	var ticket selfBatchTicket
	if persist.Load(tx, key, &ticket) != nil || ticket.Digest != proof || ticket.Expires <= now.Unix() || !identity.Matches(ticket.Token, identity.Hash(q.Ticket)) {
		return nil, problem(409, "重置预览已过期或范围变化，请重新核对")
	}
	if e := persist.Save(tx, key, selfBatchTicket{}); e != nil {
		return nil, e
	}
	if e := audit(tx, actor, "selfservice_reset_"+q.Scope, cmd.Account+"/"+q.Reason+"/"+memberHash(ids)); e != nil {
		return nil, e
	}
	day := now.Format(time.DateOnly)
	switch q.Scope {
	case "display":
		if rec.Baselines == nil {
			rec.Baselines = map[string]selfBaseline{}
		}
		for _, id := range ids {
			usage := u.Today[id]
			rec.Baselines[id] = selfBaseline{Day: day, At: now.Unix(), RX: usage.RX, TX: usage.TX}
		}
	case "metered":
		book, e := selfBillingBook(tx)
		if e != nil {
			return nil, e
		}
		seat := book.Seats[src.ID]
		if seat == nil || seat.Account != cmd.Account {
			return nil, problem(409, "未找到对应按量记录")
		}
		orders, e := meteredOrders(tx, seat.ID)
		if e != nil {
			return nil, e
		}
		seat.Stats = selfBaseline{Day: day, At: now.Unix(), RX: orders[day].RX, TX: orders[day].TX}
		if e = persist.Save(tx, selfMeterKey, book); e != nil {
			return nil, e
		}
	case "grant", "rule":
		if len(ids) > 0 {
			if q.Scope == "grant" {
				rec.Pending = &selfGrantTransition{Source: src.ID, Epoch: epoch}
			}
			return selfDeploy(tx, "selfservice:admin:"+cmd.Account, cmd, cur, rec, c, q.Rule, true)
		}
		rec.setEpoch(src.ID, epoch)
	}
	rec.Version++
	if e = persist.Save(tx, "selfservice/"+cmd.Account, rec); e != nil {
		return nil, e
	}
	answer := map[string]string{"status": "succeeded"}
	return answer, persist.Save(tx, selfReceiptKey(cmd, actor != "portal:"+cmd.Account), selfReceipt{Digest: selfServiceRequestHash(cmd), Response: []byte(`{"status":"succeeded"}`)})
}
