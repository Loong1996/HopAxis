package control

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

type sidebarSelection struct {
	pluginTarget
	Pages []string `json:"pages"`
}

type sidebarPage struct {
	pluginTarget
	Name  string `json:"name"`
	Page  string `json:"page"`
	Title string `json:"title"`
}

const sidebarKey = "plugin.sidebar/v1"

type pluginSidebar map[string]sidebarSelection

func loadSidebar(db persist.DB) (pluginSidebar, error) {
	v := pluginSidebar{}
	err := persist.Load(db, sidebarKey, &v)
	if errors.Is(err, sql.ErrNoRows) {
		return v, nil
	}
	if err == nil && (v == nil || len(v) > 100) {
		return nil, problem(409, "插件侧栏数据异常")
	}
	return v, err
}
func saveSidebar(tx *sql.Tx, p pluginItem, pages []string) error {
	v, e := loadSidebar(tx)
	if e != nil {
		return e
	}
	if len(pages) == 0 {
		if _, ok := v[p.ID]; !ok {
			return nil
		}
		delete(v, p.ID)
	} else {
		v[p.ID] = sidebarSelection{p.target(), pages}
	}
	return persist.Save(tx, sidebarKey, v)
}

func (v pluginSidebar) selected(p pluginItem) []string {
	row := v[p.ID]
	if row.pluginTarget != p.target() {
		return nil
	}
	return row.Pages
}

func (s *Server) sidebarPages(_ *http.Request) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pages := []sidebarPage{}
	e := s.db.Update(func(tx *sql.Tx) error {
		v, e := loadSidebar(tx)
		if e != nil || len(v) == 0 {
			return e
		}
		items, index, e := pluginInventory(tx)
		if e != nil {
			return e
		}
		for _, item := range items {
			p := item.Installed
			if p == nil || !p.Enabled || len(v.selected(*p)) == 0 || index.check(*p, s.options.Version) != "" || p.checkSelection(tx) != nil {
				continue
			}
			keys := v.selected(*p)
			for _, page := range p.Pages {
				if page.Sidebar && slices.Contains(keys, page.Key) {
					pages = append(pages, sidebarPage{p.target(), p.Name, page.Key, page.Title})
				}
			}
		}
		return nil
	})
	return pages, e
}

func (s *Server) changeSidebar(r *http.Request) (any, error) {
	var q sidebarSelection
	if e := runtimeRequest(r, &q); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return nil, s.db.Update(func(tx *sql.Tx) error {
		p, e := installedPlugin(tx, q.ID)
		if e != nil {
			return e
		}
		if !p.Enabled || q.pluginTarget != p.target() {
			return problem(409, "插件已停用或版本变化")
		}
		if e = s.checkPluginRuntime(tx, p); e != nil {
			return e
		}
		if q.Pages == nil || len(q.Pages) > len(p.Pages) {
			return problem(422, "请提供要显示的插件页面列表")
		}
		for i, key := range q.Pages {
			if slices.Contains(q.Pages[:i], key) || !slices.ContainsFunc(p.Pages, func(page plugins.Page) bool { return page.Key == key && page.Sidebar }) {
				return problem(422, "侧栏页面重复或未声明")
			}
		}
		if e = saveSidebar(tx, p, q.Pages); e != nil {
			return e
		}
		return audit(tx, "admin", "plugin_sidebar", p.reference())
	})
}
func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /plugins/sidebar", s.sidebarPages)
		s.adminRoute(mux, "POST /plugins/sidebar", s.changeSidebar)
	}})
}
