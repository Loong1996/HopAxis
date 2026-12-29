package control

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"mime"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func init() {
	register(module{App: "commerce", Routes: (*Server).portalLedgerRoutes})
}

// Use the JSON body for private filters and cursors. This read never triggers
// settlement, changes a balance or holds the database while writing to HTTP.
func (s *Server) portalLedgerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v2/portal/ledger", func(w http.ResponseWriter, r *http.Request) {
		if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind != "application/json" {
			write(w, nil, problem(415, "需发送 application/json"))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		var q portalLedgerRequest
		if err := decode(r, &q); err != nil {
			write(w, nil, err)
			return
		}
		var page portalLedgerPage
		err := s.db.Update(func(tx *sql.Tx) error {
			owner, err := commercePrincipal(tx, r)
			if err != nil {
				return err
			}
			if owner != q.Account {
				return problem(401, "登录状态已变更，请重新登录。")
			}
			cookie, err := r.Cookie(commerceCookie)
			if err != nil {
				return problem(401, "请先登录用户中心")
			}
			page.Account = owner
			page.Type = q.Type
			// This non-credential tag also protects a new search from a silent
			// cookie replacement while the same account's tab is still open.
			page.Session = identity.Hash("portal-ledger/session/" + cookie.Value)
			if (q.Session != "" || q.Cursor != "" || q.Export) && !identity.Matches(q.Session, page.Session) {
				return problem(401, "登录状态已变更，请重新登录。")
			}
			return page.load(tx, q, cookie.Value)
		})
		write(w, page, err)
	})
}

type portalLedgerFilter struct {
	Account string `json:"account"`
	Type    string `json:"type"`
	From    string `json:"from"`
	To      string `json:"to"`
	Min     *int64 `json:"min_cents"`
	Max     *int64 `json:"max_cents"`
	State   string `json:"state"`
}

type portalLedgerRequest struct {
	portalLedgerFilter
	Session string `json:"session"`
	Cursor  string `json:"cursor"`
	Export  bool   `json:"export"`
}

type portalLedgerSummary struct {
	Count     int64 `json:"count"`
	Income    int64 `json:"income_cents,string"`
	Expense   int64 `json:"expense_cents,string"`
	Completed int64 `json:"completed_cents,string"`
	Pending   int64 `json:"pending_cents,string"`
}

type portalLedgerPage struct {
	Account string               `json:"account"`
	Session string               `json:"session"`
	Type    string               `json:"type"`
	Export  bool                 `json:"export"`
	Summary *portalLedgerSummary `json:"summary,omitempty"`
	First   string               `json:"first,omitempty"`
	Next    string               `json:"next"`
	Items   []portalLedgerItem   `json:"items"`
}

// Only list views receive the fields in portalLedgerDetail. Keep free text,
// account and infrastructure identifiers out of the export projection.
type portalLedgerItem struct {
	*portalLedgerDetail
	Kind        string        `json:"kind"`
	At          int64         `json:"at"`
	Cents       int64         `json:"cents"`
	Balance     *int64        `json:"balance,omitempty"`
	State       string        `json:"state,omitempty"`
	Expires     int64         `json:"expires,omitempty"`
	OrderSuffix string        `json:"order_suffix,omitempty"`
	Term        *commerceTerm `json:"term,omitempty"`
}

type portalLedgerDetail struct {
	Account string `json:"account"`
	ID      string `json:"id,omitempty"`
	Plan    string `json:"plan,omitempty"`
	Note    string `json:"note,omitempty"`
}

func (f portalLedgerFilter) args(owner string) ([]any, error) {
	start, end := int64(0), time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	for i, value := range []string{f.From, f.To} {
		if value == "" {
			continue
		}
		day, err := time.Parse(time.DateOnly, value)
		if err != nil || day.Year() < 1970 {
			return nil, problem(400, "请填写有效的 UTC 日期")
		}
		if i == 0 {
			start = day.Unix()
		} else {
			end = day.AddDate(0, 0, 1).Unix()
		}
	}
	low, high := int64(0), commerceMaxCents
	if f.Min != nil {
		low = *f.Min
	}
	if f.Max != nil {
		high = *f.Max
	}
	if start >= end || low < 0 || high > commerceMaxCents || low > high {
		return nil, problem(400, "请核对日期和金额范围")
	}
	args := []any{owner, start, end, low, high}
	switch f.Type {
	case "orders":
		switch f.State {
		case "", "pending", "completed", "failed":
			return append(args, f.State, f.State), nil
		}
	case "ledger":
		switch f.State {
		case "":
			return append(args, -commerceMaxCents, commerceMaxCents), nil
		case "in":
			return append(args, 1, commerceMaxCents), nil
		case "out":
			return append(args, -commerceMaxCents, -1), nil
		case "zero":
			return append(args, 0, 0), nil
		}
	}
	return nil, problem(400, "请选择有效的记录类型和状态")
}

// Hide global sequence numbers. Authenticate the account and exact filters
// as associated data, using a key scoped to this HttpOnly login cookie.
type portalLedgerPosition struct {
	High    int64 // greatest matching sequence at the initial read
	At      int64 // inclusive first row of this page
	Pending int64 // only pending orders can transition to another state
}

func (p *portalLedgerPage) load(tx *sql.Tx, q portalLedgerRequest, cookie string) error {
	args, err := q.args(p.Account)
	if err != nil {
		return err
	}
	key := sha256.Sum256([]byte("portal-ledger/cursor/v1/" + cookie))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return err
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return err
	}
	filter, err := json.Marshal(q.portalLedgerFilter)
	if err != nil {
		return err
	}
	var pos portalLedgerPosition
	seal := func() string {
		body, _ := json.Marshal(pos)
		return base64.RawURLEncoding.EncodeToString(box.Seal(nil, nil, body, filter))
	}
	orders := q.Type == "orders"
	if q.Cursor == "" {
		if q.Export {
			return problem(400, "请先查询账单再导出")
		}
		s := &portalLedgerSummary{}
		p.Summary = s
		if orders {
			err = tx.QueryRow(portalLedgerOrderTotals, args...).Scan(&s.Count, &pos.High, &s.Completed, &s.Pending)
		} else {
			err = tx.QueryRow(portalLedgerMovementTotals, args...).Scan(&s.Count, &pos.High, &s.Income, &s.Expense)
		}
		if err != nil {
			return err
		}
		pos.At = pos.High
	} else {
		raw, decodeErr := base64.RawURLEncoding.Strict().DecodeString(q.Cursor)
		body, openErr := box.Open(nil, nil, raw, filter)
		if decodeErr != nil || openErr != nil || json.Unmarshal(body, &pos) != nil {
			return problem(400, "翻页位置或筛选条件已失效，请重新查询")
		}
	}
	if orders {
		// Below High, pending can only decrease. Check that small indexed
		// set instead of recomputing the entire summary for every batch.
		var pending int64
		err = tx.QueryRow(`SELECT COUNT(*) FROM commerce_orders WHERE account=? AND state='pending' AND rowid<=?`, p.Account, pos.High).Scan(&pending)
		if err != nil {
			return err
		}
		if q.Cursor != "" && pending != pos.Pending {
			return problem(409, "订单状态已更新，请重新查询")
		}
		pos.Pending = pending
	}
	if q.Cursor == "" {
		p.First = seal()
	}
	p.Export = q.Export
	limit := 50
	if q.Export {
		limit = 250
	}
	stmt := portalLedgerMovements
	if orders {
		stmt = portalLedgerOrders
	}
	rows, err := tx.Query(stmt, append(args, pos.At, limit+1)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	p.Items = make([]portalLedgerItem, 0, limit)
	for rows.Next() {
		var item portalLedgerItem
		detail := portalLedgerDetail{Account: p.Account}
		if orders {
			var term []byte
			err = rows.Scan(&pos.At, &detail.ID, &detail.Plan, &item.Kind, &item.Cents, &item.At, &item.Expires, &item.State, &term)
			if err == nil && len(term) > 0 {
				err = json.Unmarshal(term, &item.Term)
			}
		} else {
			err = rows.Scan(&pos.At, &item.Kind, &item.Cents, &item.Balance, &detail.Note, &item.At)
		}
		if err != nil {
			return err
		}
		if len(p.Items) == limit {
			p.Next = seal()
			break
		}
		if !q.Export {
			item.portalLedgerDetail = &detail
		} else if orders && len(detail.ID) > 8 {
			item.OrderSuffix = detail.ID[len(detail.ID)-8:]
		}
		p.Items = append(p.Items, item)
	}
	return rows.Err()
}

const portalLedgerOrderTotals = `SELECT COUNT(*),COALESCE(MAX(rowid),0),
 COALESCE(SUM(CASE WHEN state='completed' THEN charged ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN state='pending' THEN charged ELSE 0 END),0)
 FROM commerce_orders WHERE account=? AND created>=? AND created<? AND charged BETWEEN ? AND ? AND (?='' OR state=?)`

const portalLedgerOrders = `SELECT commerce_orders.rowid,id,plan,kind,charged,created,expires,state,v
 FROM commerce_orders LEFT JOIN kv ON k='commerce-term/' || id
 WHERE account=? AND created>=? AND created<? AND charged BETWEEN ? AND ? AND (?='' OR state=?)
 AND commerce_orders.rowid<=? ORDER BY commerce_orders.rowid DESC LIMIT ?`

const portalLedgerMovementTotals = `SELECT COUNT(*),COALESCE(MAX(seq),0),
 COALESCE(SUM(CASE WHEN delta>0 THEN delta ELSE 0 END),0),
 COALESCE(SUM(CASE WHEN delta<0 THEN -delta ELSE 0 END),0)
 FROM commerce_ledger WHERE account=? AND at>=? AND at<? AND ABS(delta) BETWEEN ? AND ? AND delta BETWEEN ? AND ?`

const portalLedgerMovements = `SELECT seq,kind,delta,balance,note,at
 FROM commerce_ledger WHERE account=? AND at>=? AND at<? AND ABS(delta) BETWEEN ? AND ? AND delta BETWEEN ? AND ?
 AND seq<=? ORDER BY seq DESC LIMIT ?`
