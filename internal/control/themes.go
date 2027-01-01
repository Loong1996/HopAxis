package control

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const themeKey = "theme-market/v1"
const defaultThemeID = "classic"

type themePackage struct {
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	Version int          `json:"version"`
	Light   string       `json:"light"`
	Dark    string       `json:"dark"`
	Brand   string       `json:"brand,omitempty"`
	Layout  string       `json:"layout,omitempty"`
	Design  *themeDesign `json:"design,omitempty"`
}

// Installation pins an immutable copy. Shipping a new binary never changes
// the active palette until its owner explicitly upgrades it.
var themeCatalog = []themePackage{
	{ID: "tide", Name: "潮汐", Version: 2, Light: "#005c59", Dark: "#72ebd7"},
	{ID: "iris", Name: "鸢尾", Version: 1, Light: "#5f389e", Dark: "#ceb6ff"},
	{ID: "copper", Name: "赤铜", Version: 1, Light: "#913c17", Dark: "#ffbc8e"},
	{ID: "glacier", Name: "冰川", Version: 1, Light: "#0750aa", Dark: "#9ccaff"},
	{ID: "qinglan", Name: "青岚渡", Version: 1, Light: "#12695e", Dark: "#97e7cf", Layout: "qinglan", Design: &themeDesign{Template: map[string]string{"login": "split", "console": "wide"}}},
	{ID: "xboard", Name: "Xboard", Version: 1, Light: "#3453c9", Dark: "#acbdff", Layout: "xboard", Design: &themeDesign{Template: map[string]string{"login": "split", "console": "wide"}}},
	{ID: "lucent", Name: "流光 Lucent", Version: 1, Light: "#14635e", Dark: "#82ead1", Layout: "classic", Design: &themeDesign{Wallpaper: "dawn", Effects: "both", Shape: "round"}},
}

type themeOrigin struct {
	Source      string `json:"source"`
	Fingerprint string `json:"fingerprint"`
	Release     string `json:"release"`
	Version     int    `json:"version"`
	SHA256      string `json:"sha256"`
}

type themeMedia struct {
	Slot       int    `json:"slot"`
	Logo       string `json:"logo,omitempty"`
	Background string `json:"background,omitempty"`
	Preview    string `json:"preview,omitempty"`
}

type themeConfig struct {
	Revision  int64                   `json:"revision"`
	Installed map[string]themePackage `json:"installed"`
	Active    string                  `json:"active"`
	Brand     string                  `json:"brand"`
	Layout    string                  `json:"layout"`
	Design    *themeDesign            `json:"design,omitempty"`
	Media     map[string]themeMedia   `json:"media,omitempty"`
	Origins   map[string]themeOrigin  `json:"origins,omitempty"`
}
type themeCommand struct {
	Revision int64         `json:"revision"`
	Action   string        `json:"action"`
	ID       string        `json:"id"`
	Package  *themePackage `json:"package,omitempty"`
	Brand    string        `json:"brand"`
	Layout   string        `json:"layout"`
	Design   *themeDesign  `json:"design,omitempty"`
	SHA256   string        `json:"sha256,omitempty"`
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
		(p.Brand == "" || validThemeName(p.Brand, 24)) &&
		slices.Contains([]string{"", "classic", "compact", "top", "xboard", "qinglan"}, p.Layout) &&
		p.Design.valid() && (themePalette{p.Light, p.Dark}).valid()
}
func (p themePalette) valid() bool {
	return themeHex.MatchString(p.Light) && themeHex.MatchString(p.Dark) &&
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

func (c themeConfig) publishedDesign() *themeDesign {
	if c.Design != nil {
		return c.Design
	}
	return c.Installed[c.Active].Design
}

func (c *themeConfig) change(cmd themeCommand) error {
	if c.Revision != cmd.Revision {
		return problem(409, "主题设置已更新，请刷新后重试")
	}
	old, ok := c.Installed[cmd.ID]
	if cmd.Action != "publish" && (cmd.Brand != "" || cmd.Layout != "" || cmd.Design != nil) {
		return problem(422, "仅发布时可覆盖站点外观")
	}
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
		if !cmd.Design.valid() || !validThemeName(cmd.Brand, 24) || !slices.Contains([]string{"classic", "compact", "top", "xboard", "qinglan"}, cmd.Layout) {
			return problem(422, "品牌名称或导航布局无效")
		}
		c.Active, c.Brand, c.Layout, c.Design = cmd.ID, cmd.Brand, cmd.Layout, cmd.Design
	case "reset":
		c.Active, c.Brand, c.Layout, c.Design = "", "", "classic", nil
	default:
		return problem(400, "未知主题操作")
	}
	c.Revision++
	return nil
}

func (s *Server) defaultLayout() string {
	if s.startup.Layout != "" {
		return s.startup.Layout
	}
	return defaultThemeID
}
func (s *Server) themeResponse(c themeConfig) any {
	return struct {
		themeConfig
		Catalog []themePackage `json:"catalog"`
		Default string         `json:"default_theme"`
	}{c, themeCatalog, s.defaultLayout()}
}

// Each installed package owns at most one bounded slot. Reusing the slot
// avoids an unbounded sequence of image keys after repeated installations.
func themeImageKey(slot int) string { return fmt.Sprintf("theme-images/v1/%d", slot) }
func (c themeConfig) images(db persist.DB, id string) (themeImages, error) {
	var images themeImages
	ref, ok := c.Media[id]
	if !ok {
		return images, nil
	}
	err := persist.Load(db, themeImageKey(ref.Slot), &images)
	if err == nil && (themeDigest(images.Logo) != ref.Logo || themeDigest(images.Background) != ref.Background || themeDigest(images.Preview) != ref.Preview) {
		err = errors.New("主题图片与清单不符")
	}
	return images, err
}

func (c *themeConfig) setImages(tx *sql.Tx, id string, images themeImages) error {
	ref, ok := c.Media[id]
	if len(images.Logo)+len(images.Background)+len(images.Preview) == 0 {
		if !ok {
			return nil
		}
		delete(c.Media, id)
		return persist.Save(tx, themeImageKey(ref.Slot), themeImages{})
	}
	if !ok {
		busy := [32]bool{}
		for _, r := range c.Media {
			if r.Slot < 0 || r.Slot >= len(busy) {
				return errors.New("主题图片索引无效")
			}
			busy[r.Slot] = true
		}
		ref.Slot = slices.Index(busy[:], false)
		if ref.Slot < 0 {
			return problem(409, "主题图片已达到容量上限")
		}
	}
	if c.Media == nil {
		c.Media = map[string]themeMedia{}
	}
	ref.Logo, ref.Background = themeDigest(images.Logo), themeDigest(images.Background)
	ref.Preview = themeDigest(images.Preview)
	c.Media[id] = ref
	return persist.Save(tx, themeImageKey(ref.Slot), images)
}

func (s *Server) publicTheme(w http.ResponseWriter, r *http.Request) {
	public := map[string]any{}
	if s.appEnabled("themes") {
		c, err := loadThemes(s.db)
		if err != nil {
			write(w, nil, err)
			return
		}
		if p, ok := c.Installed[c.Active]; ok && p.valid() && validThemeName(c.Brand, 24) {
			public = map[string]any{"brand": c.Brand, "layout": c.Layout, "light": p.Light, "dark": p.Dark}
			if d := c.publishedDesign(); d != nil && d.valid() {
				public["design"] = d
			}
			ref := c.Media[c.Active]
			if ref.Logo != "" {
				public["logo"] = ref.Logo
			}
			if ref.Background != "" {
				public["background"] = ref.Background
			}
		}
	}
	// Never synthesize a publication in storage. Older apps depend on the
	// empty JSON object and ignore the optional browser default.
	if len(public) == 0 {
		layout := s.defaultLayout()
		w.Header().Set("X-HopAxis-Default-Theme", layout)
		if s.startup.Name != "" {
			w.Header().Set("X-HopAxis-Site-Name", url.PathEscape(s.startup.Name))
		}
	}
	write(w, public, nil)
}

func (s *Server) publicThemeImage(w http.ResponseWriter, r *http.Request) {
	notFound := problem(404, "未发布此主题图片")
	role, hash := r.PathValue("role"), r.PathValue("hash")
	if len(hash) != 64 || role != "logo" && role != "background" {
		write(w, nil, notFound)
		return
	}
	var data []byte
	err := s.db.Update(func(tx *sql.Tx) error {
		c, err := loadThemes(tx)
		if err != nil {
			return err
		}
		ref, ok := c.Media[c.Active]
		if !ok || c.Active == "" || role == "logo" && hash != ref.Logo || role == "background" && hash != ref.Background {
			return notFound
		}
		images, err := c.images(tx, c.Active)
		if err != nil {
			return err
		}
		data = images.Logo
		if role == "background" {
			data = images.Background
		}
		return nil
	})
	if err != nil {
		write(w, nil, err)
		return
	}
	mime := http.DetectContentType(data)
	if mime != "image/png" && mime != "image/jpeg" {
		write(w, nil, notFound)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, _ = w.Write(data)
}

func init() {
	register(module{Settings: "catalogs,theme-links", App: "themes", Routes: func(s *Server, mux *http.ServeMux) {
		svc := newMarketService(s)
		svc.mountThemeLinks(s, mux)
		s.adminRoute(mux, "GET /themes", func(*http.Request) (any, error) {
			c, err := loadThemes(s.db)
			return s.themeResponse(c), err
		})
		s.adminRoute(mux, "POST /themes", func(r *http.Request) (any, error) {
			var cmd themeCommand
			if err := readThemeRequest(r, 8192, &cmd); err != nil {
				return nil, err
			}
			return svc.applyTheme(cmd, themeImages{})
		})
		s.adminRoute(mux, "POST /themes/archive", svc.themeArchive)
		s.adminRoute(mux, "GET /themes/media/{id}", func(r *http.Request) (any, error) {
			var images themeImages
			err := s.db.Update(func(tx *sql.Tx) error {
				c, err := loadThemes(tx)
				if err != nil {
					return err
				}
				id := r.PathValue("id")
				if _, ok := c.Installed[id]; !ok {
					return problem(404, "主题尚未安装")
				}
				images, err = c.images(tx, id)
				return err
			})
			return images, err
		})
		mux.HandleFunc("GET /api/v2/public/theme/{role}/{hash}", s.publicThemeImage)
	}})
	// Always answer on the login page, even when themes are disabled.
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		mux.HandleFunc("GET /api/v2/public/theme", s.publicTheme)
	}})
}
