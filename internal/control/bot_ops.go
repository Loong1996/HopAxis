package control

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type chatAccount struct {
	ID, Email string
	Enabled   bool
	Cents     int64
}

func accountRef(tx *sql.Tx, ref string) (chatAccount, error) {
	ref = strings.TrimPrefix(ref, "#")
	rows, e := tx.Query("SELECT id,email,enabled,cents FROM commerce_accounts WHERE id=? OR email=? ORDER BY id LIMIT 2", ref, strings.ToLower(ref))
	if e != nil {
		return chatAccount{}, e
	}
	defer rows.Close()
	var x chatAccount
	if !rows.Next() || rows.Scan(&x.ID, &x.Email, &x.Enabled, &x.Cents) != nil || x.ID == "" || rows.Next() {
		return chatAccount{}, problem(422, "账号不唯一或不存在，请指定账号 ID")
	}
	return x, rows.Err()
}
func accountSummary(u chatAccount) string {
	state := "正常"
	if !u.Enabled {
		state = "停用"
	}
	return u.ID + " · " + state + " · " + strconv.FormatInt(u.Cents, 10) + " 分"
}
func chatAccounts(tx *sql.Tx, page int) (botReply, error) {
	rows, e := tx.Query("SELECT id,email,enabled,cents FROM commerce_accounts ORDER BY id LIMIT ? OFFSET ?", privatePage+1, (page-1)*privatePage)
	if e != nil {
		return botReply{}, e
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var x chatAccount
		if e = rows.Scan(&x.ID, &x.Email, &x.Enabled, &x.Cents); e != nil {
			return botReply{}, e
		}
		lines = append(lines, accountSummary(x))
	}
	if e = rows.Err(); e != nil {
		return botReply{}, e
	}
	if len(lines) == 0 {
		return message("没有更多用户。"), nil
	}
	return message(strings.Join(lines[:min(len(lines), privatePage)], "\n"), botPages("ops users", page, len(lines) > privatePage)...), nil
}
func chatUser(tx *sql.Tx, ref string, page int) (botReply, error) {
	u, e := accountRef(tx, ref)
	if e != nil {
		return botReply{}, e
	}
	rec, e := selfLoad(tx, u.ID)
	if e != nil {
		return botReply{}, e
	}
	cur, e := current(tx)
	if e != nil {
		return botReply{}, e
	}
	lines := []string{}
	rows, e := tx.Query("SELECT account,plan,service,expires FROM commerce_subscriptions WHERE ?='' OR account=? ORDER BY expires DESC", u.ID, u.ID)
	if e != nil {
		return botReply{}, e
	}
	for rows.Next() {
		var account, plan, service string
		var expires int64
		if e = rows.Scan(&account, &plan, &service, &expires); e != nil {
			rows.Close()
			return botReply{}, e
		}
		if account == u.ID && expires > 0 {
			lines = append(lines, "套餐 "+plan+" · "+time.Unix(expires, 0).UTC().Format(time.DateOnly)+" UTC")
		}
	}
	rows.Close()
	if e = rows.Err(); e != nil {
		return botReply{}, e
	}
	for _, v := range chatSources(rec, cur) {
		lines = append(lines, "授权 "+v.handle(u.ID))
	}
	for _, v := range cur.Catalog.Services {
		if rec.owns(u.ID, v) {
			lines = append(lines, "自助规则 "+ruleHandle(u.ID, v.ID)+" · "+strconv.Itoa(v.Port))
		}
	}
	start := min(len(lines), (page-1)*privatePage)
	return message(accountSummary(u)+"\n"+strings.Join(lines[start:min(len(lines), start+privatePage)], "\n"), botPages("ops user "+u.ID, page, start+privatePage < len(lines))...), nil
}
func reviewRenewal(tx *sql.Tx, uid, plan string) (commercePurchase, string, string, error) {
	var cmd commercePurchase
	user, e := accountRef(tx, uid)
	if e != nil || !user.Enabled {
		return cmd, "", "", problem(403, "账户不可用")
	}
	p, e := salePlan(tx, plan)
	if e != nil {
		return cmd, "", "", e
	}
	sid, expires, version, e := readSubscription(tx, user.ID, p.ID)
	if e != nil || sid == "" || expires <= 0 {
		return cmd, "", "", problem(409, "尚未持有该订阅")
	}
	cur, e := current(tx)
	if e != nil {
		return cmd, "", "", e
	}
	effective, e := authorizedProduct(tx, cur, user.ID, p, sid, expires, "gift", time.Now().UTC())
	if e != nil {
		return cmd, "", "", e
	}
	_, sec, e := portalSecurity(tx, user.ID)
	if e != nil {
		return cmd, "", "", e
	}
	cmd = commercePurchase{PlanVersion: &p.Revision, Plan: p.ID, Version: version}
	body := fmt.Sprintf("账号 %s，套餐 %s · %s。原到期 %s UTC，赠送续期 %d 天，余额扣款 0 分。", user.ID, botText(effective.Name, 48), p.ID, time.Unix(expires, 0).UTC().Format(time.DateTime), effective.Days)
	return cmd, body, memberHash([]any{sec, user.ID, cmd, cur.Revision, effective}), nil
}
func chatRenew(tx *sql.Tx, a chatActor, x chatPending, apply bool) (botReply, error) {
	c, summary, digest, e := reviewRenewal(tx, x.User, x.Plan)
	if e != nil {
		return botReply{}, e
	}
	if !apply {
		x.Proof = digest
		return pendingChat(tx, a, x, summary)
	}
	if x.Proof != digest {
		return message("原订阅或套餐已变化，请重新核对。"), nil
	}
	c.Key = x.Key
	result, e := commercePurchaseTx(tx, x.User, c, "gift")
	if e != nil {
		return botReply{}, e
	}
	order, ok := result.(commerceOrder)
	if !ok {
		return botReply{}, problem(409, "订单状态待核实")
	}
	return botResult(tx, a, "续期请求已受理。", "", order.ID)
}
func chatReset(tx *sql.Tx, a chatActor, x chatPending, apply bool) (botReply, error) {
	cmd := x.Rule
	cmd.Preview = !apply
	cur, rec, e := cmd.check(tx, nil, true)
	if e != nil {
		return botReply{}, e
	}
	_, security, e := portalSecurity(tx, cmd.Account)
	if e != nil {
		return botReply{}, e
	}
	if apply && !identity.Matches(security, x.Proof) {
		return message("账户已变化，请重新确认。"), nil
	}
	result, e := selfResetAuthorized(tx, cmd, cur, rec, a.binding(), a.label())
	if e != nil {
		return botReply{}, e
	}
	if !apply {
		review := result.(map[string]any)
		cmd.Reset.Ticket = review["ticket"].(string)
		x.Proof = security
		usage := review["usage"].(selfUsage)
		text := map[string]string{"display": "重置展示统计，保留原始流水和已计费用量", "grant": "重置授权共享额度", "rule": "重置规则共享额度"}[cmd.Reset.Scope]
		return pendingChat(tx, a, x, fmt.Sprintf("%s · %s。范围 %d 条，当前展示收 %d B，发 %d B。", cmd.Account, text, review["count"], usage.RX, usage.TX))
	}
	var after selfRecord
	after, e = selfLoad(tx, cmd.Account)
	if e != nil {
		return botReply{}, e
	}
	if after.Job != rec.Job {
		return botResult(tx, a, "共享额度重置请求已提交。", after.Job, "")
	}
	return botResult(tx, a, "统计基线已更新。", "", "")
}
func (s *Server) chatAdmin(tx *sql.Tx, a chatActor, op string, args []string) (botReply, error) {
	if !a.Admin {
		return botReply{}, problem(403, "需要独立管理员授权")
	}
	if e := audit(tx, a.label(), "private_admin", "operations"); e != nil {
		return botReply{}, e
	}
	switch op {
	case "upgrade", "rollback":
		return s.proposeBotUpdate(tx, a, op, args)
	case "receipts":
		n, e := botPage(args)
		if e != nil {
			return botReply{}, e
		}
		list, e := botUpdateRecords(tx)
		if e != nil {
			return botReply{}, e
		}
		var lines []string
		for _, v := range list {
			if v.Channel != a.Channel || v.Subject != a.Subject {
				continue
			}
			role := "控制器"
			if v.Node != "" {
				role = "节点 " + botText(v.Node, 36)
			}
			lines = append(lines, v.ID[:min(8, len(v.ID))]+" · "+role+" · "+v.Target+" · "+botState(s.botUpdateStatus(tx, v)))
		}
		start := (n - 1) * privatePage
		if start >= len(lines) {
			return message("本页没有更新回执。"), nil
		}
		return message(strings.Join(lines[start:min(len(lines), start+privatePage)], "\n"), botPages("ops receipts", n, start+privatePage < len(lines))...), nil
	case "update":
		if len(args) == 1 {
			return s.botUpdateConfirm(tx, a, args[0])
		}
	case "users":
		n, e := botPage(args)
		if e != nil {
			return botReply{}, e
		}
		return chatAccounts(tx, n)
	case "user":
		if len(args) > 0 {
			n, e := botPage(args[1:])
			if e != nil {
				return botReply{}, e
			}
			return chatUser(tx, args[0], n)
		}
	case "renew", "reset":
		if len(args) < 2 {
			return message("请先使用 /ops user 账号 查询范围。"), nil
		}
		user, e := accountRef(tx, args[0])
		if e != nil {
			return botReply{}, e
		}
		x := chatPending{Key: identity.Random(), Kind: op, User: user.ID}
		if op == "renew" && len(args) == 2 {
			x.Plan = args[1]
			return chatRenew(tx, a, x, false)
		}
		if op != "reset" {
			break
		}
		cur, e := current(tx)
		if e != nil {
			return botReply{}, e
		}
		rec, e := selfLoad(tx, user.ID)
		if e != nil {
			return botReply{}, e
		}
		q := selfReset{Scope: args[1], Reason: "私聊管理员核对 " + x.Key[:8]}
		switch {
		case q.Scope == "display" && len(args) == 2:
		case q.Scope == "rule" && len(args) == 3:
			var rule spec.Service
			rule, e = chatOwned(cur, user.ID, rec, args[2])
			if e != nil {
				return botReply{}, e
			}
			q.Rule = rule.ID
		case q.Scope == "grant" && len(args) == 3:
			q.Source = args[2]
		default:
			return message("请选择 display、grant 授权编号或 rule 规则编号。"), nil
		}
		x.Rule = selfCommand{Account: user.ID, Revision: cur.Revision, Version: rec.Version, Key: x.Key, Action: "reset", Reset: &q}
		return chatReset(tx, a, x, false)
	}
	return message("请使用 /ops help 查看管理员命令。"), nil
}
