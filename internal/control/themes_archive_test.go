package control

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/market"
)

func sampleTheme(t *testing.T) themePackage {
	t.Helper()
	b, err := os.ReadFile("../../themes/harbor/theme.json")
	var file themeManifest
	if err != nil || !decodeThemeJSON(b, &file) || file.Format != themeFormat || !file.Package.valid() {
		t.Fatalf("invalid sample %v", err)
	}
	return file.Package
}

func themeJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func themePicture(t *testing.T, width int, useJPEG bool) []byte {
	t.Helper()
	var b bytes.Buffer
	pic := image.NewRGBA(image.Rect(0, 0, width, 12))
	pic.Set(0, 0, color.RGBA{R: 120, G: 155, B: 177, A: 255})
	var err error
	if useJPEG {
		err = jpeg.Encode(&b, pic, nil)
	} else {
		err = png.Encode(&b, pic)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestThemeArchiveRejectMalformed(t *testing.T) {
	p := sampleTheme(t)
	manifest := themeJSON(t, themeManifest{themeFormat, p})
	valid := map[string][]byte{"theme.json": []byte(manifest)}
	zipData := func(files map[string][]byte, add string, mode fs.FileMode) []byte {
		t.Helper()
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		appendFile := func(name string, data []byte, m fs.FileMode) {
			h := zip.FileHeader{Name: name, Method: zip.Deflate}
			h.SetMode(m)
			w, err := z.CreateHeader(&h)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = w.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		for name, data := range files {
			appendFile(name, data, 0600)
		}
		if add != "" {
			appendFile(add, themePicture(t, 4, false), mode)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	deny := func(b []byte) {
		t.Helper()
		if _, _, err := unpackTheme(b); err == nil {
			t.Fatal("invalid archive accepted")
		}
	}
	for _, bad := range []string{"../logo.png", "/logo.png", `..\\logo.png`, "assets/logo.png", "LOGO.PNG", "theme.json", "index.html", "script.js", "index.css", "mark.svg", "login.jpg"} {
		deny(zipData(valid, bad, 0600))
	}
	deny(zipData(valid, "logo.png", fs.ModeSymlink|0600))
	deny(zipData(valid, "logo.png", fs.ModeDir|0600))
	deny(zipData(map[string][]byte{"theme.json": bytes.Repeat([]byte(" "), themeMaxManifest+1)}, "", 0))
	deny(zipData(map[string][]byte{"theme.json": []byte(manifest), "logo.png": themePicture(t, 513, false)}, "", 0))
	deny(zipData(map[string][]byte{"theme.json": []byte(manifest), "login.png": themePicture(t, 2049, false)}, "", 0))
	deny(zipData(map[string][]byte{"theme.json": []byte(manifest), "login.png": themePicture(t, 48, false), "login.jpg": themePicture(t, 48, true)}, "", 0))
	deny(zipData(map[string][]byte{"theme.json": []byte(manifest), "logo.png": []byte("<svg/>")}, "", 0))
	deny(zipData(map[string][]byte{"theme.json": []byte(manifest), "logo.png": make([]byte, themeMaxLogo+1)}, "", 0))
	deny(make([]byte, themeMaxArchive+1))
	for _, change := range [][2]string{
		{`"format":`, `"format":"hopaxis.theme.v1","format":`},
		{`"version":1`, `"version":null`},
		{`"layout":`, `"layout":"top","layout":`},
		{`"pages":`, `"Pages":`},
		{`"design":`, `"css":"body{}","design":`},
		{`"login":"港湾网络 · 运维中心"`, `"login":"https://external.invalid"`},
		{`"shape":"square"`, `"shape":"url(bad)"`},
		{`"node_fields":`, `"node_fields":[],"extra":`},
		{`"version","address"`, `"version","version"`},
		{`"target"`, `"__proto__"`},
		{`"summary","addresses"`, `"summary"`},
		{`"entries","summary","help"`, `"entries","summary","summary"`},
		{`"portal":`, `"constructor":`},
		{`#5f389e`, `#ffffff`},
		{`custom-wharf`, `tide`},
	} {
		if !strings.Contains(manifest, change[0]) {
			t.Fatal("unused test case", change)
		}
		deny(zipData(map[string][]byte{"theme.json": []byte(strings.Replace(manifest, change[0], change[1], 1))}, "", 0))
	}
}

func themeFixture(t *testing.T) (webClient, webClient, *Server) {
	t.Helper()
	s, err := Open(Options{Version: "dev", DataDir: t.TempDir(), Password: "testing-credential-2026", Profile: "full"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	guest := testConsole(t, s)
	return guest, guest.login(t), s
}

func TestThemeArchiveLifecycle(t *testing.T) {
	t.Setenv("HOPAXIS_MARKET_SOURCES", "")
	guest, admin, s := themeFixture(t)
	p := sampleTheme(t)
	images := themeImages{Logo: append(themePicture(t, 16, false), []byte("discard-me")...), Background: themePicture(t, 30, true)}
	data, err := packTheme(p, images)
	if err != nil {
		t.Fatal(err)
	}
	post := func(req themeArchiveRequest, code int) []byte {
		t.Helper()
		res, _ := admin.call(t, "POST /themes/archive", themeJSON(t, req), code)
		return res
	}
	guest.call(t, "POST /themes/archive", "{}", 401)
	guest.call(t, "GET /themes/media/"+p.ID, "", 401)
	admin.call(t, "POST /themes", `{"action":"install","id":"tide","revision":1,"revision":1}`, 400)
	admin.call(t, "POST /themes", `{"action":"install","ID":"tide","revision":1}`, 400)
	req := themeArchiveRequest{Action: "preview", Bundle: base64.StdEncoding.EncodeToString(data)}
	var preview struct {
		Package themePackage
		Images  themeImages
		SHA256  string
	}
	if json.Unmarshal(post(req, 200), &preview) != nil || !reflect.DeepEqual(preview.Package, p) || preview.SHA256 != themeDigest(data) || bytes.Contains(preview.Images.Logo, []byte("discard-me")) {
		t.Fatal("preview")
	}
	logoURL := "GET /public/theme/logo/" + themeDigest(preview.Images.Logo)
	bgURL := "GET /public/theme/background/" + themeDigest(preview.Images.Background)
	guest.call(t, logoURL, "", 404)
	req.Action, req.ID, req.Revision = "install", p.ID, 1
	post(req, 409)
	req.SHA256 = preview.SHA256
	post(req, 200)
	post(req, 409)
	guest.call(t, logoURL, "", 404)
	admin.call(t, "GET /themes/media/"+p.ID, "", 200)
	admin.call(t, "POST /themes", themeJSON(t, themeCommand{Revision: 2, Action: "publish", ID: p.ID, Brand: "测试", Layout: "top"}), 200)
	b, _ := guest.call(t, "GET /public/theme", "", 200)
	var pub struct {
		Brand, Layout, Logo, Background string
		Design                          *themeDesign
	}
	if json.Unmarshal(b, &pub) != nil || pub.Brand != "测试" || pub.Layout != "top" || !reflect.DeepEqual(pub.Design, p.Design) ||
		pub.Logo != themeDigest(preview.Images.Logo) || pub.Background != themeDigest(preview.Images.Background) || bytes.Contains(b, []byte(p.ID)) ||
		bytes.Contains(b, []byte("slot")) || bytes.Contains(b, []byte("revision")) {
		t.Fatalf("unexpected public response %s", b)
	}
	for url, mime := range map[string]string{logoURL: "image/png", bgURL: "image/jpeg"} {
		b, r := guest.call(t, url, "", 200)
		if r.Header.Get("Content-Type") != mime || r.Header.Get("X-Content-Type-Options") != "nosniff" || !strings.HasSuffix(url, themeDigest(b)) {
			t.Fatal("invalid media headers or hash")
		}
	}
	guest.call(t, "GET /public/theme/logo/"+pub.Background, "", 404)
	guest.call(t, "GET /public/theme/background/"+pub.Logo, "", 404)
	guest.call(t, "GET /public/theme/logo/"+strings.Repeat("0", 64), "", 404)
	admin.call(t, "POST /apps", `{"revision":1,"action":"disable","id":"themes"}`, 200)
	guest.call(t, logoURL, "", 404)
	admin.call(t, "POST /themes/archive", "{}", 404)
	admin.call(t, "POST /apps", `{"revision":2,"action":"enable","id":"themes"}`, 200)
	guest.call(t, logoURL, "", 200)
	export := themeArchiveRequest{Action: "export", ID: p.ID, Revision: 3}
	var file struct {
		Bundle []byte
		SHA256 string
	}
	if json.Unmarshal(post(export, 200), &file) != nil || file.SHA256 != themeDigest(file.Bundle) {
		t.Fatal("export digest")
	}
	out, pics, err := unpackTheme(file.Bundle)
	if err != nil || out.Brand != "测试" || out.Layout != "top" || !reflect.DeepEqual(p.Design, out.Design) || !bytes.Equal(pics.Logo, preview.Images.Logo) || len(pics.Background) == 0 {
		t.Fatalf("export mismatch %v", err)
	}
	admin.call(t, "POST /themes", `{"revision":3,"action":"reset"}`, 200)
	guest.call(t, logoURL, "", 404)
	admin.call(t, "POST /themes", themeJSON(t, themeCommand{Revision: 4, Action: "uninstall", ID: p.ID}), 200)
	state, err := loadThemes(s.db)
	if err != nil || len(state.Installed) != 0 || len(state.Media) != 0 || state.Design != nil {
		t.Fatalf("uninstall %v", err)
	}
	admin.call(t, "GET /themes/media/"+p.ID, "", 404)
}

func TestThemeSignedMarket(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	source := market.Source{ID: "harbor", Key: hex.EncodeToString(pub)}
	t.Setenv("HOPAXIS_MARKET_SOURCES", themeJSON(t, []market.Source{source}))
	guest, admin, s := themeFixture(t)
	p := sampleTheme(t)
	upload := func(version string, rev int64, wrong bool) string {
		t.Helper()
		z, err := packTheme(p, themeImages{Logo: themePicture(t, 14, false)})
		if err != nil {
			t.Fatal(err)
		}
		m := market.Manifest{Kind: "theme", ID: p.ID, Name: p.Name, Version: version, MinHost: "2.1.0", BeforeHost: "3.0.0", Description: "港湾主题", Theme: &market.Palette{
			Light: p.Light, Dark: p.Dark, Revision: p.Version, Bundle: base64.StdEncoding.EncodeToString(z),
		}}
		if wrong {
			m.Name = "不同名称"
		}
		manifest := []byte(themeJSON(t, m))
		b, err := market.Sign(source.ID, rev, [][]byte{manifest}, key)
		if err != nil {
			t.Fatal(err)
		}
		code := 200
		if wrong {
			code = 422
		}
		admin.call(t, "POST /market/import", themeJSON(t, map[string]any{"revision": rev, "source": source.ID, "bundle": string(b)}), code)
		return themeDigest(manifest)
	}
	upload("1.0.0", 1, true)
	hash := upload("1.0.0", 1, false)
	act := func(cmd themeCommand, code int) {
		t.Helper()
		cmd.ID = p.ID
		admin.call(t, "POST /themes", themeJSON(t, cmd), code)
	}
	act(themeCommand{Revision: 1, Action: "install", Package: &p}, 409)
	act(themeCommand{Revision: 1, Action: "install", SHA256: "bad"}, 409)
	act(themeCommand{Revision: 1, Action: "install", SHA256: hash, Package: &p}, 422)
	act(themeCommand{Revision: 1, Action: "install", SHA256: hash}, 200)
	act(themeCommand{Revision: 2, Action: "publish", Brand: "港湾", Layout: "compact"}, 200)
	p.Version = 2
	p.Design.Login = "欢迎登录"
	act(themeCommand{Revision: 3, Action: "upgrade", Package: &p}, 409)
	newHash := upload("1.1.0", 2, false)
	act(themeCommand{Revision: 3, Action: "upgrade", SHA256: hash}, 409)
	act(themeCommand{Revision: 3, Action: "upgrade", SHA256: newHash}, 200)
	b, _ := guest.call(t, "GET /public/theme", "", 200)
	if !bytes.Contains(b, []byte(p.Design.Login)) || bytes.Contains(b, []byte(newHash)) || bytes.Contains(b, []byte(source.ID)) {
		t.Fatalf("unexpected public data %s", b)
	}
	c, err := loadThemes(s.db)
	if err != nil || c.Origins[p.ID].SHA256 != newHash || c.Origins[p.ID].Fingerprint != source.Fingerprint() || c.Installed[p.ID].Version != 2 {
		t.Fatal("missing signature metadata")
	}
	b, _ = admin.call(t, "POST /themes/archive", themeJSON(t, themeArchiveRequest{Revision: 4, Action: "export", ID: p.ID}), 200)
	var exported struct {
		ID     string
		Bundle []byte
	}
	if json.Unmarshal(b, &exported) != nil || exported.ID == p.ID || !themeCustomID.MatchString(exported.ID) {
		t.Fatal("signed ID in local export")
	}
	out, _, err := unpackTheme(exported.Bundle)
	if err != nil || out.ID != exported.ID || !reflect.DeepEqual(out.Design, p.Design) {
		t.Fatal("invalid local copy")
	}
	act(themeCommand{Revision: 4, Action: "reset"}, 200)
	act(themeCommand{Revision: 5, Action: "uninstall"}, 200)
	act(themeCommand{Revision: 6, Action: "install", Package: &p}, 409)
	act(themeCommand{Revision: 6, Action: "install", SHA256: newHash}, 200)
}

func TestThemeArchiveOverridesAndLimits(t *testing.T) {
	t.Setenv("HOPAXIS_MARKET_SOURCES", "")
	guest, admin, s := themeFixture(t)
	admin.call(t, "POST /themes", strings.Repeat(" ", 8193), 413)
	admin.call(t, "POST /themes/archive", strings.Repeat(" ", (2<<20)+(32<<10)+1), 413)
	admin.call(t, "POST /themes/archive", `{"action":"preview","bundle":"!!"}`, 422)
	admin.call(t, "POST /themes/archive", `{"action":"preview","bundle":"","css":"body{}"}`, 400)
	p := sampleTheme(t)
	install := func(action string, revision int64, images themeImages, want int) {
		t.Helper()
		data, err := packTheme(p, images)
		if err != nil {
			t.Fatal(err)
		}
		cmd := themeArchiveRequest{Action: action, Revision: revision, ID: p.ID, Bundle: base64.StdEncoding.EncodeToString(data), SHA256: themeDigest(data)}
		admin.call(t, "POST /themes/archive", themeJSON(t, cmd), want)
	}
	install("install", 1, themeImages{Logo: themePicture(t, 20, false)}, 200)
	c, err := loadThemes(s.db)
	if err != nil {
		t.Fatal(err)
	}
	logoURL := "GET /public/theme/logo/" + c.Media[p.ID].Logo
	publish := func(revision int64, d *themeDesign, want int) {
		t.Helper()
		cmd := themeCommand{Action: "publish", Revision: revision, ID: p.ID, Brand: "自定义站点", Layout: "top", Design: d}
		admin.call(t, "POST /themes", themeJSON(t, cmd), want)
	}
	publish(2, &themeDesign{RouteFields: []string{"credentials"}}, 422)
	publish(2, &themeDesign{Login: "http://untrusted.invalid"}, 422)
	publish(2, &themeDesign{NodeFields: []string{"version", "version"}}, 422)
	publish(2, &themeDesign{RouteSections: []string{"summary", "topology"}}, 422)
	publish(2, &themeDesign{Pages: map[string]themePalette{"portal": {"#ffffff", "#000000"}}}, 422)
	publish(2, nil, 200)
	guest.call(t, logoURL, "", 200)
	install("upgrade", 3, themeImages{}, 409)
	guest.call(t, logoURL, "", 200)
	p.Version++
	p.Design.Login = "新版本默认值"
	install("upgrade", 3, themeImages{}, 200)
	guest.call(t, logoURL, "", 404)
	c, err = loadThemes(s.db)
	if err != nil || c.Design != nil || c.publishedDesign().Login != p.Design.Login {
		t.Fatal("defaults failed to follow upgrade")
	}
	override := &themeDesign{Login: "本地说明", NodeFields: []string{"version", "last_seen"}}
	publish(4, override, 200)
	p.Version++
	p.Design.Login = "又一版"
	install("upgrade", 5, themeImages{}, 200)
	c, err = loadThemes(s.db)
	if err != nil || c.Revision != 6 || c.Layout != "top" || c.Brand != "自定义站点" || !reflect.DeepEqual(c.publishedDesign(), override) || c.Installed[p.ID].Design.Login != p.Design.Login {
		t.Fatal("upgrade did not preserve the published override")
	}
	b, _ := guest.call(t, "GET /public/theme", "", 200)
	if !bytes.Contains(b, []byte(override.Login)) || bytes.Contains(b, []byte(p.Design.Login)) {
		t.Fatal("unpublished package defaults leaked")
	}
}
