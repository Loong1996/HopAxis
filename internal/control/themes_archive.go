package control

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/market"
)

const (
	themeFormat        = "hopaxis.theme.v1"
	themeMaxArchive    = 1536 << 10
	themeMaxManifest   = 16 << 10
	themeMaxLogo       = 256 << 10
	themeMaxBackground = 1 << 20
	themeMaxPreview    = 160 << 10
)

type themePalette struct {
	Light string `json:"light"`
	Dark  string `json:"dark"`
}

// Only these bindings can affect the DOM. Sections are permutations, never a
// filter. The identity, health, notices and controls stay outside the bindings.
type themeDesign struct {
	Styles         map[string]int          `json:"styles,omitempty"`
	Template       map[string]string       `json:"template,omitempty"`
	Wallpaper      string                  `json:"wallpaper,omitempty"`
	Effects        string                  `json:"effects,omitempty"`
	Login          string                  `json:"login,omitempty"`
	Shape          string                  `json:"shape,omitempty"`
	Pages          map[string]themePalette `json:"pages,omitempty"`
	NodeFields     []string                `json:"node_fields,omitempty"`
	RouteFields    []string                `json:"route_fields,omitempty"`
	RouteSections  []string                `json:"route_sections,omitempty"`
	PortalSections []string                `json:"portal_sections,omitempty"`
}

func themeBindings(keys []string, all bool, allowed ...string) bool {
	if keys == nil {
		return true
	}
	if len(keys) == 0 || len(keys) > len(allowed) || all && len(keys) != len(allowed) {
		return false
	}
	for i, k := range keys {
		if !slices.Contains(allowed, k) || slices.Contains(keys[:i], k) {
			return false
		}
	}
	return true
}

func (d *themeDesign) valid() bool {
	if d == nil {
		return true
	}
	for page, p := range d.Pages {
		if !slices.Contains([]string{"console", "login", "portal", "pay", "status"}, page) || !p.valid() {
			return false
		}
	}
	return d.decorValid() && (d.Login == "" || validThemeName(d.Login, 48)) &&
		slices.Contains([]string{"", "soft", "square", "round"}, d.Shape) &&
		themeBindings(d.NodeFields, false, "address", "drivers", "pool", "limit", "version", "last_seen") &&
		themeBindings(d.RouteFields, false, "port", "entries", "rate", "usage", "target", "protocol") &&
		themeBindings(d.RouteSections, true, "topology", "summary", "addresses", "details") &&
		themeBindings(d.PortalSections, true, "summary", "entries", "help")
}

// encoding/json alone matches struct names case-insensitively and allows
// duplicate keys. Reject aliases, nulls and ambiguous manifests before use.
func decodeThemeJSON(b []byte, dst any) bool {
	if !utf8.Valid(b) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 8 {
			return false
		}
		t, err := dec.Token()
		if err != nil || t == nil {
			return false
		}
		switch t {
		case json.Delim('{'):
			seen := map[string]bool{}
			for dec.More() {
				t, err := dec.Token()
				k, ok := t.(string)
				if err != nil || !ok || k == "" || len(k) > 32 || strings.Trim(k, "abcdefghijklmnopqrstuvwxyz_0123456789") != "" || seen[k] || len(seen) >= 32 || !value(depth+1) {
					return false
				}
				seen[k] = true
			}
		case json.Delim('['):
			for i := 0; dec.More(); i++ {
				if i >= 16 || !value(depth+1) {
					return false
				}
			}
		default:
			return true
		}
		_, err = dec.Token()
		return err == nil
	}
	if !value(0) || dec.Decode(new(any)) != io.EOF {
		return false
	}
	dec = json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(dst) == nil
}

func readThemeRequest(r *http.Request, limit int64, dst any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || int64(len(b)) > limit {
		return problem(413, "主题请求超过大小限制")
	}
	if r.URL.RawQuery != "" || !decodeThemeJSON(b, dst) {
		return problem(400, "无效的主题请求或字段")
	}
	return nil
}

type themeManifest struct {
	Format  string       `json:"format"`
	Package themePackage `json:"package"`
}
type themeImages struct {
	Preview    []byte `json:"preview,omitempty"`
	Logo       []byte `json:"logo,omitempty"`
	Background []byte `json:"background,omitempty"`
}

func themeDigest(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func themeBytes(s string, limit int) ([]byte, error) {
	if len(s) <= base64.StdEncoding.EncodedLen(limit) && !strings.ContainsAny(s, "\r\n") {
		if b, err := base64.StdEncoding.Strict().DecodeString(s); err == nil && len(b) <= limit {
			return b, nil
		}
	}
	return nil, problem(422, "主题文件需使用标准 Base64 并符合大小限制")
}

// Decode the full raster and re-encode it, discarding metadata, animations
// and any bytes outside the image. Check dimensions before allocating pixels.
func themeRaster(b []byte, logo bool) ([]byte, error) {
	if len(b) == 0 {
		return nil, nil
	}
	limit, size := themeMaxBackground, 2048
	if logo {
		limit, size = themeMaxLogo, 512
	}
	bad := problem(422, "图像无效。标志须为 512 像素内的 PNG，登录背景须为 2048 像素内的 PNG 或 JPEG")
	if len(b) > limit {
		return nil, bad
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > size || cfg.Height > size ||
		format != "png" && (logo || format != "jpeg") {
		return nil, bad
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, bad
	}
	var out bytes.Buffer
	if format == "png" {
		err = png.Encode(&out, img)
	} else {
		err = jpeg.Encode(&out, img, &jpeg.Options{Quality: 88})
	}
	if err != nil || out.Len() > limit {
		return nil, problem(422, "图像重新编码后过大，请缩小尺寸再试")
	}
	return out.Bytes(), nil
}

func (m *themeImages) normalize() error {
	var err error
	if m.Logo, err = themeRaster(m.Logo, true); err != nil {
		return err
	}
	if len(m.Preview) > 0 {
		if len(m.Preview) > themeMaxPreview || http.DetectContentType(m.Preview) != "image/png" {
			return problem(422, "预览截图需为 160 KiB 内的 PNG")
		}
		if m.Preview, err = themeRaster(m.Preview, false); err != nil || len(m.Preview) > themeMaxPreview {
			return problem(422, "预览截图需为 160 KiB 内的 PNG")
		}
	}
	m.Background, err = themeRaster(m.Background, false)
	return err
}

func unpackTheme(b []byte) (themePackage, themeImages, error) {
	var p themePackage
	var images themeImages
	bad := problem(422, "ZIP 仅接受 theme.json、theme.css、preview.png、logo.png 及一张 login.png 或 login.jpg，不允许目录、链接、加密、重复或超限文件")
	if len(b) > themeMaxArchive || !bytes.HasPrefix(b, []byte("PK\x03\x04")) {
		return p, images, bad
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil || len(z.File) < 1 || len(z.File) > 5 {
		return p, images, bad
	}
	files := map[string][]byte{}
	for _, f := range z.File {
		limit := map[string]int{"theme.css": 1024, "preview.png": themeMaxPreview, "theme.json": themeMaxManifest, "logo.png": themeMaxLogo, "login.png": themeMaxBackground, "login.jpg": themeMaxBackground}[f.Name]
		if limit == 0 || files[f.Name] != nil || f.Flags&1 != 0 || !f.Mode().IsRegular() ||
			f.Method != zip.Store && f.Method != zip.Deflate || f.UncompressedSize64 < 1 ||
			f.UncompressedSize64 > uint64(limit) || f.CompressedSize64 > uint64(len(b)) {
			return p, images, bad
		}
		r, err := f.Open()
		if err != nil {
			return p, images, bad
		}
		data, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
		r.Close()
		if err != nil || uint64(len(data)) != f.UncompressedSize64 {
			return p, images, bad
		}
		if f.Name != "theme.json" && f.Name != "theme.css" {
			mime := http.DetectContentType(data)
			if f.Name == "login.jpg" && mime != "image/jpeg" || f.Name != "login.jpg" && mime != "image/png" {
				return p, images, bad
			}
		}
		files[f.Name] = data
	}
	var manifest themeManifest
	if !decodeThemeJSON(files["theme.json"], &manifest) || manifest.Format != themeFormat || !themeCustomID.MatchString(manifest.Package.ID) || !manifest.Package.valid() {
		return p, images, problem(422, "主题清单、版本、配色或布局绑定无效")
	}
	p = manifest.Package
	if css := files["theme.css"]; css != nil {
		if p.Design == nil {
			p.Design = &themeDesign{}
		}
		if p.Design.Styles != nil {
			return p, images, problem(422, "不能同时指定 theme.css 与 styles")
		}
		if p.Design.Styles, err = themeStyles(css); err != nil {
			return p, images, err
		}
	}
	images = themeImages{Preview: files["preview.png"], Logo: files["logo.png"], Background: files["login.png"]}
	if jpeg := files["login.jpg"]; jpeg != nil {
		if images.Background != nil {
			return p, images, bad
		}
		images.Background = jpeg
	}
	if p.Design != nil && p.Design.Wallpaper == "site" && len(images.Background) == 0 {
		return p, images, problem(422, "全站背景需要上传图片")
	}
	err = images.normalize()
	return p, images, err
}

func packTheme(p themePackage, images themeImages) ([]byte, error) {
	if !themeCustomID.MatchString(p.ID) || !p.valid() {
		return nil, problem(422, "主题包字段无效")
	}
	if p.Design != nil && p.Design.Wallpaper == "site" && len(images.Background) == 0 {
		return nil, problem(422, "全站背景需要上传图片")
	}
	var css []byte
	if p.Design != nil && len(p.Design.Styles) > 0 {
		d := *p.Design
		css = themeCSS(d.Styles)
		d.Styles = nil
		p.Design = &d
	}
	manifest, err := json.MarshalIndent(themeManifest{themeFormat, p}, "", "  ")
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	background := "login.png"
	if http.DetectContentType(images.Background) == "image/jpeg" {
		background = "login.jpg"
	}
	for _, part := range []struct {
		name string
		data []byte
	}{{"theme.json", manifest}, {"theme.css", css}, {"preview.png", images.Preview}, {"logo.png", images.Logo}, {background, images.Background}} {
		if len(part.data) == 0 {
			continue
		}
		w, err := z.Create(part.name)
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(part.data); err != nil {
			return nil, err
		}
	}
	if err = z.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// The market verifies the publisher and host compatibility. Also bind every
// visible palette field to the signed package before accepting its assets.
func themeFromMarket(item market.Package) (themePackage, themeImages, error) {
	var p themePackage
	var images themeImages
	bad := problem(422, "签名主题与清单名称、版本、标识或配色不符")
	if item.Kind != "theme" || item.Theme == nil || !themeCustomID.MatchString(item.ID) {
		return p, images, bad
	}
	v := item.Theme
	p = themePackage{ID: item.ID, Name: item.Name, Version: v.Revision, Light: v.Light, Dark: v.Dark}
	if !p.valid() {
		return p, images, bad
	}
	if v.Bundle == "" {
		return p, images, nil
	}
	data, err := themeBytes(v.Bundle, market.MaxBundleSize)
	if err != nil {
		return p, images, err
	}
	full, images, err := unpackTheme(data)
	if err != nil {
		return p, images, err
	}
	if full.ID != p.ID || full.Version != p.Version || full.Name != p.Name || full.Light != p.Light || full.Dark != p.Dark {
		return p, images, bad
	}
	return full, images, nil
}
