package control

import (
	"database/sql"
	"errors"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const themeKey = "theme-market/v1"

type themePackage struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version int    `json:"version"`
	Light   string `json:"light"`
	Dark    string `json:"dark"`
}

// Installation pins an immutable copy. Shipping a new binary never changes
// the active palette until its owner explicitly upgrades it.
var themeCatalog = []themePackage{
	{"tide", "潮汐", 2, "#005c59", "#72ebd7"},
	{"iris", "鸢尾", 1, "#5f389e", "#ceb6ff"},
	{"copper", "赤铜", 1, "#913c17", "#ffbc8e"},
	{"glacier", "冰川", 1, "#0750aa", "#9ccaff"},
}

type themeConfig struct {
	Revision  int64                   `json:"revision"`
	Installed map[string]themePackage `json:"installed"`
	Active    string                  `json:"active"`
	Brand     string                  `json:"brand"`
	Layout    string                  `json:"layout"`
}
type themeCommand struct {
	Revision int64         `json:"revision"`
	Action   string        `json:"action"`
	ID       string        `json:"id"`
	Package  *themePackage `json:"package"`
	Brand    string        `json:"brand"`
	Layout   string        `json:"layout"`
}

var (
	themeHex      = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	themeName     = regexp.MustCompile(`^[\pL\pN\pM _·&-]+$`)
	themeCustomID = regexp.MustCompile(`^custom-[a-z0-9][a-z0-9-]{0,31}$`)
)

func validThemeName(v string, limit int) bool {
	return strings.TrimSpace(v) == v && themeName.MatchString(v) && len(utf16.Encode([]rune(v))) <= limit
}

// Mirror theme-library.js for both light and dark backgrounds.
func themeLuminance(hex string) float64 {
	channel := func(i int) float64 {
		n, _ := strconv.ParseUint(hex[i:i+2], 16, 8)
		v := float64(n) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(1) + 0.7152*channel(3) + 0.0722*channel(5)
}
func (p themePackage) valid() bool {
	return validThemeName(p.Name, 32) && p.Version > 0 && p.Version <= 999999 &&
		themeHex.MatchString(p.Light) && themeHex.MatchString(p.Dark) &&
		(themeLuminance("#f1f5fb")+0.05)/(themeLuminance(p.Light)+0.05) >= 4.5 &&
		(themeLuminance(p.Dark)+0.05)/(themeLuminance("#263950")+0.05) >= 4.5
}
func loadThemes(db persist.DB) (themeConfig, error) {
	c := themeConfig{Revision: 1, Installed: map[string]themePackage{}, Layout: "classic"}
	err := persist.Load(db, themeKey, &c)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if err == nil && c.Installed == nil {
		return c, errors.New("主题库损坏")
	}
	return c, err
}

func (c *themeConfig) change(cmd themeCommand) error {
	if c.Revision != cmd.Revision {
		return problem(409, "主题设置已更新，请刷新后重试")
	}
	old, ok := c.Installed[cmd.ID]
	if cmd.Package != nil && cmd.Action != "install" && cmd.Action != "upgrade" {
		return problem(422, "此操作不接受主题包")
	}
	switch cmd.Action {
	case "install", "upgrade":
		var p themePackage
		if cmd.Package != nil {
			p = *cmd.Package
			if !themeCustomID.MatchString(cmd.ID) || p.ID != cmd.ID {
				return problem(422, "自定义主题标识无效")
			}
		} else {
			i := slices.IndexFunc(themeCatalog, func(item themePackage) bool { return item.ID == cmd.ID })
			if i < 0 {
				return problem(404, "主题包不存在")
			}
			p = themeCatalog[i]
		}
		if !p.valid() {
			return problem(422, "主题包字段无效或颜色对比度不足")
		}
		if cmd.Action == "install" {
			if ok || len(c.Installed) >= 32 {
				return problem(409, "已安装或已达到 32 套上限")
			}
		} else if !ok || p.Version <= old.Version {
			return problem(409, "请先安装，升级版本必须高于当前版本")
		}
		c.Installed[p.ID] = p
	case "uninstall":
		if !ok {
			return problem(404, "主题尚未安装")
		}
		if c.Active == cmd.ID {
			return problem(409, "请先切换主题或恢复默认外观")
		}
		delete(c.Installed, cmd.ID)
	case "publish":
		if !ok || !old.valid() {
			return problem(422, "请选择有效的已安装主题")
		}
		if !validThemeName(cmd.Brand, 24) || !slices.Contains([]string{"classic", "compact", "top"}, cmd.Layout) {
			return problem(422, "品牌名称或导航布局无效")
		}
		c.Active, c.Brand, c.Layout = cmd.ID, cmd.Brand, cmd.Layout
	case "reset":
		c.Active, c.Brand, c.Layout = "", "", "classic"
	default:
		return problem(400, "未知主题操作")
	}
	c.Revision++
	return nil
}

func themeResponse(c themeConfig) any {
	return struct {
		themeConfig
		Catalog []themePackage `json:"catalog"`
	}{c, themeCatalog}
}
func init() {
	register(module{App: "themes", Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /themes", func(r *http.Request) (any, error) {
			c, err := loadThemes(s.db)
			return themeResponse(c), err
		})
		s.adminRoute(mux, "POST /themes", func(r *http.Request) (any, error) {
			var cmd themeCommand
			r.Body = http.MaxBytesReader(nil, r.Body, 8192)
			if err := decode(r, &cmd); err != nil {
				return nil, err
			}
			var c themeConfig
			err := s.db.Update(func(tx *sql.Tx) error {
				var err error
				c, err = loadThemes(tx)
				if err != nil {
					return err
				}
				if err = c.change(cmd); err != nil {
					return err
				}
				if err = persist.Save(tx, themeKey, c); err != nil {
					return err
				}
				id := cmd.ID
				if cmd.Action == "reset" {
					id = ""
				}
				return audit(tx, "admin", "theme_"+cmd.Action, id)
			})
			return themeResponse(c), err
		})
	}})
	// Always answer on the login page, even in light mode. Expose only
	// published display tokens, never the private inventory or its revision.
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		mux.HandleFunc("GET /api/v2/public/theme", func(w http.ResponseWriter, r *http.Request) {
			public := map[string]string{}
			if s.appEnabled("themes") {
				c, err := loadThemes(s.db)
				if err != nil {
					write(w, nil, err)
					return
				}
				if p, ok := c.Installed[c.Active]; ok && p.valid() && validThemeName(c.Brand, 24) {
					public = map[string]string{"brand": c.Brand, "layout": c.Layout, "light": p.Light, "dark": p.Dark}
				}
			}
			write(w, public, nil)
		})
	}})
}
