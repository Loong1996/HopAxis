package control

import (
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const customerNoticePrefix = "customer-notices/v1/"
const customerNoticeLimit = 100

type customerNoticeSettings struct {
	Enabled bool  `json:"enabled"`
	Balance int64 `json:"balance_cents"`
	Days    int   `json:"days"`
	Percent int   `json:"percent"`
}

type customerNotice struct {
	ID     string `json:"id"`
	At     int64  `json:"at"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Read   bool   `json:"read"`
}

type customerInbox struct {
	Version  string
	Settings customerNoticeSettings
	Items    []customerNotice
	Active   map[string]bool
	Traffic  map[string]bool
	Checked  int64
	Since    int64
}

func loadCustomerInbox(tx *sql.Tx, user string) (customerInbox, error) {
	b := customerInbox{Version: "0", Settings: customerNoticeSettings{Balance: 1000, Days: 7, Percent: 80}, Items: []customerNotice{}}
	err := persist.Load(tx, customerNoticePrefix+user, &b)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return b, err
}

func (b *customerInbox) unread() int {
	n := 0
	for _, item := range b.Items {
		if !item.Read {
			n++
		}
	}
	return n
}

func (b *customerInbox) save(tx *sql.Tx, user string) error {
	b.Version = identity.Random()
	return persist.Save(tx, customerNoticePrefix+user, b)
}

// Called at the end of commerceState with the existing account-scoped result.
// Neither admin requests nor background jobs enumerate customer accounts.
func customerNoticePortal(tx *sql.Tx, user string, cur snapshot, state map[string]any) error {
	if user == "" || user == "admin" {
		return nil
	}
	b, err := loadCustomerInbox(tx, user)
	if err != nil {
		return err
	}
	if b.Settings.Enabled {
		var newest string
		if len(b.Items) != 0 {
			newest = b.Items[0].ID
		}
		changed, err := b.observe(tx, user, cur, state, time.Now().UTC())
		if err != nil {
			return err
		}
		if changed {
			// A periodic sample alone must not invalidate an open settings
			// form. Rotate the public version only for visible changes.
			if len(b.Items) != 0 && b.Items[0].ID != newest {
				b.Version = identity.Random()
			}
			if err = persist.Save(tx, customerNoticePrefix+user, b); err != nil {
				return err
			}
		}
	}
	state["customer_notices"] = map[string]any{"enabled": b.Settings.Enabled, "unread": b.unread()}
	return nil
}

type customerNoticeCommand struct {
	Account  string                  `json:"account"`
	Version  string                  `json:"version"`
	Action   string                  `json:"action"`
	ID       string                  `json:"id"`
	Settings *customerNoticeSettings `json:"settings"`
}

func init() { register(module{App: "commerce", Routes: (*Server).customerNoticeRoutes}) }
func (s *Server) customerNoticeRoutes(mux *http.ServeMux) {
	for _, method := range []string{"GET", "POST"} {
		mux.HandleFunc(method+" /api/v2/portal/notices", func(w http.ResponseWriter, r *http.Request) {
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
				write(w, nil, problem(403, "仅允许同源请求"))
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, "https://"+r.Host) {
				write(w, nil, problem(403, "仅允许同源请求"))
				return
			}
			var cmd customerNoticeCommand
			if method == "POST" {
				if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
					write(w, nil, problem(415, "需发送 application/json"))
					return
				}
				r.Body = http.MaxBytesReader(w, r.Body, 4096)
				if err := decode(r, &cmd); err != nil {
					write(w, nil, err)
					return
				}
			} else {
				cmd.Account = r.URL.Query().Get("account")
			}
			var out any
			err := s.db.Update(func(tx *sql.Tx) error {
				user, err := commercePrincipal(tx, r)
				if err != nil {
					return err
				}
				if user == "" || user == "admin" || user != cmd.Account {
					return problem(401, "登录状态已变更，请重新登录")
				}
				b, err := loadCustomerInbox(tx, user)
				if err != nil {
					return err
				}
				if method == "POST" {
					if err = b.change(tx, user, cmd); err != nil {
						return err
					}
				}
				out = map[string]any{"account": user, "version": b.Version, "settings": b.Settings, "items": b.Items, "unread": b.unread()}
				return nil
			})
			write(w, out, err)
		})
	}
}

func (b *customerInbox) change(tx *sql.Tx, user string, cmd customerNoticeCommand) error {
	if cmd.Version != b.Version {
		return problem(409, "通知或设置已更新，请刷新后重试")
	}
	switch cmd.Action {
	case "settings":
		p := cmd.Settings
		if p == nil || p.Balance < 0 || p.Balance > commerceMaxCents || p.Days < 1 || p.Days > 30 || p.Percent < 1 || p.Percent > 100 {
			return problem(422, "请核对余额、提前天数和额度百分比")
		}
		if *p == b.Settings {
			return nil
		}
		if p.Enabled != b.Settings.Enabled {
			b.Active = nil
			b.Traffic = nil
			b.Since = time.Now().Unix()
		}
		if p.Percent != b.Settings.Percent || p.Enabled != b.Settings.Enabled {
			b.Checked = 0
		}
		b.Settings = *p
	case "read", "read_all":
		if cmd.Action == "read" && cmd.ID == "" {
			return problem(400, "缺少通知标识")
		}
		found := false
		for i := range b.Items {
			if cmd.Action == "read_all" || b.Items[i].ID == cmd.ID {
				found = true
				b.Items[i].Read = true
			}
		}
		if !found && cmd.Action == "read" {
			return problem(404, "未找到通知")
		}
	default:
		return problem(400, "不支持的通知操作")
	}
	return b.save(tx, user)
}
