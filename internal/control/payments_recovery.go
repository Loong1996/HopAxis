package control

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/payments"
)

func (s *Server) expirePayments(now int64) error {
	return s.db.Update(func(tx *sql.Tx) error {
		// Advance across long-lived reservations, including never-close plans.
		rt := &s.payRuntime
		rt.mu.Lock()
		after := rt.expiryCursor
		rt.mu.Unlock()
		rows, e := tx.Query("SELECT rowid,id FROM pay_orders WHERE rowid>? AND state IN ('pending','creating') AND created<=? ORDER BY rowid LIMIT 128", after, now-60)
		if e != nil {
			return e
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id string
			if e = rows.Scan(&after, &id); e != nil {
				return e
			}
			ids = append(ids, id)
		}
		if e = rows.Err(); e != nil {
			return e
		}
		for _, id := range ids {
			row, d, e := readPayment(tx, id)
			if e != nil {
				return e
			}
			if d.CheckingUntil > now || !d.due(row.Created, now) && !(row.State == "creating" && now-row.Created >= 1800) {
				continue
			}
			if e = cancelLocal(tx, row, &d, "expired", "system"); e != nil {
				return e
			}
		}
		if len(ids) < 128 {
			after = 0
		}
		rt.mu.Lock()
		rt.expiryCursor = after
		rt.mu.Unlock()
		return nil
	})
}

func (p *paymentServer) recoveryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v2/pay/orders/{id}/check", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Account string `json:"account"`
		}
		if err := portalJSON(w, r, &in); err != nil {
			write(w, nil, err)
			return
		}
		user, err := commercePrincipal(p.db, r)
		if err != nil || user == "" || in.Account != user {
			write(w, nil, problem(401, "登录状态已变化"))
			return
		}
		if !p.portalAuth.allow("pay-owner-check/"+user, 10, time.Minute) {
			write(w, nil, problem(429, "查单过于频繁"))
			return
		}
		write(w, nil, p.inquireAs(r.Context(), r.PathValue("id"), true, user))
	})
	p.adminRoute(mux, "POST /payments/orders/{id}/check", func(r *http.Request) (any, error) {
		var empty *struct{}
		if e := decode(r, &empty); e != nil || empty == nil {
			return nil, problem(400, "只接受空请求对象")
		}
		if !p.portalAuth.allow("pay-check/"+sshSession(r), 30, time.Minute) {
			return nil, problem(429, "重查请求过多，请稍后重试")
		}
		return nil, p.inquire(r.Context(), r.PathValue("id"), true)
	})
	p.adminRoute(mux, "POST /payments/orders/{id}/retry", p.retryDelivery)
	p.adminRoute(mux, "POST /payments/archive/preview", p.archivePreview)
	p.adminRoute(mux, "POST /payments/archive/apply", p.archiveApply)
}

func (rt *paymentRuntime) begin(id string) bool {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.checking == nil {
		rt.checking = map[string]bool{}
	}
	if rt.checking[id] || len(rt.checking) >= 4 {
		return false
	}
	rt.checking[id] = true
	return true
}
func (rt *paymentRuntime) finish(id string) {
	rt.mu.Lock()
	delete(rt.checking, id)
	rt.mu.Unlock()
}

func inRecoveryWindow(created, now int64) bool {
	return created > 0 && created <= now && now-created < int64(paymentRecoveryWindow.Seconds())
}

// A database lease survives restarts. All network access happens outside of
// locks and SQL transactions. Both notifications and verified lookups use
// settle, which revalidates the merchant, transaction and frozen amount.
func (p *paymentServer) inquire(ctx context.Context, id string, manual bool) error {
	return p.inquireAs(ctx, id, manual, "")
}
func (p *paymentServer) inquireAs(ctx context.Context, id string, manual bool, owner string) error {
	rt := &p.payRuntime
	if !rt.begin(id) {
		return problem(429, "查单正在进行，请稍后刷新")
	}
	defer rt.finish(id)
	now := time.Now().Unix()
	var gateway payments.Gateway
	var order payments.Order
	var claimed int64
	err := p.db.Update(func(tx *sql.Tx) error {
		row, d, e := readPayment(tx, id)
		if e != nil {
			return e
		}
		if owner != "" && (row.Account != owner || d.Archived) {
			return sql.ErrNoRows
		}
		if row.Settled != 0 {
			return nil
		}
		if !queryableChannel(row.Provider) || row.State == "creating" || row.State == "historical" || !inRecoveryWindow(row.Created, now) {
			return problem(409, "查单仅适用于支持该接口且仍在 7 日恢复期内的订单")
		}
		if d.CheckingUntil > now || d.LastProbe != 0 && now-d.LastProbe < 30 {
			return problem(429, "本单查单间隔至少为 30 秒")
		}
		if !manual {
			cfg, e := paymentConfig(tx)
			if e != nil {
				return e
			}
			if !cfg.Terms[row.Merchant].Recovery || d.Next > now {
				return nil
			}
		}
		g, ok := p.providers()[row.Provider]
		if !ok || !paymentCanQuery(g) || g.Identity() != row.Merchant || g.Live != row.Live || d.Merchant != "" && d.Merchant != row.Merchant {
			return problem(409, "原商户或通道身份不匹配，未发送请求")
		}
		ref := row.Reference
		if ref == "" && (row.Provider == "alipay" || row.Provider == "wechat" || row.Provider == "epay") {
			ref = row.ID
		}
		if ref == "" {
			return problem(409, "收银台引用未知，请联系原商户核对")
		}
		gateway = g
		order = payments.Order{ID: row.ID, Cents: d.Price.Minor, Currency: d.Price.Currency, Scene: d.Price.Scene, Reference: ref}
		d.LastProbe, d.CheckingUntil, d.ProbeState = now, now+60, "checking"
		d.Checks++
		d.Next = now + min(3600, int64(60)<<min(d.Checks-1, 6))
		claimed = d.CheckingUntil
		if e = savePaymentDetail(tx, id, &d); e != nil {
			return e
		}
		if manual {
			actor := "admin"
			if owner != "" {
				actor = "portal:" + owner
			}
			return audit(tx, actor, "payment_inquiry", id)
		}
		return nil
	})
	if err != nil || order.ID == "" {
		return err
	}
	bounded, cancel := context.WithTimeout(ctx, 24*time.Second)
	receipt, inquiry := gateway.Query(bounded, order)
	cancel()
	if inquiry == nil {
		inquiry = p.settle(gateway, receipt)
	}
	if inquiry == nil {
		return nil
	}
	settled := false
	err = p.db.Update(func(tx *sql.Tx) error {
		row, d, e := readPayment(tx, id)
		if e != nil {
			return e
		}
		settled = row.Settled > 0
		if settled || d.CheckingUntil != claimed {
			return nil
		}
		d.CheckingUntil = 0
		switch {
		case errors.Is(inquiry, payments.ErrPending):
			d.ProbeState = "unpaid"
		case errors.Is(inquiry, payments.ErrInvalid):
			d.ProbeState = "mismatch"
		default:
			d.ProbeState = "unavailable"
		}
		return savePaymentDetail(tx, id, &d)
	})
	if err != nil || settled || errors.Is(inquiry, payments.ErrPending) {
		return err
	}
	p.alert(gateway, "查单核验失败", id)
	return problem(502, "查单未通过核验，已保留本地订单，未重复发放")
}

func (p *paymentServer) checkDue(ctx context.Context, after int64, now int64) (int64, error) {
	cfg, e := paymentConfig(p.db)
	if e != nil {
		return after, e
	}
	enabled := false
	for _, v := range cfg.Terms {
		if v.Recovery {
			enabled = true
			break
		}
	}
	if !enabled {
		return 0, nil
	}
	rows, e := p.db.Query("SELECT rowid,id FROM pay_orders WHERE rowid>? AND created>=? AND state IN ('pending','cancelled','expired','error','creating') ORDER BY rowid LIMIT 64", after, now-int64(paymentRecoveryWindow.Seconds())+1)
	if e != nil {
		return after, e
	}
	defer rows.Close()
	type cursor struct {
		marker int64
		id     string
	}
	var pending []cursor
	for rows.Next() {
		var v cursor
		if e = rows.Scan(&v.marker, &v.id); e != nil {
			return after, e
		}
		pending = append(pending, v)
	}
	if e = rows.Err(); e != nil {
		return after, e
	}
	for _, v := range pending {
		if ctx.Err() != nil {
			return after, ctx.Err()
		}
		_ = p.inquire(ctx, v.id, false)
		after = v.marker
	}
	if len(pending) < 64 {
		after = 0
	}
	return after, nil
}

func runPaymentRecovery(ctx context.Context, s *Server) {
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	var cursor int64
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			s.payRuntime.mu.Lock()
			p := s.payRuntime.server
			s.payRuntime.mu.Unlock()
			if p != nil {
				cursor, _ = p.checkDue(ctx, cursor, now.Unix())
			}
		}
	}
}
