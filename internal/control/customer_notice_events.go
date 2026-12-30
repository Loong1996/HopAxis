package control

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func customerNoticeMoney(cents int64) string { return fmt.Sprintf("¥%d.%02d", cents/100, cents%100) }

// commerceRenewDue uses one permanent order key per account, plan and
// original expiry. A pending order already reserved the price, and a failed
// order cannot retry this term. The portal's last 200 orders may omit either.
func customerRenewalOrdered(tx *sql.Tx, choice renewalChoice) (bool, error) {
	key := (renewalQuote{Expires: choice.Expires}).digest(choice.Plan)
	ref := identity.Hash("renew/" + choice.User + "/" + key)
	order, _, err := commerceLookupOrder(tx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return order.Kind == "renew" && order.Account == choice.User && order.Plan == choice.Plan && order.Service == choice.Service, nil
}

// Keep condition keys separate from the bounded history. Evicting an item
// or marking it read must never re-arm a still active warning.
type customerNoticeBatch struct {
	now              time.Time
	previous, active map[string]bool
	added            []customerNotice
	keys             []string
}

func (batch *customerNoticeBatch) emit(key, kind, title, detail string) {
	if !batch.previous[key] && !batch.active[key] && len(batch.added) < customerNoticeLimit {
		batch.keys = append(batch.keys, key)
		batch.added = append(batch.added, customerNotice{ID: identity.Random(), At: batch.now.Unix(), Kind: kind, Title: title, Detail: detail})
	}
	batch.active[key] = true
}

func (b *customerInbox) observe(tx *sql.Tx, user string, cur snapshot, state map[string]any, now time.Time) (bool, error) {
	accounts, _ := state["accounts"].([]map[string]any)
	if !b.Settings.Enabled || user == "" || user == "admin" || len(accounts) != 1 || accounts[0]["id"] != user {
		return false, nil
	}
	cents, ok := accounts[0]["cents"].(int64)
	if !ok {
		return false, nil
	}
	p := b.Settings
	batch := customerNoticeBatch{now: now, previous: b.Active, active: map[string]bool{}}
	if cents < p.Balance {
		batch.emit("balance", "balance", "账户余额不足", fmt.Sprintf("当前余额 %s，低于设定的 %s。", customerNoticeMoney(cents), customerNoticeMoney(p.Balance)))
	}
	plans := map[string]commercePlan{}
	rows, _ := state["plans"].([]map[string]any)
	for _, r := range rows {
		if plan, ok := r["body"].(commercePlan); ok {
			plans[plan.ID] = plan
		}
	}
	subs, _ := state["subscriptions"].([]map[string]any)
	var book *renewalBook
	for _, r := range subs {
		if r["account"] != user {
			continue
		}
		id, _ := r["plan"].(string)
		until, _ := r["expires"].(int64)
		if until <= 0 || until > now.AddDate(0, 0, p.Days).Unix() {
			continue
		}
		plan := plans[id]
		key := fmt.Sprintf("%s/%d", id, until)
		detail := plan.Name + " · " + time.Unix(until, 0).UTC().Format("2006-01-02 15:04 UTC")
		if until <= now.Unix() {
			if until >= b.Since {
				batch.emit("expired/"+key, "expiry", "套餐已到期", detail)
			}
			continue
		}
		title := "套餐即将到期"
		if until <= now.Add(24*time.Hour).Unix() {
			title = "套餐将在 24 小时内到期"
		}
		batch.emit(title+"/"+key, "expiry", title, detail)
		if book == nil {
			value, err := loadRenewalBook(tx)
			if err != nil {
				return false, err
			}
			book = &value
		}
		choice := book.Choices[user+"/"+id]
		if book.Plans[id].Auto && choice.User == user && choice.Plan == id && choice.Expires == until && choice.Price > cents {
			ordered, err := customerRenewalOrdered(tx, choice)
			if err != nil {
				return false, err
			}
			if !ordered {
				batch.emit("funds/"+key, "balance", "自动续费余额不足", plan.Name+" · 续费需要 "+customerNoticeMoney(choice.Price)+"，请在到期前补足余额。")
			}
		}
	}
	orders, _ := state["orders"].([]map[string]any)
	for _, r := range orders {
		created, _ := r["created"].(int64)
		if r["account"] != user || created < b.Since || r["state"] != "completed" && r["state"] != "failed" {
			continue
		}
		id, _ := r["id"].(string)
		plan, _ := r["plan"].(string)
		kind, _ := r["kind"].(string)
		action := map[string]string{"purchase": "套餐购买或续费", "gift": "赠送套餐", "pack": "流量加量", "checkin": "签到赠流量", "renew": "自动续费", "stop": "套餐停用"}[kind]
		if action == "" {
			continue
		}
		title := action + "成功"
		if r["state"] == "failed" {
			title = action + "失败，已回退"
		}
		name := plans[plan].Name
		if name == "" {
			name = "历史套餐"
		}
		batch.emit("order/"+id, "order", title, name+" · 订单 "+id[:min(12, len(id))])
	}
	tickets, _ := state["tickets"].([]map[string]any)
	for _, r := range tickets {
		at, _ := r["updated"].(int64)
		if r["account"] == user && at >= b.Since {
			id, _ := r["id"].(string)
			state, _ := r["state"].(string)
			title := map[string]string{"answered": "工单收到回复", "processing": "工单处理中", "resolved": "工单已解决"}[state]
			if title == "" || id == "" {
				continue
			}
			if state == "answered" {
				state = "reply"
			}
			batch.emit(fmt.Sprintf("%s/%s/%d", state, id, at), "ticket", title, "工单 "+id[:min(12, len(id))]+" · 请前往工单查看。")
		}
	}
	changed := !maps.Equal(batch.active, b.Active)
	b.Active = batch.active
	if b.Checked == 0 || now.Unix()-b.Checked >= 300 {
		batch.previous = b.Traffic
		batch.active = map[string]bool{}
		if err := batch.traffic(tx, user, cur, subs, plans, p.Percent); err != nil {
			return false, err
		}
		b.Traffic = batch.active
		b.Checked = now.Unix()
		changed = true
	}
	if len(batch.added) > 0 {
		b.Items = append(batch.added, b.Items...)
		b.Items = b.Items[:min(customerNoticeLimit, len(b.Items))]
	}
	return changed, nil
}

func (batch *customerNoticeBatch) entryQuota(tx *sql.Tx, user string, cur snapshot, subs []map[string]any, plans map[string]commercePlan, percent int) error {
	// Use the per-entry quota the Node actually enforces, including packs,
	// reset periods, direction and multiplier. Monthly totals cannot replace it.
	owned := map[string]spec.Service{}
	for _, s := range cur.Catalog.Services {
		if s.Owner == "portal-"+user && !s.Disabled && s.Limits != nil && s.Limits.QuotaBytes > 0 {
			owned[s.ID] = s
		}
	}
	entries := map[string][]string{}
	for _, r := range cur.Plan.Routes {
		if _, ok := owned[r.ServiceID]; ok {
			entries[r.ServiceID] = append(entries[r.ServiceID], r.Entry)
		}
	}
	reports := map[string]map[string]spec.LimitUsage{}
	for _, r := range subs {
		id, _ := r["plan"].(string)
		expiry, _ := r["expires"].(int64)
		if r["account"] != user || expiry <= batch.now.Unix() || plans[id].Limits.QuotaBytes == 0 {
			continue
		}
		var sid string
		var until int64
		if err := tx.QueryRow("SELECT service,expires FROM commerce_subscriptions WHERE account=? AND plan=?", user, id).Scan(&sid, &until); err != nil {
			return err
		}
		svc, ok := owned[sid]
		if !ok || until != expiry || svc.Limits.ExpiresAt != renewalExpiry(until) {
			continue
		}
		limit := svc.Limits.QuotaBytes
		for _, entry := range entries[sid] {
			if _, ok := reports[entry]; !ok {
				st, err := status(tx, entry)
				if err != nil {
					return err
				}
				reports[entry] = map[string]spec.LimitUsage{}
				if st.Online && !st.Diverged && st.Limits != nil {
					for _, l := range st.Limits.Entries {
						reports[entry][l.ServiceID] = l
					}
				}
			}
			l, ok := reports[entry][sid]
			if !ok {
				continue
			}
			key := fmt.Sprintf("%s/%d/%s", id, expiry, l.NextReset)
			name := plans[id].Name
			switch {
			case l.Paused == "storage":
				batch.emit("storage/"+key, "quota", "入口额度记录异常", name+" · 有入口暂停，请联系管理员。")
			case l.Paused == "quota" || l.UsedBytes >= limit:
				batch.emit("full/"+key, "quota", "入口流量额度已用尽", name+" · 至少一个入口已达到额度。")
			case l.UsedBytes >= (limit*uint64(percent)+99)/100:
				batch.emit("quota/"+key, "quota", "入口流量即将用尽", fmt.Sprintf("%s · 至少一个入口已用 %d%%。", name, l.UsedBytes*100/limit))
			}
		}
	}
	return nil
}

func (batch *customerNoticeBatch) traffic(tx *sql.Tx, user string, cur snapshot, subs []map[string]any, plans map[string]commercePlan, percent int) error {
	if err := batch.entryQuota(tx, user, cur, subs, plans, percent); err != nil {
		return err
	}
	grants, err := meteredLoad(tx)
	if err != nil {
		return err
	}
	for _, g := range grants {
		if g == nil || g.Account != user {
			continue
		}
		if g.Due > 0 {
			batch.emit("due/"+g.ID, "metered", "按量账单待扣款", g.Name+" · 待扣 "+customerNoticeMoney(g.Due)+"，请补足余额。")
		}
		label := map[string]string{"review": "按量计费待核对", "paused": "按量线路已暂停", "failed": "按量开通已回退"}[g.State]
		if label != "" {
			batch.emit(g.State+"/"+g.ID, "metered", label, g.Name+" · 请查看按量账单。")
		}
		orders, err := meteredOrders(tx, g.ID)
		if err != nil {
			return err
		}
		for offset := range 7 {
			day := batch.now.AddDate(0, 0, -offset).Format(time.DateOnly)
			if orders[day].Gap {
				batch.emit("gap/"+g.ID+"/"+day, "metered", "按量计量存在缺口", g.Name+" · "+day+" UTC，请查看按量账单。")
			}
		}
	}
	return nil
}
