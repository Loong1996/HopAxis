package control

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func (s *Server) guideBusiness(tx *sql.Tx, a chatActor, p botPolicy, step *guideStep) (guideDecision, error) {
	var d guideDecision
	kind, args := step.Input.Kind, step.Input.Values
	op, ok := assistant.OperationFor(kind)
	if !ok || !a.Admin || len(op.Fields) != len(args) || len(args) == 0 {
		return d, problem(403, "管理员操作不可用")
	}
	if op.Scope == "bulletins" {
		return guideBulletin(tx, a, step)
	}
	cmd := commerceCommand{Key: step.Key}
	var user chatAccount
	var e error
	var evidence []any
	if slices.Contains(op.Fields, "account") {
		user, e = accountRef(tx, args[0])
		if e != nil {
			return d, e
		}
		// Bind a name to an immutable account ID before a later step can
		// reference it, even if another account subsequently receives the email.
		args[0] = user.ID
		cmd.Account = user.ID
		var security string
		if e = persist.Load(tx, "commerce/security/"+user.ID, &security); e != nil && !errors.Is(e, sql.ErrNoRows) {
			return d, e
		}
		var seq int64
		if e = tx.QueryRow("SELECT COALESCE(MAX(seq),0) FROM commerce_ledger WHERE account=?", user.ID).Scan(&seq); e != nil {
			return d, e
		}
		evidence = append(evidence, user, security, seq)
	}
	cur, e := current(tx)
	if e != nil {
		return d, e
	}
	evidence = append(evidence, cur.Revision)
	switch kind {
	case "create-plan", "plan-price", "meter-policy", "meter-grant", "meter-stop", "resource-grant", "resource-revoke":
		if a.Channel != "web" {
			return d, problem(403, "此操作只能在管理网页预览确认")
		}
		result, e := guideProduct(tx, cur, step, user)
		result.Proof = memberHash([]any{step.Input, evidence, result.Proof})
		return result, e
	case "ledger":
		var n, in, out int64
		if e = tx.QueryRow("SELECT COUNT(*),COALESCE(SUM(CASE WHEN delta>0 THEN delta ELSE 0 END),0),COALESCE(SUM(CASE WHEN delta<0 THEN -delta ELSE 0 END),0) FROM commerce_ledger WHERE account=?", user.ID).Scan(&n, &in, &out); e != nil {
			return d, e
		}
		d.Text = fmt.Sprintf("%s。余额流水 %d 笔，入账 %d 分，出账 %d 分。含余额调账和补偿，不能当作在线实收。", accountSummary(user), n, in, out)
		evidence = append(evidence, n, in, out)
	case "adjust":
		amount, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || len(args[1]) < 2 || !strings.ContainsAny(args[1][:1], "+-") || amount == 0 || amount > p.MaxCents || amount < -p.MaxCents || !user.Enabled || !commerceText(args[2], 160) || !textOps(args[2], 160) {
			return d, problem(422, "请输入带符号的整数分和简短原因，核对单笔调账上限及账号状态")
		}
		if user.Cents+amount < 0 || user.Cents+amount > commerceMaxCents {
			return d, problem(409, "调账后余额超出范围")
		}
		cmd.Action, cmd.Amount, cmd.Text = "adjust", amount, args[2]
		d.Text = fmt.Sprintf("账号 %s，余额 %d 分 → %d 分。本次 %+d 分，原因 %s。", user.ID, user.Cents, user.Cents+amount, amount, cmd.Text)
	case "enable-user", "disable-user":
		cmd.Action, cmd.Enabled = "account", kind == "enable-user"
		if cmd.Enabled == user.Enabled {
			return d, problem(409, "账号已是所选状态")
		}
		d.Text = op.Label + " " + user.ID
		if !cmd.Enabled {
			d.Text += "。将使现有用户中心会话失效。"
		}
	case "renew":
		purchase, summary, proof, e := reviewRenewal(tx, user.ID, stringValue(args[1]))
		if e != nil {
			return d, e
		}
		cmd.Action, cmd.ID, cmd.PlanVersion, cmd.SubscriptionVersion = "gift", purchase.Plan, purchase.PlanVersion, purchase.Version
		d.Text = summary
		evidence = append(evidence, proof)
	case "grant", "revoke", "publish", "unlist":
		id := stringValue(args[len(args)-1])
		row, e := salePlan(tx, id)
		if e != nil {
			return d, problem(404, "未找到套餐")
		}
		var enabled bool
		if e = tx.QueryRow("SELECT enabled FROM commerce_plans WHERE id=?", id).Scan(&enabled); e != nil {
			return d, e
		}
		evidence = append(evidence, row, enabled)
		cmd.ID = id
		cmd.Enabled = kind == "grant" || kind == "publish"
		cmd.Revision = &cur.Revision
		if cmd.Enabled {
			bind, e := commerceBinding(cur.Catalog, row)
			if e != nil || !identity.Matches(bind, row.Binding) {
				return d, problem(409, "套餐关联资源发生变化，请先在套餐页面核对")
			}
		}
		d.Text = fmt.Sprintf("%s %s · #%s，默认每期 %d 天，标价 %d 分。", op.Label, row.Name, id, row.Days, row.Price)
		if kind == "grant" || kind == "revoke" {
			var n int
			if e = tx.QueryRow("SELECT count(*) FROM commerce_grants WHERE account=? AND plan=?", user.ID, id).Scan(&n); e != nil {
				return d, e
			}
			if (n > 0) == cmd.Enabled {
				return d, problem(409, "授权已是所选状态")
			}
			if cmd.Enabled && !user.Enabled {
				return d, problem(409, "账户已停用")
			}
			evidence = append(evidence, n)
			cmd.Action = "grant"
			d.Text += "\n账号 " + user.ID + "。只调整定向购买资格，公开套餐与存量订阅不受影响。"
		} else {
			cmd.Action = "listing"
			if enabled == cmd.Enabled {
				return d, problem(409, "套餐已是所选状态")
			}
			d.Text += "\n存量订阅保持原期限。"
		}
	case "registration", "tickets":
		cfg, e := commerceConfig(tx)
		if e != nil {
			return d, e
		}
		evidence = append(evidence, cfg)
		on, e := guideBool(args[0])
		if e != nil {
			return d, e
		}
		cmd.Action = "settings"
		cmd.Settings = cfg
		if kind == "tickets" {
			if on && !s.appEnabled("tickets") {
				return d, problem(403, "请先在应用中心启用工单")
			}
			cmd.Settings.Tickets = on
		} else {
			cmd.Settings.Registration = on
		}
		if cfg == cmd.Settings {
			return d, problem(409, "设置已是所选状态")
		}
		d.Text = op.Label + " → " + map[bool]string{true: "开启", false: "关闭"}[on] + "。其余设置保持不变。"
	default:
		return d, problem(403, "未授权的助手操作")
	}
	d.Proof = memberHash([]any{step.Input, cmd, evidence})
	d.apply = func() (guideReceipt, error) {
		if kind == "ledger" {
			return guideReceipt{Result: "已查询"}, nil
		}
		switch cmd.Action {
		case "settings", "adjust", "account", "grant", "listing", "gift":
		default:
			return guideReceipt{}, problem(403, "助手无权执行此类交易")
		}
		if cmd.Action == "adjust" {
			var n int
			if e := tx.QueryRow("SELECT count(*) FROM commerce_ledger WHERE ref=?", "adjust/"+step.Key).Scan(&n); e != nil || n != 0 {
				return guideReceipt{}, problem(409, "已有同一调账流水，请先对账")
			}
		}
		result, e := adminCommerceAction(tx, cmd)
		if e != nil {
			return guideReceipt{}, e
		}
		if e = audit(tx, a.label(), "assistant_"+cmd.Action, cmd.Account+"/"+cmd.ID+"/"+step.Key); e != nil {
			return guideReceipt{}, e
		}
		if cmd.Action == "gift" {
			order, ok := result.(commerceOrder)
			if !ok || order.Account != user.ID || order.Kind != "gift" {
				return guideReceipt{}, problem(409, "续期结果待核实")
			}
			return guideReceipt{Order: order.ID}, nil
		}
		return guideReceipt{Result: "已完成"}, nil
	}
	return d, nil
}
func guideBulletin(tx *sql.Tx, a chatActor, step *guideStep) (guideDecision, error) {
	var d guideDecision
	board, e := loadBulletins(tx)
	if e != nil {
		return d, e
	}
	args := step.Input.Values
	cmd := bulletinCommand{Version: board.Version}
	now := time.Now().Unix()
	if step.Input.Kind == "announce" {
		draft := bulletinDraft{Audience: "all", bulletinText: bulletinText{Title: args[0], Body: args[1]}}
		if e = draft.validate(tx, now); e != nil {
			return d, e
		}
		if !a.web() && (len(draft.Body) > 650 || botText(draft.Title, 100) != draft.Title || botText(draft.Body, 650) != draft.Body) {
			return d, problem(422, "请在管理面板预览完整公告")
		}
		draft.PublishAt = 0 // publish at confirmation, not draft time
		cmd.Action = "create"
		cmd.Item = &draft
		d.Text = "立即向全部客户发布公告「" + draft.Title + "」\n" + draft.Body
	} else {
		cmd.ID = stringValue(args[0])
		cmd.Action = "withdraw"
		i := slices.IndexFunc(board.Items, func(x bulletin) bool { return cmd.ID == x.ID && !x.ended(now) })
		if i < 0 {
			return d, problem(409, "公告不存在或已撤回")
		}
		d.Text = "撤回公告「" + board.Items[i].Title + "」"
	}
	d.Proof = memberHash(cmd)
	d.apply = func() (guideReceipt, error) {
		return guideReceipt{Result: "已完成"}, board.change(tx, cmd, time.Now().Unix())
	}
	return d, nil
}
