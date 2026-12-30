package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func guideSwitch(on bool) string {
	if on {
		return "开启"
	}
	return "关闭"
}

// All values come from typed user intent. Only the existing guide's
// one-use, session-bound confirmation can invoke a decision's apply closure.
func guideProduct(tx *sql.Tx, cur snapshot, step *guideStep, user chatAccount) (guideDecision, error) {
	var d guideDecision
	kind, v := step.Input.Kind, step.Input.Values
	bad := problem(422, "请核对所选资源和整数参数")
	switch kind {
	case "create-plan":
		days, e1 := strconv.Atoi(v[3])
		price, e2 := strconv.ParseInt(v[4], 10, 64)
		stock, e3 := strconv.Atoi(v[5])
		if e1 != nil || e2 != nil || e3 != nil {
			return d, bad
		}
		p := commercePlan{Name: v[0], Template: stringValue(v[1]), Destination: stringValue(v[2]), Days: days, Price: price, Stock: stock}
		if e := p.prepare(cur.Catalog); e != nil {
			return d, e
		}
		cmd := commerceCommand{Action: "offer", Key: step.Key, Plan: p, Revision: &cur.Revision}
		d.Text = fmt.Sprintf("创建并上架非公开套餐「%s」· 仅授权账户可购。模板 #%s，落地 #%s，每 %d 天 %d 分，库存 %d（0 不限），无额外限速或总量限制。目录 v%d。", p.Name, p.Template, p.Destination, p.Days, p.Price, p.Stock, cur.Revision)
		d.Proof = memberHash(cmd)
		d.apply = func() (guideReceipt, error) {
			result, e := adminCommerceAction(tx, cmd)
			if e != nil {
				return guideReceipt{}, e
			}
			created, ok := result.(commercePlan)
			if !ok || created.ID == "" {
				return guideReceipt{}, problem(409, "套餐创建回执异常")
			}
			return guideReceipt{Result: "已创建套餐 #" + created.ID}, audit(tx, assistantActor, "assistant_offer", created.ID+"/"+step.Key)
		}
	case "plan-price":
		id := stringValue(v[0])
		p, e := salePlan(tx, id)
		if e != nil {
			return d, e
		}
		price, e := strconv.ParseInt(v[1], 10, 64)
		if e != nil || price == p.Price {
			return d, bad
		}
		if len(p.Periods) > 0 || p.Sales != nil {
			return d, problem(409, "含附加周期或销售策略，请在套餐页面逐项核对")
		}
		p.Price = price
		in := planEdit{Plan: p, Mode: "future", Key: step.Key, Revision: cur.Revision}
		out, e := planEditPreview(tx, id, in, time.Now().UTC())
		if e != nil {
			return d, e
		}
		if out.Impact || out.Ports || out.Next.Binding != out.Current.Binding {
			return d, problem(409, "存在兑换码、自动续费或资源变更，请在套餐页面核对影响")
		}
		d.Text = fmt.Sprintf("套餐 %s #%s · 每 %d 天 %d → %d 分。只调整后续购买与续期价格，%d 条已有订阅不改资源和期限。", p.Name, id, p.Days, out.Current.Price, price, len(out.Items))
		d.Proof = memberHash(out)
		d.apply = func() (guideReceipt, error) {
			body, e := json.Marshal(out.Next)
			if e != nil {
				return guideReceipt{}, e
			}
			if _, e = tx.Exec("UPDATE commerce_plans SET body=? WHERE id=?", body, id); e != nil {
				return guideReceipt{}, e
			}
			if _, e = startPlanBatch(tx, identity.Hash("assistant/"+step.Key), out, in, time.Now().UTC()); e != nil {
				return guideReceipt{}, e
			}
			return guideReceipt{Result: "价格已更新"}, audit(tx, assistantActor, "assistant_plan_price", id+"/"+step.Key)
		}
	case "resource-grant", "resource-revoke":
		return guideResources(tx, cur, step, user)
	case "meter-grant", "meter-stop", "meter-policy":
		return guideMeter(tx, cur, step, user)
	default:
		return d, problem(403, "未知操作")
	}
	return d, nil
}

func guideMeter(tx *sql.Tx, cur snapshot, step *guideStep, user chatAccount) (guideDecision, error) {
	var d guideDecision
	grants, e := meteredLoad(tx)
	if e != nil {
		return d, e
	}
	stock, e := meteredInventory(tx, cur.Catalog, grants)
	if e != nil {
		return d, e
	}
	cmd := meteredCommand{Key: step.Key, Revision: cur.Revision}
	v := step.Input.Values
	var scope any
	switch step.Input.Kind {
	case "meter-policy":
		r := stock.resources[stringValue(v[0])]
		n, e1 := strconv.Atoi(v[1])
		limit, e2 := strconv.Atoi(v[2])
		double, e3 := guideBool(v[3])
		if r == nil || e1 != nil || e2 != nil || e3 != nil || min(n, limit) < 0 || max(n, limit) > spec.MaxServices || n > 0 && n < len(r.byAccount) {
			return d, problem(422, "请核对模板、在用人数、库存和单户上限")
		}
		for _, count := range r.byAccount {
			if limit > 0 && count > limit {
				return d, problem(409, "已有账户超出该上限")
			}
		}
		cmd.Action, cmd.Template, cmd.StockVersion = "inventory", r.Template, r.Version
		cmd.Stock, cmd.RuleLimit, cmd.Double = &n, &limit, &double
		scope = r
		d.Text = fmt.Sprintf("模板 #%s · 库存 %d → %d，单户规则上限 %d → %d，0 表示不限。双倍计量 %s → %s。当前使用 %d 席、预占 %d 席。仅影响后续授权，存量不追溯。", r.Template, r.Stock, n, r.RuleLimit, limit, guideSwitch(r.Double), guideSwitch(double), r.Used, r.Reserved)
	case "meter-grant":
		svc, ok := meteredService(cur.Catalog, stringValue(v[1]))
		price, e1 := strconv.ParseInt(v[2], 10, 64)
		multiple, e2 := strconv.ParseInt(v[3], 10, 64)
		cmd.Rate = meteredRate{PriceMilli: price, Unit: "GiB", Multiplier: multiple}
		if e1 != nil || e2 != nil || !ok || !cmd.Rate.valid() || !meteredEligible(cur.Catalog, svc) || !user.Enabled || user.Cents <= 0 {
			return d, problem(422, "请核对账户余额、线路、单价和倍率")
		}
		cfg, e := loadStorefront(tx)
		if e != nil {
			return d, e
		}
		if cfg.MeteredClosed {
			return d, problem(409, "按量计费已关闭")
		}
		r := stock.resources[svc.TemplateID]
		if r == nil {
			return d, problem(409, "计量资源不可用")
		}
		cmd.Action, cmd.Account, cmd.Service, cmd.StockVersion = "grant", user.ID, svc.ID, r.Version
		if e = r.checkGrant(cmd); e != nil {
			return d, e
		}
		for _, g := range grants {
			if g.Service == svc.ID && g.End == "" && g.State != "failed" {
				return d, problem(409, "线路已有计费授权")
			}
		}
		scope = []any{svc, r, cfg}
		d.Text = fmt.Sprintf("将线路 %s #%s 分配给账户 #%s 并启用，从余额按量扣费。模板 #%s，每 GiB %d 毫分，倍率 %d/1000，双倍计量 %s。变更监听可能中断连接。", svc.Name, svc.ID, user.ID, svc.TemplateID, price, multiple, guideSwitch(r.Double))
	case "meter-stop":
		i := slices.IndexFunc(grants, func(g *meteredGrant) bool {
			return g.ID == stringValue(v[1]) && g.Account == user.ID && g.End == "" && !g.Stop && g.State != "failed"
		})
		if i < 0 {
			return d, problem(409, "未找到该账户的有效按量授权")
		}
		g := grants[i]
		scope = g
		cmd.Action, cmd.ID = "stop", g.ID
		d.Text = fmt.Sprintf("停止账户 #%s 的按量授权 #%s · 线路 #%s。将提交停用请求，实际关停和最终费用以按量结算回执为准。", user.ID, g.ID, g.Service)
	default:
		return d, problem(403, "未知计量操作")
	}
	d.Proof = memberHash([]any{cmd, scope})
	d.apply = func() (guideReceipt, error) {
		id, e := meteredChange(tx, cmd)
		if e != nil {
			return guideReceipt{}, e
		}
		if cmd.Action == "grant" {
			updated, e := meteredLoad(tx)
			if e != nil {
				return guideReceipt{}, e
			}
			for _, g := range updated {
				if g.ID == id && g.Job != "" {
					return guideReceipt{Job: g.Job}, nil
				}
			}
			return guideReceipt{}, problem(409, "按量授权缺少下发回执")
		}
		if cmd.Action == "stop" {
			return guideReceipt{Result: "已登记停用，待结算"}, nil
		}
		return guideReceipt{Result: "按量策略已更新"}, nil
	}
	return d, nil
}

// The assistant issues a single fixed destination with an absolute expiry.
// It never carries private names into a customer's public option labels.
func guideResources(tx *sql.Tx, cur snapshot, step *guideStep, user chatAccount) (guideDecision, error) {
	var d guideDecision
	rec, e := selfLoad(tx, user.ID)
	if e != nil {
		return d, e
	}
	cmd := selfCommand{Account: user.ID, Version: rec.Version, Revision: cur.Revision, Key: step.Key, Action: "grant"}
	if step.Input.Kind == "resource-revoke" {
		cmd.Action = "revoke"
	}
	if _, _, e = cmd.check(tx, nil, true); e != nil {
		return d, e
	}
	if rec.Pending != nil {
		return d, problem(409, "资源变更处理中")
	}
	next := cur.Catalog
	next.Services = slices.Clone(cur.Catalog.Services)
	ids := []string{}
	for i, v := range next.Services {
		if !rec.owns(user.ID, v) || selfSourceID(v) != manualSelfSource {
			continue
		}
		ids = append(ids, v.ID)
		if cmd.Action == "revoke" {
			selfPause(&next.Services[i], "revoked", true)
			next.Services[i].Self.Proxy = ""
		}
	}
	policy, binding := rec.Grant, rec.Binding
	if cmd.Action == "grant" {
		if len(ids) > 0 {
			return d, problem(409, "有存量手动授权规则，请在自助资源页面核对每条规则再调整范围")
		}
		a := step.Input.Values
		first, e1 := strconv.Atoi(a[3])
		last, e2 := strconv.Atoi(a[4])
		limit, e3 := strconv.Atoi(a[5])
		if e1 != nil || e2 != nil || e3 != nil || limit < 1 || a[6] == "" {
			return d, problem(422, "请核对端口范围、正数规则上限和到期时间")
		}
		policy = selfGrant{Enabled: true, First: first, Last: last, Limit: limit, Templates: []selfOption{{stringValue(a[1]), "指定入口"}}, Destinations: []selfOption{{stringValue(a[2]), "指定落地"}}, ExpiresAt: a[6]}
		if e = policy.validate(cur.Catalog); e != nil {
			return d, e
		}
		if e = checkSelfNodes(tx, cur.Catalog, policy); e != nil {
			return d, e
		}
		binding = selfBinding(cur.Catalog, policy)
		cmd.Grant = &policy
		d.Text = fmt.Sprintf("账户 #%s · 替换手动授权（原有 %d 个模板、%d 个落地）。仅模板 #%s 和固定落地 #%s，手选端口 %d–%d，最多 %d 条，至 %s。无额外速率和流量限制，其他来源不变。", user.ID, len(rec.Grant.Templates), len(rec.Grant.Destinations), policy.Templates[0].ID, policy.Destinations[0].ID, first, last, limit, policy.ExpiresAt)
	} else {
		if !policy.Enabled {
			return d, problem(409, "手动授权已关闭")
		}
		policy.Enabled = false
		d.Text = fmt.Sprintf("收回账户 #%s 的手动授权，停用 %d 条相关规则，连接可能中断。套餐及按量来源不变。%s", user.ID, len(ids), strings.Join(ids, "、"))
	}
	d.Proof = memberHash([]any{cmd, rec, ids, policy, binding})
	d.apply = func() (guideReceipt, error) {
		if e := updateSelfDeadline(tx, user.ID, rec, policy); e != nil {
			return guideReceipt{}, e
		}
		if !reflect.DeepEqual(cur.Catalog.Services, next.Services) {
			rec.Pending = &selfGrantTransition{Grant: policy, Binding: binding}
			if _, e := selfDeploy(tx, "selfservice:admin:"+user.ID, cmd, cur, rec, next, "", true); e != nil {
				return guideReceipt{}, e
			}
			saved, e := selfLoad(tx, user.ID)
			if e != nil {
				return guideReceipt{}, e
			}
			if saved.Job == "" {
				return guideReceipt{}, problem(409, "缺少停用回执")
			}
			return guideReceipt{Job: saved.Job}, nil
		}
		rec.Grant, rec.Binding = policy, binding
		rec.Version++
		if e := persist.Save(tx, "selfservice/"+user.ID, rec); e != nil {
			return guideReceipt{}, e
		}
		return guideReceipt{Result: "手动授权已更新"}, audit(tx, assistantActor, "assistant_resource_"+cmd.Action, user.ID+"/"+step.Key)
	}
	return d, nil
}
