package control

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type archiveRequest struct {
	IDs     []string `json:"ids"`
	Restore bool     `json:"restore"`
}
type archiveItem struct {
	ID       string `json:"id"`
	State    string `json:"state"`
	Revision int64  `json:"revision"`
	Amount   int64  `json:"cents"`
	Live     bool   `json:"live"`
	Releases bool   `json:"releases_reservation"`
	Plan     string `json:"plan,omitempty"`
	Coupon   bool   `json:"coupon"`
}

func (in *archiveRequest) normalize() error {
	if len(in.IDs) < 1 || len(in.IDs) > 500 {
		return problem(400, "请明确选择 1–500 个订单")
	}
	slices.Sort(in.IDs)
	for i, id := range in.IDs {
		if !commerceKey.MatchString(id) || i > 0 && in.IDs[i-1] == id {
			return problem(400, "订单号无效或重复")
		}
	}
	return nil
}
func archiveItems(tx *sql.Tx, in archiveRequest) ([]archiveItem, error) {
	items := make([]archiveItem, 0, len(in.IDs))
	for _, id := range in.IDs {
		row, d, e := readPayment(tx, id)
		if e != nil {
			return nil, e
		}
		if d.CheckingUntil > time.Now().Unix() || d.Archived != in.Restore {
			return nil, problem(409, "订单正在查验或已变更，请刷新")
		}
		if !in.Restore {
			if row.State == "creating" || d.Delivery == "paid" || d.Delivery == "deploying" ||
				row.Live && (row.Settled != 0 || row.Transaction != "" || row.State == "paid") ||
				!slices.Contains([]string{"pending", "expired", "error", "cancelled", "sandbox"}, row.State) {
				return nil, problem(409, "真实已收款、正在创建或发放中的订单受保护")
			}
		}
		item := archiveItem{ID: id, State: row.State, Revision: d.Revision, Amount: row.Cents, Live: row.Live}
		if b := d.Business; b != nil {
			item.Plan = b.Plan.Name
			item.Releases = !in.Restore && row.State == "pending"
			item.Coupon = item.Releases && b.CouponHash != ""
		}
		items = append(items, item)
	}
	return items, nil
}
func (p *paymentServer) archivePreview(r *http.Request) (any, error) {
	var in archiveRequest
	if e := decode(r, &in); e != nil {
		return nil, e
	}
	if e := in.normalize(); e != nil {
		return nil, e
	}
	var items []archiveItem
	e := p.db.Update(func(tx *sql.Tx) error {
		var e error
		items, e = archiveItems(tx, in)
		return e
	})
	if e != nil {
		return nil, e
	}
	token := identity.Random()
	proof := portalProof{Purpose: "archive", Expires: time.Now().Unix() + 180, Browser: sshSession(r), Digest: paymentFingerprint([]any{in, items})}
	if err := p.portalAuth.issue("archive/"+identity.Hash(token), proof); err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "token": token, "expires": proof.Expires}, nil
}

type archiveApplyRequest struct {
	archiveRequest
	Token   string `json:"token"`
	Confirm bool   `json:"confirm"`
}

func (p *paymentServer) archiveApply(r *http.Request) (any, error) {
	var in archiveApplyRequest
	if e := decode(r, &in); e != nil {
		return nil, e
	}
	if !in.Confirm || !commerceKey.MatchString(in.Token) {
		return nil, problem(400, "请核对归档影响并确认")
	}
	if e := in.normalize(); e != nil {
		return nil, e
	}
	id := identity.Hash(in.Token)
	f, ok := p.portalAuth.lookup("archive/"+id, false)
	if !ok || !identity.Matches(f.Browser, sshSession(r)) {
		return nil, problem(409, "归档预览已失效，请重新核对")
	}
	e := p.db.Update(func(tx *sql.Tx) error {
		key := "payment/archive/" + id
		var prior string
		if err := persist.Load(tx, key, &prior); err == nil {
			if prior != paymentFingerprint(in.archiveRequest) {
				return problem(409, "原归档请求内容不一致")
			}
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		items, e := archiveItems(tx, in.archiveRequest)
		if e != nil {
			return e
		}
		if !identity.Matches(f.Digest, paymentFingerprint([]any{in.archiveRequest, items})) {
			return problem(409, "订单在预览后发生变化，未做归档")
		}
		event := "payment_archive"
		if in.Restore {
			event = "payment_restore"
		}
		for _, item := range items {
			row, d, e := readPayment(tx, item.ID)
			if e != nil {
				return e
			}
			if !in.Restore && row.State == "pending" {
				if e = cancelLocal(tx, row, &d, "cancelled", "admin"); e != nil {
					return e
				}
			}
			d.Archived = !in.Restore
			if e = savePaymentDetail(tx, item.ID, &d); e != nil {
				return e
			}
			if e = audit(tx, "admin", event, item.ID); e != nil {
				return e
			}
		}
		return persist.Save(tx, key, paymentFingerprint(in.archiveRequest))
	})
	return map[string]int{"count": len(in.IDs)}, e
}

func (p *paymentServer) retryDelivery(r *http.Request) (any, error) {
	var in struct {
		Revision int64  `json:"revision"`
		Reason   string `json:"reason"`
		Confirm  bool   `json:"confirm"`
		Key      string `json:"key"`
	}
	if e := decode(r, &in); e != nil {
		return nil, e
	}
	if !commerceKey.MatchString(in.Key) || !in.Confirm || !commerceText(in.Reason, 160) || strings.ContainsAny(in.Reason, "\r\n") {
		return nil, problem(400, "请核对收款和订阅后明确确认，并填写处理原因")
	}
	id := r.PathValue("id")
	err := p.db.Update(func(tx *sql.Tx) error {
		row, d, e := readPayment(tx, id)
		if e != nil {
			return e
		}
		approval := paymentFingerprint(in)
		if d.ManualApproval == approval {
			return nil
		}
		if row.State != "paid" || !row.Live || row.Transaction == "" || d.Delivery != "manual" || d.Business == nil || d.Archived || d.Revision != in.Revision {
			return problem(409, "订单已更新或不适合重新发放")
		}
		d.ManualApproval, d.Delivery, d.Failure = approval, "paid", ""
		if e = savePaymentDetail(tx, id, &d); e != nil {
			return e
		}
		if e = enqueuePaid(tx, id); e != nil {
			return e
		}
		return audit(tx, "admin", "payment_delivery_retry", id+"/"+in.Reason)
	})
	if err == nil {
		_ = p.deliverPaidBatch()
	}
	return nil, err
}
