package control

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"golang.org/x/crypto/bcrypt"
)

type commerceCommand struct {
	Target          *int64 `json:"target,omitempty"`
	ExpectedBalance *int64 `json:"expected_balance,omitempty"`
	ExpectedSeq     *int64 `json:"expected_seq,omitempty"`
	PlanVersion     *int64 `json:"plan_version,omitempty"`
	commerceSelection
	SubscriptionVersion string           `json:"subscription_version"`
	Action              string           `json:"action"`
	Account             string           `json:"account"`
	Revision            *int64           `json:"revision"`
	ID                  string           `json:"id"`
	Key                 string           `json:"key"`
	Enabled             bool             `json:"enabled"`
	Password            string           `json:"password"`
	Current             string           `json:"current"`
	Settings            commerceSettings `json:"settings"`
	Plan                commercePlan     `json:"plan"`
	Code                commerceCode     `json:"code"`
	Amount              int64            `json:"amount"`
	ExpectedStock       *int             `json:"expected_stock"`
	Text                string           `json:"text"`
	Subject             string           `json:"subject"`
	Coupon              string           `json:"coupon"`
}

func (s *Server) commerceReconcile() error {
	return s.db.Update(func(tx *sql.Tx) error {
		if err := expireDeployment(tx); err != nil {
			return err
		}
		return commerceSettleTx(tx)
	})
}
func (s *Server) commerceAPI(r *http.Request, actor string) (any, error) {
	admin := actor == "admin"
	var cmd commerceCommand
	var hash, original []byte
	if r.Method == "POST" {
		if e := decode(r, &cmd); e != nil {
			return nil, e
		}
		if cmd.Action != "purchase" && cmd.commerceSelection != (commerceSelection{}) {
			return nil, problem(422, "只有手动购买可选择周期和数量")
		}
		if cmd.Action == "password" && admin {
			return nil, problem(403, "请通过账户恢复页面复核管理身份后重设客户密码")
		}
		if cmd.Action == "password" {
			if !admin {
				if cmd.Account != "" && cmd.Account != actor {
					return nil, problem(401, "登录状态已变更")
				}
				if e := s.db.QueryRow("SELECT password FROM commerce_accounts WHERE id=?", actor).Scan(&original); e != nil {
					return nil, e
				}
				if bcrypt.CompareHashAndPassword(original, []byte(cmd.Current)) != nil {
					return nil, problem(403, "原密码错误")
				}
			}
			var e error
			hash, e = commercePass(cmd.Password)
			if e != nil {
				return nil, e
			}
		}
	}
	var result any
	// A commercial deployment must observe exactly the same single-writer
	// invariant as manual changes. Authenticate again inside the transaction.
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.db.Update(func(tx *sql.Tx) error {
		if !admin {
			uid, e := commercePrincipal(tx, r)
			if e != nil || actor != uid {
				return problem(401, "登录状态已变更")
			}
			// 标签页共享登录 Cookie。交易必须携带打开确认框时的账户，
			// 只用它校验用户意图，实际操作对象始终来自事务内的会话。
			switch cmd.Action {
			case "purchase", "withdraw", "redeem":
				if cmd.Account == "" {
					return problem(400, "请提交确认交易时的账户 ID")
				}
			}
			if cmd.Account != "" && cmd.Account != uid {
				return problem(401, "登录状态已变更")
			}
			cmd.Account = uid
		}
		if !s.appEnabled("tickets") && (cmd.Action == "create" || cmd.Action == "reply" || cmd.Action == "close" || r.URL.Path == "/api/v2/portal/ticket" || r.URL.Path == "/api/v2/commerce/ticket" || cmd.Action == "settings" && cmd.Settings.Tickets) {
			return problem(409, "请先在应用中心启用工单支持")
		}
		if e := commerceSettleTx(tx); e != nil {
			return e
		}
		var e error
		if r.Method == "GET" {
			if r.URL.Path == "/api/v2/portal/ticket" || r.URL.Path == "/api/v2/commerce/ticket" {
				c, err := commerceConfig(tx)
				if err != nil {
					return err
				}
				if !c.Tickets && !admin {
					return problem(403, "工单未启用")
				}
				var owner string
				id := r.URL.Query().Get("id")
				if err = tx.QueryRow("SELECT account FROM commerce_tickets WHERE id=?", id).Scan(&owner); err != nil {
					return err
				}
				if !admin && actor != owner {
					return problem(404, "未找到工单")
				}
				result, e = commerceRows(tx, "SELECT actor,body,at FROM commerce_replies WHERE ticket=? ORDER BY seq", id)
			} else {
				var view map[string]any
				view, e = commerceVisibleState(tx, actor, s.appEnabled("tickets"))
				if e != nil {
					return e
				}
				view["apps"] = s.portalApps()
				if admin {
					p, ok := r.Context().Value(principalKey{}).(principal)
					view["traffic_grants"] = ok && p.staff == nil && p.scope == "admin"
				}
				if !admin && supportMode(r) == nil && s.appEnabled("assistant") {
					policy, err := loadBotPolicy(tx)
					if err != nil {
						return err
					}
					if policy.UserGuide {
						view["assistant_steps"] = true
					}
				}
				if !admin && supportMode(r) == nil {
					if widgets := s.widgetRevision(tx, "portal"); widgets != "" {
						view["widgets_revision"] = widgets
					}
					if pages := s.siteMenu("customer"); len(pages) > 0 {
						view["site_pages"] = pages
					}
				}
				if !admin && s.appEnabled("payments") && supportMode(r) == nil {
					cfg, err := paymentConfig(tx)
					if err != nil {
						return err
					}
					view["direct"] = cfg.Direct && len(cfg.Active) > 0
				}
				if !admin {
					if support := supportMode(r); support != nil {
						view["support"] = map[string]any{"expires": support.Expires, "actions": support.Actions}
						for _, account := range view["accounts"].([]map[string]any) {
							delete(account, "invite")
						}
					} else {
						for _, account := range view["accounts"].([]map[string]any) {
							verified, err := verifiedEmail(tx, actor, account["email"].(string))
							if err != nil {
								return err
							}
							account["email_verified"] = verified
						}
					}
				}
				if !admin && s.appEnabled("bulletins") {
					if e = bulletinPortal(tx, actor, view); e != nil {
						return e
					}
				}
				result = view
			}
			return e
		}
		switch cmd.Action {
		case "password":
			if !admin {
				var stored []byte
				if e = tx.QueryRow("SELECT password FROM commerce_accounts WHERE id=?", actor).Scan(&stored); e != nil || !identity.Matches(string(stored), string(original)) {
					return problem(409, "账户已变更，请刷新")
				}
			}
			var row sql.Result
			row, e = tx.Exec("UPDATE commerce_accounts SET password=? WHERE id=?", hash, cmd.Account)
			if e == nil {
				if n, _ := row.RowsAffected(); n == 0 {
					return problem(404, "账号不存在")
				}
			}
			if e == nil {
				_, e = tx.Exec("DELETE FROM commerce_sessions WHERE account=?", cmd.Account)
				if e == nil {
					e = bumpSecurity(tx, cmd.Account)
				}
			}
		case "reply", "create", "close":
			result, e = s.commerceTickets(tx, actor, cmd.ID, cmd.Subject, cmd.Text, cmd.Action)
		case "purchase":
			if admin {
				return problem(400, "管理员请使用赠送操作")
			}
			result, e = commercePurchaseTx(tx, actor, commercePurchase{PlanVersion: cmd.PlanVersion, commerceSelection: cmd.commerceSelection, Plan: cmd.ID, Coupon: cmd.Coupon, Key: cmd.Key, Version: cmd.SubscriptionVersion}, "purchase")
		case "redeem":
			if admin {
				return problem(400, "请在用户中心操作")
			}
			if !s.portalAuth.allow("redeem-submit/"+actor, 30, time.Minute) {
				return problem(429, "兑换请求过于频繁")
			}
			result, e = redeemVoucher(tx, actor, cmd.Coupon, cmd.Key, cmd.SubscriptionVersion)
		case "withdraw":
			if admin {
				return problem(400, "请在用户中心操作")
			}
			e = commerceWithdraw(tx, actor, cmd.Key, cmd.Amount)
		default:
			if !admin {
				return problem(403, "管理员权限不足")
			}
			result, e = adminCommerceAction(tx, cmd)
			if cmd.Action == "restock" {
				return e
			}
		}
		if e != nil {
			return e
		}
		return audit(tx, actor, "commerce_"+cmd.Action, cmd.Account+"/"+cmd.ID)
	})
	return result, err
}

// Callers already authenticated the administrator and checked the feature
// scope. All admin channels share the business invariants and ledger.
func adminCommerceAction(tx *sql.Tx, cmd commerceCommand) (any, error) {
	var e error
	var result any
	// 上架必须核对管理员查看模板和落地时的目录版本。下架始终可用。
	if cmd.Action == "offer" || (cmd.Action == "listing" && cmd.Enabled) {
		if cmd.Revision == nil {
			return nil, problem(400, "上架套餐需要提交目录版本 revision")
		}
		cur, err := current(tx)
		if err != nil {
			return nil, err
		}
		if cur.Revision != *cmd.Revision {
			return nil, problem(409, "资源目录已更新，请刷新后重新核对模板和落地")
		}
	}
	switch cmd.Action {
	case "settings":
		if cmd.Settings.AffiliateBPS < 0 || cmd.Settings.AffiliateBPS > 10000 {
			return nil, problem(422, "邀请奖励比例无效")
		}
		e = persist.Save(tx, "commerce-config", cmd.Settings)
	case "adjust", "set_balance":
		e = adjustBalance(tx, cmd)
	case "account":
		_, e = tx.Exec("UPDATE commerce_accounts SET enabled=? WHERE id=?", cmd.Enabled, cmd.Account)
		if !cmd.Enabled && e == nil {
			_, e = tx.Exec("DELETE FROM commerce_sessions WHERE account=?", cmd.Account)
			if e == nil {
				e = bumpSecurity(tx, cmd.Account)
			}
		}
	case "offer":
		result, e = commerceOffer(tx, cmd.Plan)
	case "restock":
		result, e = restockPlan(tx, cmd)
		return result, e
	case "listing":
		_, e = tx.Exec("UPDATE commerce_plans SET enabled=? WHERE id=?", cmd.Enabled, cmd.ID)
	case "grant":
		if cmd.Enabled {
			_, e = tx.Exec("INSERT OR IGNORE INTO commerce_grants VALUES(?,?)", cmd.Account, cmd.ID)
		} else {
			_, e = tx.Exec("DELETE FROM commerce_grants WHERE account=? AND plan=?", cmd.Account, cmd.ID)
		}
	case "gift", "stop":
		result, e = commercePurchaseTx(tx, cmd.Account, commercePurchase{PlanVersion: cmd.PlanVersion, Plan: cmd.ID, Key: cmd.Key, Version: cmd.SubscriptionVersion}, cmd.Action)
	case "issue":
		result, e = commerceMakeCode(tx, cmd.Code)
	case "invalidate":
		_, e = tx.Exec("UPDATE commerce_codes SET expires=0 WHERE id=?", cmd.ID)
	case "settle":
		e = commerceSettleWithdrawal(tx, cmd.ID, cmd.Enabled)
	default:
		return nil, problem(400, "不支持的操作")
	}
	return result, e
}

// All projection columns are explicitly selected. Request values are only
// passed as parameters and cannot change the actor scope or projection.
func commerceRows(tx *sql.Tx, q string, a ...any) ([]map[string]any, error) {
	rows, e := tx.Query(q, a...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	cols, e := rows.Columns()
	if e != nil {
		return nil, e
	}
	result := []map[string]any{}
	vals, pointers := make([]any, len(cols)), make([]any, len(cols))
	for i := range vals {
		pointers[i] = &vals[i]
	}
	for rows.Next() {
		if e = rows.Scan(pointers...); e != nil {
			return nil, e
		}
		row := map[string]any{}
		for i, k := range cols {
			row[k] = vals[i]
		}
		result = append(result, row)
	}
	return result, rows.Err()
}
func commerceState(tx *sql.Tx, actor string) (map[string]any, error) {
	return commerceVisibleState(tx, actor, true)
}
func commerceVisibleState(tx *sql.Tx, actor string, ticketsEnabled bool) (map[string]any, error) {
	admin := actor == "admin"
	who := actor
	if admin {
		who = ""
	}
	cur, e := current(tx)
	if e != nil {
		return nil, e
	}
	settings, e := commerceConfig(tx)
	if e != nil {
		return nil, e
	}
	if !ticketsEnabled {
		settings.Tickets = false
	}
	commissionSettings, e := commissionTermsFor(tx)
	if e != nil {
		return nil, e
	}
	result := map[string]any{"statement_export": true, "commissions_enabled": true, "commission_mode": commissionSettings.Mode, "plan_edit": true, "voucher_preview": true, "settings": settings, "ticket_tools": ticketsEnabled, "history_enabled": true}
	// Keep internal resources out of the user's catalog even when a plan is public.
	plans, e := commerceRows(tx, `SELECT id,enabled,body FROM commerce_plans WHERE ?='' OR
  enabled=1 AND (id IN (SELECT plan FROM commerce_grants WHERE account=?) OR json_extract(CAST(body AS TEXT),'$.public')=1)
  OR id IN (SELECT plan FROM commerce_subscriptions WHERE account=?) ORDER BY rowid DESC`, who, who, who)
	if e != nil {
		return nil, e
	}
	now := time.Now().Unix()
	counts, e := countSeats(tx, now)
	if e != nil {
		return nil, e
	}
	store, e := loadStorefront(tx)
	if e != nil {
		return nil, e
	}
	result["store_closed"], result["metered_closed"] = store.Closed, store.MeteredClosed
	arrangeStore(plans, store.Plans, func(row map[string]any) string { return row["id"].(string) })
	listed := make(map[string]commercePlan, len(plans))
	visible := plans[:0]
	for _, row := range plans {
		var pl commercePlan
		if e = json.Unmarshal(row["body"].([]byte), &pl); e != nil {
			return nil, e
		}
		listed[row["id"].(string)] = pl
		if !admin {
			// Older ledgers may retain only a plan label. Keep the row ID
			// for historical lookups without manufacturing a sale contract.
			if pl.ID == "" || pl.ID != row["id"] {
				row["body"] = commercePlan{Name: pl.Name}
				row["valid"], row["purchase"] = false, planPermission{}
				visible = append(visible, row)
				continue
			}
			sid, until, _, err := readSubscription(tx, actor, pl.ID)
			if err != nil {
				return nil, err
			}
			perm, err := pl.permission(tx, actor, sid, until, now)
			if err != nil {
				return nil, err
			}
			if (store.Closed || pl.Sales != nil) && !perm.Show && sid == "" {
				continue
			}
			row["purchase"] = perm
			if until != 0 {
				pl, err = renewalProduct(tx, sid, pl)
				if err != nil {
					return nil, err
				}
			}
		}
		visible = append(visible, row)
		currentHash, err := commerceBinding(cur.Catalog, pl)
		row["valid"] = err == nil && identity.Matches(pl.Binding, currentHash)
		row["inventory"], e = pl.inventory(tx, counts[pl.ID], admin)
		if e != nil {
			return nil, e
		}
		pl.Binding = ""
		if !admin {
			if pl.Description != nil {
				row["description"], e = pl.Description.render()
				if e != nil {
					return nil, e
				}
				pl.Description = nil
			}
			pl.Destination = ""
			pl.Template = ""
			if pl.Self != nil {
				row["selfservice"], e = selfProductView(tx, pl, actor)
				if e != nil {
					return nil, e
				}
				pl.Self = nil
			}
		}
		row["body"] = pl
	}
	result["plans"] = visible
	if admin {
		result["accounts"], e = commerceRows(tx, "SELECT id,email,enabled,invite,sponsor,cents,created FROM commerce_accounts ORDER BY rowid DESC")
		if e != nil {
			return nil, e
		}
		for _, a := range result["accounts"].([]map[string]any) {
			a["balance_seq"], e = balanceSequence(tx, a["id"].(string))
			if e != nil {
				return nil, e
			}
		}
		result["codes"], e = commerceRows(tx, "SELECT id,kind,amount,remaining,expires,created FROM commerce_codes ORDER BY created DESC LIMIT 200")
		if e != nil {
			return nil, e
		}
		for _, code := range result["codes"].([]map[string]any) {
			if code["kind"] == "discount" {
				code["policy"], e = loadVoucher(tx, code["id"].(string))
				if e != nil {
					return nil, e
				}
			}
		}
		result["grants"], e = commerceRows(tx, "SELECT account,plan FROM commerce_grants")
	} else {
		result["accounts"], e = commerceRows(tx, `SELECT id,email,cents,invite,
   (SELECT count(*) FROM commerce_accounts WHERE sponsor=?) AS invitations,
   (SELECT IFNULL(SUM(delta),0) FROM commerce_ledger WHERE account=? AND kind IN ('commission','withdraw','release')) AS available_commission
    FROM commerce_accounts WHERE id=?`, actor, actor, actor)
		if e == nil {
			result["grants"], e = commerceRows(tx, "SELECT account,plan FROM commerce_grants WHERE account=?", actor)
		}
	}
	if e != nil {
		return nil, e
	}
	if e = showMeterBalances(tx, result["accounts"].([]map[string]any)); e != nil {
		return nil, e
	}
	for k, q := range map[string]string{
		"orders":      `SELECT id,account,plan,kind,charged,expires,created,state,v FROM commerce_orders LEFT JOIN kv ON k='commerce-term/' || id WHERE ?='' OR account=? ORDER BY commerce_orders.rowid DESC LIMIT 200`,
		"ledger":      `SELECT seq,account,kind,delta,balance,note,at FROM commerce_ledger WHERE ?='' OR account=? ORDER BY seq DESC LIMIT 200`,
		"withdrawals": `SELECT id,account,amount,state,created,updated FROM commerce_withdrawals WHERE ?='' OR account=? ORDER BY rowid DESC LIMIT 200`,
	} {
		result[k], e = commerceRows(tx, q, who, who)
		if e != nil {
			return nil, e
		}
	}
	for _, row := range result["orders"].([]map[string]any) {
		if b, ok := row["v"].([]byte); ok && len(b) > 0 {
			var term commerceTerm
			if e = json.Unmarshal(b, &term); e != nil {
				return nil, e
			}
			row["term"] = term
		}
		delete(row, "v")
		if e = showOrderGrant(tx, row, admin); e != nil {
			return nil, e
		}
	}
	if ticketsEnabled && (admin || settings.Tickets) {
		result["tickets"], e = commerceRows(tx, `SELECT id,account,subject,state,updated FROM commerce_tickets WHERE ?='' OR account=? ORDER BY updated DESC LIMIT 100`, who, who)
		if e != nil {
			return nil, e
		}
	}
	subs, e := commerceRows(tx, `SELECT account,plan,service,expires,v FROM commerce_subscriptions LEFT JOIN kv ON k='commerce-stamp/' || service WHERE ?='' OR account=? ORDER BY expires DESC`, who, who)
	if e != nil {
		return nil, e
	}
	type published struct {
		Owner  string
		Active bool
	}
	assignments := map[string]published{}
	endpoints := map[string][]string{}
	for _, s := range cur.Catalog.Services {
		assignments[s.ID] = published{s.Owner, !s.Disabled}
	}
	publishedRoutesForPortal, err := publishedRoutes(tx, cur)
	if err != nil {
		return nil, err
	}
	for _, r := range publishedRoutesForPortal {
		endpoints[r.ServiceID] = append(endpoints[r.ServiceID], r.Endpoint)
	}
	activeSubs := subs[:0]
	archives := map[string]string{}
	for _, sub := range subs {
		sid := sub["service"].(string)
		stamp, _ := sub["v"].([]byte)
		sub["version"] = subscriptionVersion(sid, sub["expires"].(int64), stamp)
		if sub["expires"].(int64) == 0 && isArchived(stamp) {
			k := sub["plan"].(string)
			if admin {
				k = sub["account"].(string) + "/" + k
			}
			archives[k] = sub["version"].(string)
			continue
		}
		if sub["expires"].(int64) > 0 {
			if p := listed[sub["plan"].(string)]; p.ID != "" && p.ID == sub["plan"] {
				sub["contract"], e = contractView(tx, sid, p)
				if e != nil {
					return nil, e
				}
			}
		}
		activeSubs = append(activeSubs, sub)
		if strings.HasPrefix(sid, "sg-") {
			sub["selfservice"] = true
		}
		delete(sub, "v")
		svc := assignments[sid]
		if !admin {
			delete(sub, "service")
		}
		if svc.Active && svc.Owner == "portal-"+sub["account"].(string) && sub["expires"].(int64) > now {
			sub["endpoints"] = endpoints[sid]
			var up, down uint64
			if e = tx.QueryRow(`SELECT IFNULL(SUM(rx),0),IFNULL(SUM(tx),0) FROM usage WHERE role='entry' AND service=? AND day>=date('now','start of month')`, sid).Scan(&up, &down); e != nil {
				return nil, e
			}
			sub["upload"] = up
			sub["download"] = down
		}
	}
	result["subscriptions"] = activeSubs
	if !admin && actor != "" {
		result["insights_enabled"] = true
	}
	result["archive_versions"] = archives
	if !admin {
		if e = customerNoticePortal(tx, actor, cur, result); e != nil {
			return nil, e
		}
	}
	return result, nil
}
