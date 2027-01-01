package control

import (
	"database/sql"
	"net/http"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/market"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Resolve a signed offer in the transaction that writes the installed copy.
// A caller can only select a digest from the currently trusted catalog.
func (svc *marketService) signedTheme(tx *sql.Tx, c *themeConfig, cmd themeCommand) (themePackage, themeImages, error) {
	var p themePackage
	var images themeImages
	if cmd.Package != nil || cmd.Action != "install" && cmd.Action != "upgrade" {
		return p, images, problem(422, "签名安装只接受主题标识和清单摘要")
	}
	v, err := loadMarket(tx)
	if err != nil {
		return p, images, err
	}
	item, err := svc.available(v, cmd.ID)
	if err != nil {
		return p, images, err
	}
	if item.Kind != "theme" || item.SHA256 != cmd.SHA256 {
		return p, images, problem(409, "请刷新扩展目录并核对主题摘要")
	}
	if why := svc.blocked(v, item); why != "" {
		return p, images, problem(409, why)
	}
	p, images, err = themeFromMarket(item)
	if err != nil {
		return p, images, err
	}
	if c.Origins == nil {
		c.Origins = map[string]themeOrigin{}
	}
	if prior, ok := c.Origins[p.ID]; ok {
		if item.Source != prior.Source || item.SHA256 != prior.SHA256 && (p.Version <= prior.Version || market.Compare(item.Version, prior.Release) <= 0) {
			return p, images, problem(409, "拒绝更换主题来源、版本回退或同版本替换")
		}
	} else if _, installed := c.Installed[p.ID]; installed {
		return p, images, problem(409, "同名本地主题已安装，请先卸载")
	} else if len(c.Origins) >= 512 {
		return p, images, problem(409, "签名主题历史已满")
	}
	c.Origins[p.ID] = themeOrigin{Source: item.Source, Fingerprint: item.Fingerprint, Version: p.Version, Release: item.Version, SHA256: item.SHA256}
	return p, images, nil
}

func (svc *marketService) applyTheme(cmd themeCommand, images themeImages) (any, error) {
	var c themeConfig
	err := svc.server.db.Update(func(tx *sql.Tx) error {
		var err error
		c, err = loadThemes(tx)
		if err != nil {
			return err
		}
		if cmd.Revision != c.Revision {
			return problem(409, "主题设置已更新，请刷新后重试")
		}
		id := cmd.ID
		if cmd.SHA256 != "" {
			var p themePackage
			p, images, err = svc.signedTheme(tx, &c, cmd)
			if err != nil {
				return err
			}
			cmd.Package = &p
			id = c.Origins[p.ID].Source + "/" + p.ID + " " + cmd.SHA256
		} else if _, pinned := c.Origins[cmd.ID]; pinned && (cmd.Action == "install" || cmd.Action == "upgrade") {
			return problem(409, "已绑定签名来源，请从扩展目录安装或升级")
		} else if cmd.Action == "install" && cmd.Package != nil {
			// Protect known signed IDs even before the first installation.
			// Existing local themes can still be managed after a new source
			// starts advertising a conflicting ID.
			v, err := loadMarket(tx)
			if err != nil {
				return err
			}
			_, reserved := v.Pins[cmd.ID]
			if reserved || slices.ContainsFunc(svc.example.Packages, func(p market.Package) bool { return p.ID == cmd.ID }) {
				return problem(409, "主题标识已由签名目录使用，请更换本地标识或从扩展目录安装")
			}
		}
		if err = c.change(cmd); err != nil {
			return err
		}
		switch cmd.Action {
		case "install", "upgrade", "uninstall":
			if d := c.Installed[cmd.ID].Design; d != nil && d.Wallpaper == "site" && len(images.Background) == 0 {
				return problem(422, "全站背景需要上传图片")
			}
			if err = c.setImages(tx, cmd.ID, images); err != nil {
				return err
			}
		case "reset":
			id = ""
		}
		if d := c.publishedDesign(); d != nil && d.Wallpaper == "site" && c.Media[c.Active].Background == "" {
			return problem(422, "全站背景需要上传图片")
		}
		if err = persist.Save(tx, themeKey, c); err != nil {
			return err
		}
		return audit(tx, "admin", "theme_"+cmd.Action, id)
	})
	return svc.server.themeResponse(c), err
}

type themeArchiveRequest struct {
	Preview    string        `json:"preview,omitempty"`
	Action     string        `json:"action"`
	Revision   int64         `json:"revision"`
	ID         string        `json:"id,omitempty"`
	SHA256     string        `json:"sha256,omitempty"`
	Bundle     string        `json:"bundle,omitempty"`
	Package    *themePackage `json:"package,omitempty"`
	Logo       string        `json:"logo,omitempty"`
	Background string        `json:"background,omitempty"`
}

func (svc *marketService) exportTheme(req themeArchiveRequest) (any, error) {
	var p themePackage
	var images themeImages
	err := svc.server.db.Update(func(tx *sql.Tx) error {
		c, err := loadThemes(tx)
		if err != nil {
			return err
		}
		if c.Revision != req.Revision {
			return problem(409, "请刷新后重新导出")
		}
		var ok bool
		p, ok = c.Installed[req.ID]
		if !ok {
			return problem(404, "主题尚未安装")
		}
		if p.ID == c.Active {
			p.Brand, p.Layout, p.Design = c.Brand, c.Layout, c.publishedDesign()
		}
		if _, signed := c.Origins[p.ID]; signed || !themeCustomID.MatchString(p.ID) {
			// An exported copy cannot claim an internal or signed identity.
			p.ID = "custom-copy-" + themeDigest([]byte(p.ID))[:12]
		}
		images, err = c.images(tx, req.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	data, err := packTheme(p, images)
	if err != nil {
		return nil, err
	}
	if err = audit(svc.server.db, "admin", "theme_export", req.ID+" "+themeDigest(data)); err != nil {
		return nil, err
	}
	return map[string]any{"id": p.ID, "bundle": data, "sha256": themeDigest(data)}, nil
}

func (svc *marketService) themeArchive(r *http.Request) (any, error) {
	var req themeArchiveRequest
	if err := readThemeRequest(r, (2<<20)+(32<<10), &req); err != nil {
		return nil, err
	}
	if req.Action == "export" {
		if req.Preview != "" || req.Package != nil || req.Bundle != "" || req.Logo != "" || req.Background != "" || req.SHA256 != "" {
			return nil, problem(422, "导出只接受已安装主题标识和修订号")
		}
		return svc.exportTheme(req)
	}
	if req.Action != "preview" && req.Action != "install" && req.Action != "upgrade" {
		return nil, problem(400, "未知主题包操作")
	}
	var p themePackage
	var data []byte
	var images themeImages
	var err error
	if req.Package != nil {
		if req.Bundle != "" {
			return nil, problem(422, "不能同时提交主题清单和压缩包")
		}
		p = *req.Package
		if !themeCustomID.MatchString(p.ID) || !p.valid() {
			return nil, problem(422, "主题名称、标识、配色或布局无效")
		}
		if images.Logo, err = themeBytes(req.Logo, themeMaxLogo); err != nil {
			return nil, err
		}
		if images.Background, err = themeBytes(req.Background, themeMaxBackground); err != nil {
			return nil, err
		}
		if images.Preview, err = themeBytes(req.Preview, themeMaxPreview); err != nil {
			return nil, err
		}
		if err = images.normalize(); err != nil {
			return nil, err
		}
		data, err = packTheme(p, images)
	} else {
		if req.Preview != "" || req.Logo != "" || req.Background != "" {
			return nil, problem(422, "压缩包外不可附加图片")
		}
		if data, err = themeBytes(req.Bundle, themeMaxArchive); err != nil {
			return nil, err
		}
		p, images, err = unpackTheme(data)
	}
	if err != nil {
		return nil, err
	}
	hash := themeDigest(data)
	if req.Action == "preview" {
		return map[string]any{"package": p, "images": images, "sha256": hash}, nil
	}
	if req.SHA256 != hash || req.ID != p.ID {
		return nil, problem(409, "主题内容与预览不一致，请重新核对")
	}
	return svc.applyTheme(themeCommand{Revision: req.Revision, Action: req.Action, ID: p.ID, Package: &p}, images)
}
