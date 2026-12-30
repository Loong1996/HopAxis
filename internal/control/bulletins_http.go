package control

import (
	"database/sql"
	"mime"
	"net/http"
	"strings"
	"time"
)

func init() { register(module{App: "bulletins", Routes: (*Server).bulletinRoutes}) }

func (s *Server) bulletinRoutes(mux *http.ServeMux) {
	for _, method := range []string{"GET", "POST"} {
		s.adminRoute(mux, method+" /bulletins", s.bulletinAdmin)
		mux.HandleFunc(method+" /api/v2/portal/bulletins", func(w http.ResponseWriter, r *http.Request) {
			out, err := s.bulletinCustomer(r)
			write(w, out, err)
		})
	}
}

func bulletinRequest(r *http.Request, cmd any, limit int64) error {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return problem(403, "仅允许同源请求")
	}
	if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, "https://"+r.Host) {
		return problem(403, "仅允许同源请求")
	}
	if r.Method == "GET" {
		return nil
	}
	if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
		return problem(415, "需发送 application/json")
	}
	r.Body = http.MaxBytesReader(nil, r.Body, limit)
	return decode(r, cmd)
}

func (s *Server) bulletinAdmin(r *http.Request) (any, error) {
	var cmd bulletinCommand
	if err := bulletinRequest(r, &cmd, 64<<10); err != nil {
		return nil, err
	}
	var result any
	err := s.db.Update(func(tx *sql.Tx) error {
		b, err := loadBulletins(tx)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		if r.Method == "POST" {
			if err := b.change(tx, cmd, now); err != nil {
				return err
			}
			result = map[string]string{"id": b.Items[0].ID, "version": b.Version}
			return nil
		}
		rows, err := commerceRows(tx, "SELECT id,email,enabled,invite,sponsor,cents,created FROM commerce_accounts ORDER BY rowid DESC")
		if err != nil {
			return err
		}
		for i, row := range rows {
			rows[i] = map[string]any{"id": row["id"], "email": row["email"], "enabled": row["enabled"]}
		}
		counts, err := loadBulletinCounts(tx)
		if err != nil {
			return err
		}
		result = map[string]any{"items": b.Items, "version": b.Version, "accounts": rows, "now": now, "reads": counts}
		return nil
	})
	return result, err
}

func (s *Server) bulletinCustomer(r *http.Request) (any, error) {
	var cmd bulletinReadCommand
	if err := bulletinRequest(r, &cmd, 4096); err != nil {
		return nil, err
	}
	if r.Method == "GET" {
		cmd.Account = r.URL.Query().Get("account")
	}
	var result any
	err := s.db.Update(func(tx *sql.Tx) error {
		user, err := commercePrincipal(tx, r)
		if err != nil {
			return err
		}
		if user == "" || user == "admin" || user != cmd.Account {
			return problem(401, "登录状态已变更，请重新登录")
		}
		b, err := loadBulletins(tx)
		if err != nil {
			return err
		}
		inbox, err := b.inbox(tx, user, time.Now().Unix())
		if err != nil {
			return err
		}
		if r.Method == "POST" {
			return inbox.markRead(tx, cmd)
		}
		inbox.Current = s.options.Version
		result = inbox
		return nil
	})
	return result, err
}
