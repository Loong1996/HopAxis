package control

import (
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"time"
)

func init() {
	register(module{App: "commerce", Routes: (*Server).reportRoutes})
}

func (s *Server) reportRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /commerce/overview", func(r *http.Request) (any, error) {
		if !s.appEnabled("accounting") {
			return nil, problem(404, "请先启用经营概览")
		}
		period := r.URL.Query().Get("days")
		if period == "" {
			period = "7"
		}
		if period != "7" && period != "30" {
			return nil, problem(400, "请选择近 7 天或近 30 天")
		}
		n, _ := strconv.Atoi(period)
		var out reportSummary
		err := s.db.Update(func(tx *sql.Tx) error {
			return out.load(tx, time.Now(), n)
		})
		return out, err
	})
	s.adminRoute(mux, "GET /commerce/history", func(r *http.Request) (any, error) { return s.commerceHistory(r, true) })
	mux.HandleFunc("GET /api/v2/portal/history", func(w http.ResponseWriter, r *http.Request) {
		result, err := s.commerceHistory(r, false)
		write(w, result, err)
	})
}

// Money stays in integer fen. Totals can exceed the exact range of a JS
// number, so the chart and table receive decimal text and render with BigInt.
type reportMovement struct {
	Day   string `json:"day"`
	Kind  string `json:"kind"`
	Count int64  `json:"count"`
	Cents int64  `json:"cents,string"`
}
type rankedUsage struct {
	Service    string `json:"service"`
	RX         int64  `json:"rx,string"`
	TX         int64  `json:"tx,string"`
	Incomplete bool   `json:"incomplete"`
}
type reportSummary struct {
	Days      []string         `json:"days"`
	Movements []reportMovement `json:"movements"`
	Top       []rankedUsage    `json:"top"`
}

func (out *reportSummary) load(tx *sql.Tx, now time.Time, n int) error {
	end := now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	start := end.AddDate(0, 0, -n)
	out.Days = make([]string, n)
	for i := range n {
		out.Days[i] = start.AddDate(0, 0, i).Format(time.DateOnly)
	}
	out.Movements = []reportMovement{}
	out.Top = []rankedUsage{}
	rows, err := tx.Query(`SELECT at/86400 AS stamp,kind,COUNT(*),SUM(delta) FROM commerce_ledger WHERE at>=? AND at<? GROUP BY at/86400,kind ORDER BY stamp,kind`, start.Unix(), end.Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item reportMovement
		var stamp int64
		if err = rows.Scan(&stamp, &item.Kind, &item.Count, &item.Cents); err != nil {
			return err
		}
		item.Day = time.Unix(stamp*86400, 0).UTC().Format(time.DateOnly)
		out.Movements = append(out.Movements, item)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	ranking, err := tx.Query(`SELECT service,SUM(rx),SUM(tx),MAX(incomplete) FROM usage WHERE role='entry' AND day BETWEEN ? AND ? GROUP BY service ORDER BY SUM(rx)+SUM(tx) DESC,service LIMIT 10`, out.Days[0], out.Days[n-1])
	if err != nil {
		return err
	}
	defer ranking.Close()
	for ranking.Next() {
		var item rankedUsage
		if err = ranking.Scan(&item.Service, &item.RX, &item.TX, &item.Incomplete); err != nil {
			return err
		}
		out.Top = append(out.Top, item)
	}
	return ranking.Err()
}

// Exclusive sequence cursors prevent duplicate rows if new entries arrive
// while browsing history. Only the owning account may read portal records.
func (s *Server) commerceHistory(r *http.Request, admin bool) (any, error) {
	q := r.URL.Query()
	account := q.Get("account")
	if account != "" && !commerceKey.MatchString(account) {
		return nil, problem(400, "无效的账户")
	}
	before := int64(math.MaxInt64)
	if value := q.Get("before"); value != "" {
		cursor, err := strconv.ParseInt(value, 10, 64)
		if err != nil || cursor <= 0 {
			return nil, problem(400, "无效的翻页位置")
		}
		before = cursor
	}
	var stmt string
	switch q.Get("type") {
	case "orders":
		stmt = `SELECT commerce_orders.rowid AS marker,id,account,plan,kind,charged,expires,created,state,v FROM commerce_orders LEFT JOIN kv ON k='commerce-term/' || id WHERE (?='' OR account=?) AND commerce_orders.rowid<? ORDER BY commerce_orders.rowid DESC LIMIT 51`
	case "ledger":
		stmt = `SELECT seq AS marker,account,kind,delta,balance,note,at FROM commerce_ledger WHERE (?='' OR account=?) AND seq<? ORDER BY seq DESC LIMIT 51`
	default:
		return nil, problem(400, "请选择订单或余额流水")
	}
	out := map[string]any{"account": account, "next": ""}
	err := s.db.Update(func(tx *sql.Tx) error {
		if !admin {
			uid, err := commercePrincipal(tx, r)
			if err != nil {
				return err
			}
			if uid != account {
				return problem(401, "登录状态已变更，请重新登录。")
			}
		}
		rows, err := commerceRows(tx, stmt, account, account, before)
		if err != nil {
			return err
		}
		if len(rows) > 50 {
			rows = rows[:50]
			out["next"] = strconv.FormatInt(rows[49]["marker"].(int64), 10)
		}
		for _, row := range rows {
			delete(row, "marker")
			if raw, ok := row["v"].([]byte); ok && len(raw) > 0 {
				var term commerceTerm
				if err := json.Unmarshal(raw, &term); err != nil {
					return err
				}
				row["term"] = term
			}
			delete(row, "v")
			if q.Get("type") == "orders" {
				if err := showOrderGrant(tx, row, admin); err != nil {
					return err
				}
			}
		}
		out["items"] = rows
		return nil
	})
	return out, err
}
