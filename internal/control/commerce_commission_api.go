package control

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func commissionAliasKey(code string) string { return commissionRoot + "invite/" + identity.Hash(code) }
func inviteSponsor(tx *sql.Tx, code string) (string, error) {
	if !commerceKey.MatchString(code) {
		return "", problem(422, "邀请码无效")
	}
	var id string
	e := tx.QueryRow("SELECT id FROM commerce_accounts WHERE invite=? AND enabled=1", code).Scan(&id)
	if errors.Is(e, sql.ErrNoRows) {
		if err := persist.Load(tx, commissionAliasKey(code), &id); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if id == "" {
			return "", problem(422, "邀请码无效")
		}
		ok, e := tgEnabled(tx, id)
		if e != nil {
			return "", e
		}
		if !ok {
			return "", problem(422, "邀请码无效")
		}
		m, e := commissionMemberFor(tx, id)
		if e != nil {
			return "", e
		}
		for _, invite := range m.Invites {
			if invite.Active && invite.Code == code {
				return id, nil
			}
		}
		return "", problem(422, "邀请码无效")
	}
	return id, e
}
func changeMember(tx *sql.Tx, actor string, c commissionCommand, now int64) (commissionReceipt, error) {
	out := commissionReceipt{ID: c.ID, Action: c.Action}
	if !commerceKey.MatchString(c.Account) {
		return out, problem(422, "请核对推广账号")
	}
	if ok, e := tgEnabled(tx, c.Account); e != nil {
		return out, e
	} else if !ok {
		return out, problem(409, "推广账号不可用")
	}
	member, e := commissionMemberFor(tx, c.Account)
	if e != nil {
		return out, e
	}
	if member.Revision != c.Revision {
		return out, problem(409, "邀请码或个人比例已更新，请刷新后再操作")
	}
	switch c.Action {
	case "rate":
		if actor != "admin" || c.Inherit == (c.BPS != nil) || c.BPS != nil && (*c.BPS < 0 || *c.BPS > 10000) {
			return out, problem(422, "请填写 0–10000 基点，或选择沿用默认比例")
		}
		member.BPS = c.BPS
		out.ID = c.Account
	case "invite_limit":
		if actor != "admin" || !validInviteLimit(c.InviteLimit) || c.Inherit == (c.InviteLimit != nil) {
			return out, problem(422, "请选择沿用默认或填写 0–64 个邀请码")
		}
		member.InviteLimit = c.InviteLimit
		out.ID = c.Account
	case "invite":
		policy, err := commissionTermsFor(tx)
		if err != nil {
			return out, err
		}
		used, limit := member.invitationQuota(policy)
		if actor != c.Account || !commerceText(c.Label, 56) {
			return out, problem(422, "请填写邀请码名称")
		}
		if used >= limit {
			return out, problem(409, "已达有效邀请码上限，可先撤销不再使用的附加邀请码")
		}
		// Keep bounded history without exhausting active slots on revocation.
		if len(member.Invites) >= 64 {
			for i, v := range member.Invites {
				if !v.Active {
					if _, err = tx.Exec("DELETE FROM kv WHERE k=?", commissionAliasKey(v.Code)); err != nil {
						return out, err
					}
					member.Invites = append(member.Invites[:i], member.Invites[i+1:]...)
					break
				}
			}
		}
		code := "I-" + identity.Random()
		alias := commissionAliasKey(code)
		var old string
		if e = persist.Load(tx, alias, &old); e == nil {
			return out, problem(409, "邀请码冲突，请重试")
		} else if !errors.Is(e, sql.ErrNoRows) {
			return out, e
		}
		member.Invites = append(member.Invites, commissionInvite{Code: code, Label: c.Label, Active: true, Created: now})
		out.ID = code
		if e = persist.Save(tx, alias, c.Account); e != nil {
			return out, e
		}
	case "revoke":
		if actor != c.Account {
			return out, problem(403, "只能管理本人的邀请码")
		}
		found := false
		for i, v := range member.Invites {
			if v.Code == c.ID && v.Active {
				member.Invites[i].Active = false
				found = true
				break
			}
		}
		if !found {
			return out, problem(404, "未找到可撤销的附加邀请码")
		}
	default:
		return out, problem(422, "不支持的推广操作")
	}
	member.Revision++
	out.Revision = member.Revision
	if e = persist.Save(tx, commissionProfile(c.Account), member); e != nil {
		return out, e
	}
	return out, audit(tx, actor, "commission_"+c.Action, c.Account)
}

func commissionMutation(tx *sql.Tx, actor string, c commissionCommand, now int64, web ...string) (any, error) {
	root := ""
	if c.Action == "reveal" || c.Action == "evidence" || c.Action == "approve" || c.Action == "paid" || c.Action == "withdraw" ||
		c.Action == "policy" && c.Policy != nil && c.Policy.Withdraw {
		root = payoutConfigured(web)
	}
	if actor != "admin" && c.Account != actor {
		return nil, problem(401, "登录状态已变更")
	}
	if c.Action == "reveal" || c.Action == "evidence" {
		return inspectPayout(tx, actor, c, root)
	}
	if !c.Confirm || !commerceKey.MatchString(c.Key) {
		return nil, problem(400, "请核对本次佣金操作并提交请求编号")
	}
	if c.InviteLimit != nil && c.Action != "invite_limit" || c.Recipient != "" && c.Action != "withdraw" || c.Proof != "" && c.Action != "paid" || c.Policy != nil && c.Action != "policy" || c.BPS != nil && c.Action != "rate" {
		return nil, problem(400, "请分开确认不同操作")
	}
	key := identity.Hash("commission/" + actor + "/" + c.Key)
	storage := commissionRoot + "request/" + key
	hash := c.digest(root)
	var previous commissionReplay
	if e := persist.Load(tx, storage, &previous); e == nil {
		if previous.Digest != hash {
			return nil, problem(409, "重复请求与原操作不一致，请核对历史记录")
		}
		return previous.Receipt, nil
	} else if !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	out := commissionReceipt{Action: c.Action, ID: c.ID}
	var e error
	if actor == "admin" {
		switch c.Action {
		case "policy":
			if c.Policy == nil {
				return nil, problem(400, "缺少佣金规则")
			}
			config, err := commissionTermsFor(tx)
			if err != nil {
				return nil, err
			}
			next := *c.Policy
			if err = next.validate(); err != nil {
				return nil, err
			}
			if next.Revision != config.Revision {
				return nil, problem(409, "佣金规则已更新，请重新核对")
			}
			if next.Withdraw && root == "" {
				return nil, problem(409, "请先配置 32 字节本机提现密钥文件，权限须为 0600 或更严")
			}
			next.Revision++
			out.Revision = next.Revision
			if err = persist.Save(tx, commissionPolicyKey, next); err != nil {
				return nil, err
			}
			e = audit(tx, actor, "commission_policy", next.Mode+"/"+strconv.FormatInt(next.Revision, 10))
		case "rate", "invite_limit":
			out, e = changeMember(tx, actor, c, now)
		case "approve", "paid", "reject":
			out, e = payoutReview(tx, c, root, now)
		case "reverse":
			e = reverseCommission(tx, c.ID, c.Revision, c.Reason, now)
		default:
			return nil, problem(403, "请在客户本人账号发起此操作")
		}
	} else {
		switch c.Action {
		case "invite", "revoke":
			out, e = changeMember(tx, actor, c, now)
		case "transfer", "withdraw":
			out, e = commissionCash(tx, actor, c, key, root, now)
		default:
			return nil, problem(403, "未获授权的佣金操作")
		}
	}
	if e != nil {
		return nil, e
	}
	return out, persist.Save(tx, storage, commissionReplay{Digest: hash, Receipt: out})
}

type commissionView struct {
	commissionMove
	State    string      `json:"state,omitempty"`
	Revision int64       `json:"revision,omitempty"`
	BPS      int64       `json:"bps"`
	Basis    int64       `json:"basis,omitempty"`
	Unlock   int64       `json:"unlock,omitempty"`
	Payment  string      `json:"payment,omitempty"`
	Reason   string      `json:"reason,omitempty"`
	Case     *payoutView `json:"case,omitempty"`
}

func commissionEntry(tx *sql.Tx, id int64, actor string) (commissionView, error) {
	var out commissionView
	if e := persist.Load(tx, commissionEntryKey(id), &out.commissionMove); e != nil {
		return out, e
	}
	if out.ID != id || actor != "admin" && out.Account != actor {
		return out, problem(403, "佣金流水不属于当前账号")
	}
	if out.Order != "" {
		var o commissionEarned
		if e := persist.Load(tx, commissionEarnKey(out.Order), &o); e != nil {
			return out, e
		}
		if o.Terms.Sponsor != out.Account {
			return out, errors.New("佣金流水与归属不一致")
		}
		out.State, out.Revision, out.BPS, out.Basis, out.Unlock = o.State, o.Revision, o.Terms.BPS, o.Basis, o.Release
		if actor == "admin" {
			out.Payment, out.Reason = o.Payment, o.Reason
		} else {
			out.Order = identity.Hash("commission/" + actor + "/" + out.Order)[:20]
		}
	}
	if out.Payout != "" {
		var p commissionPayout
		if e := persist.Load(tx, commissionCaseKey(out.Payout), &p); e != nil {
			return out, e
		}
		if p.Item.Account != out.Account {
			return out, errors.New("提现流水与归属不一致")
		}
		out.Case = &p.Item
		out.State = p.Item.State
	}
	if actor != "admin" {
		out.Reference = identity.Hash("public/" + actor + "/" + out.Reference)[:20]
	}
	return out, nil
}
func commissionState(tx *sql.Tx, actor string, r *http.Request, web ...string) (any, error) {
	q := r.URL.Query()
	account := q.Get("account")
	if actor != "admin" && actor != account {
		return nil, problem(401, "登录状态已变更")
	}
	if account != "" && !commerceKey.MatchString(account) {
		return nil, problem(422, "账号无效")
	}
	policy, e := commissionTermsFor(tx)
	if e != nil {
		return nil, e
	}
	idx, e := commissionIndexOf(tx)
	if e != nil {
		return nil, e
	}
	ready := payoutConfigured(web) != ""
	result := map[string]any{"account": account, "policy": policy, "key_ready": ready}
	serial := idx.Serial
	if account != "" {
		var primary string
		if e = tx.QueryRow("SELECT invite FROM commerce_accounts WHERE id=?", account).Scan(&primary); e != nil {
			return nil, e
		}
		m, e := commissionMemberFor(tx, account)
		if e != nil {
			return nil, e
		}
		w, e := commissionWalletFor(tx, account)
		if e != nil {
			return nil, e
		}
		rate := policy.BPS
		if m.BPS != nil {
			rate = *m.BPS
		}
		result["invite_count"], result["invite_limit"] = m.invitationQuota(policy)
		if actor == "admin" {
			m.Invites = nil
		} else {
			result["invite"] = primary
		}
		result["member"], result["wallet"], result["rate"] = m, w, rate
		serial = w.Sequence
	}
	if actor == "admin" {
		cases := []payoutView{}
		for _, id := range idx.Requests {
			var row commissionPayout
			if e = persist.Load(tx, commissionCaseKey(id), &row); e != nil {
				return nil, e
			}
			if account == "" || account == row.Item.Account {
				cases = append(cases, row.Item)
			}
		}
		result["requests"] = cases
	}
	if cursor := q.Get("before"); cursor != "" {
		value, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil || value < 1 || value > serial {
			return nil, problem(400, "分页位置无效")
		}
		serial = value
	}
	ledger := []commissionView{}
	for len(ledger) < 50 && serial > 0 {
		id := serial
		if account != "" {
			if e = persist.Load(tx, commissionLocalKey(account, serial), &id); e != nil {
				return nil, e
			}
		}
		entry, e := commissionEntry(tx, id, actor)
		if e != nil {
			return nil, e
		}
		if account != "" && entry.Account != account {
			return nil, problem(409, "佣金索引不匹配")
		}
		ledger = append(ledger, entry)
		serial--
	}
	result["entries"], result["before"] = ledger, serial
	return result, nil
}
func (s *Server) commissionAPI(r *http.Request, admin bool, customer *commissionCommand) (any, error) {
	var c commissionCommand
	if customer != nil {
		c = *customer
	} else if r.Method == "POST" {
		if e := decode(r, &c); e != nil {
			return nil, e
		}
	}
	var out any
	e := s.db.Update(func(tx *sql.Tx) error {
		actor := "admin"
		if !admin {
			id, e := commercePrincipal(tx, r)
			if e != nil {
				return e
			}
			if id == "" || id == "admin" || supportMode(r) != nil {
				return problem(403, "佣金账户仅限本人操作")
			}
			actor = id
		}
		if r.Method == "POST" && (c.Action == "reveal" || c.Action == "evidence" || c.Action == "withdraw" || c.Action == "transfer" || c.Action == "invite" || c.Action == "revoke") && !s.portalAuth.allow("commission/"+actor, 30, time.Minute) {
			return problem(429, "操作过于频繁，请稍后再试")
		}
		now := time.Now().Unix()
		if e := matureCommissions(tx, now); e != nil {
			return e
		}
		var e error
		if r.Method == "GET" {
			out, e = commissionState(tx, actor, r, s.payoutKey())
		} else {
			out, e = commissionMutation(tx, actor, c, now, s.payoutKey())
		}
		return e
	})
	return out, e
}
func (s *Server) commissionMaturities() error {
	index, e := commissionIndexOf(s.db)
	if e != nil || index.Deferred <= 0 {
		return e
	}
	return s.db.Update(func(tx *sql.Tx) error { return matureCommissions(tx, time.Now().Unix()) })
}
func init() {
	register(module{App: "commerce", Routes: func(s *Server, m *http.ServeMux) {
		m.HandleFunc("POST /api/v2/portal/commissions/qr", s.inviteQR)
		for _, verb := range []string{"GET", "POST"} {
			s.adminRoute(m, verb+" /commerce/commissions", func(r *http.Request) (any, error) { return s.commissionAPI(r, true, nil) })
			m.HandleFunc(verb+" /api/v2/portal/commissions", func(w http.ResponseWriter, r *http.Request) {
				r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
				var payload commissionCommand
				if r.Method == "POST" {
					if e := portalJSON(w, r, &payload); e != nil {
						write(w, nil, e)
						return
					}
				}
				out, e := s.commissionAPI(r, false, &payload)
				write(w, out, e)
			})
		}
	}})
}
