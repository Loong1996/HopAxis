package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// This account setting is independent of the optional site theme app. Store
// only layout tokens, never route names, cell values or authentication details.
type themeColumns struct {
	Order  []string       `json:"order"`
	Hidden []string       `json:"hidden"`
	Widths map[string]int `json:"widths"`
}

func (c *themeColumns) valid() bool {
	if c == nil {
		return true
	}
	keys := []string{"template", "port", "target", "rate", "usage", "quota", "groups", "owner"}
	if c.Order == nil || c.Hidden == nil || c.Widths == nil || !themeBindings(c.Order, true, keys...) || len(c.Hidden) > 0 && !themeBindings(c.Hidden, false, keys...) {
		return false
	}
	minimum := map[string]int{"name": 130, "template": 107, "port": 83, "target": 100, "rate": 130, "usage": 109, "quota": 107, "groups": 88, "owner": 88}
	for k, w := range c.Widths {
		if min, ok := minimum[k]; !ok || w < min || w > 600 {
			return false
		}
	}
	return true
}

type themePreferences struct {
	Hosts    *hostLayout   `json:"hosts,omitempty"`
	Account  string        `json:"account"`
	Revision int64         `json:"revision"`
	Motion   string        `json:"motion"`
	Nodes    string        `json:"nodes,omitempty"`
	Columns  *themeColumns `json:"columns,omitempty"`
}

func (p themePreferences) valid(portal bool) bool {
	return slices.Contains([]string{"system", "off"}, p.Motion) && (portal && p.Hosts == nil && p.Nodes == "" && p.Columns == nil ||
		!portal && slices.Contains([]string{"list", "cards"}, p.Nodes) && p.Columns.valid() && p.Hosts.valid())
}

func readThemePreferences(db persist.DB, account string, portal bool) (themePreferences, error) {
	p := themePreferences{Account: account, Revision: 1, Motion: "system"}
	if !portal {
		p.Nodes = "list"
	}
	err := persist.Load(db, "appearance/v1/"+account, &p)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err == nil && (p.Account != account || p.Revision < 1 || !p.valid(portal)) {
		return p, errors.New("账户外观数据异常")
	}
	return p, err
}

// Piggyback the initial preferences on the existing console response. Never
// expose browser preferences through the integration API or to other roles.
func (s *Server) themeStateHeader(w http.ResponseWriter, p principal) {
	if p.scope != "admin" || p.staff != nil {
		return
	}
	prefs, err := readThemePreferences(s.db, "admin", false)
	if err != nil {
		return
	}
	if b, err := json.Marshal(prefs); err == nil {
		w.Header().Set("X-HopAxis-Appearance", string(b))
	}
}

func (s *Server) themePreferences(r *http.Request, portal bool) (any, error) {
	var in, out themePreferences
	if r.Method == http.MethodPost {
		if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind != "application/json" {
			return nil, problem(415, "需发送 application/json")
		}
		if err := readThemeRequest(r, 4096, &in); err != nil {
			return nil, err
		}
		if !in.valid(portal) {
			return nil, problem(422, "账户外观选项无效")
		}
	}
	err := s.db.Update(func(tx *sql.Tx) error {
		account := "admin"
		if portal {
			if r.Header.Get(supportHeader) != "" || supportMode(r) != nil {
				return problem(403, "支持会话不能修改账户外观")
			}
			id, err := commercePrincipal(tx, r)
			if err != nil {
				return err
			}
			account = "portal/" + id
		}
		var err error
		out, err = readThemePreferences(tx, account, portal)
		if err != nil || r.Method == http.MethodGet {
			return err
		}
		if in.Account != account || out.Revision != in.Revision {
			return problem(409, "账户外观已更新，请刷新后重试")
		}
		out = in
		out.Revision++
		return persist.Save(tx, "appearance/v1/"+account, out)
	})
	return out, err
}

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		for _, method := range []string{"GET", "POST"} {
			s.adminRoute(mux, method+" /appearance", func(r *http.Request) (any, error) { return s.themePreferences(r, false) })
		}
	}})
	register(module{App: "commerce", Routes: func(s *Server, mux *http.ServeMux) {
		for _, method := range []string{"GET", "POST"} {
			mux.HandleFunc(method+" /api/v2/portal/appearance", func(w http.ResponseWriter, r *http.Request) {
				v, err := s.themePreferences(r, true)
				write(w, v, err)
			})
		}
	}})
}
