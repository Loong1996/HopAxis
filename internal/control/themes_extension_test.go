package control

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"testing"
)

func TestThemeAppearanceAccounts(t *testing.T) {
	guest, admin, s := themeFixture(t)
	alice, _ := bulletinUser(t, s, guest, "alice@example.test")
	bob, _ := bulletinUser(t, s, guest, "bob@example.test")
	guest.call(t, "GET /appearance", "", 401)
	guest.call(t, "GET /portal/appearance", "", 401)
	admin.call(t, "GET /portal/appearance", "", 401)
	alice.call(t, "GET /appearance", "", 401)
	load := func(client webClient, path string) themePreferences {
		t.Helper()
		raw, _ := client.call(t, "GET "+path, "", 200)
		var prefs themePreferences
		if json.Unmarshal(raw, &prefs) != nil || prefs.Motion != "system" || prefs.Revision != 1 {
			t.Fatal(string(raw))
		}
		return prefs
	}
	a := load(alice, "/portal/appearance")
	a.Motion = "off"
	b := themeJSON(t, a)
	alice.call(t, "POST /portal/appearance", b, 200)
	alice.call(t, "POST /portal/appearance", b, 409)
	bob.call(t, "POST /portal/appearance", b, 409)
	load(bob, "/portal/appearance")
	a.Nodes = "cards"
	alice.call(t, "POST /portal/appearance", themeJSON(t, a), 422)
	a = load(admin, "/appearance")
	a.Motion = "off"
	a.Nodes = "cards"
	a.Columns = &themeColumns{Order: []string{"port", "usage", "template", "target", "rate", "owner", "groups", "quota"}, Hidden: []string{"quota"}, Widths: map[string]int{"target": 300, "port": 105}}
	b = themeJSON(t, a)
	for _, invalid := range []string{
		strings.Replace(b, "300", "601", 1), strings.Replace(b, "105", "80", 1), strings.Replace(b, "quota", "actions", 1),
		strings.Replace(b, "owner", "rate", 1), strings.Replace(b, "cards", "url", 1), strings.Replace(b, "off", "yes", 1),
	} {
		admin.call(t, "POST /appearance", invalid, 422)
	}
	admin.call(t, "POST /appearance", b, 200)
	admin.call(t, "POST /appearance", b, 409)
	admin.call(t, "POST /appearance", b, 403, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })
	rec := httptest.NewRecorder()
	s.themeStateHeader(rec, principal{scope: "read"})
	if rec.Header().Get("X-HopAxis-Appearance") != "" {
		t.Fatal("API key received a browser preference")
	}
	s.themeStateHeader(rec, principal{scope: "admin"})
	got := rec.Header().Get("X-HopAxis-Appearance")
	var saved themePreferences
	a.Revision++
	if json.Unmarshal([]byte(got), &saved) != nil || !reflect.DeepEqual(a, saved) {
		t.Fatalf("unexpected preferences %s", got)
	}
	admin.call(t, "POST /apps", `{"revision":1,"action":"disable","id":"themes"}`, 200)
	raw, _ := alice.call(t, "GET /portal/appearance", "", 200)
	if !strings.Contains(string(raw), `"motion":"off"`) {
		t.Fatal(string(raw))
	}
}

func TestThemeTemplatesStylesAndPrivatePreview(t *testing.T) {
	guest, admin, _ := themeFixture(t)
	p := sampleTheme(t)
	p.Layout = "xboard"
	d := p.Design
	d.Wallpaper, d.Effects = "site", "both"
	d.Template = map[string]string{"console": "wide", "login": "split", "pay": "stack", "portal": "columns", "status": "stack"}
	d.Styles = map[string]int{"pad": 22, "gap": 14, "rail": 215, "radius": 8}
	images := themeImages{Logo: themePicture(t, 8, false), Background: themePicture(t, 25, true), Preview: themePicture(t, 99, false)}
	if _, err := packTheme(p, themeImages{}); err == nil {
		t.Fatal("site wallpaper requires a raster")
	}
	raw, err := packTheme(p, images)
	if err != nil || !bytes.Contains(raw, []byte("theme.css")) {
		t.Fatal(err)
	}
	copy, pixels, err := unpackTheme(raw)
	if err != nil || !reflect.DeepEqual(copy, p) || !bytes.Equal(pixels.Preview, images.Preview) {
		t.Fatal(err)
	}
	for _, css := range []string{"body{}", "@import 'theme';", ":root { --ha-rail: url(https://example.test); }", ":root{--ha-gap:8px}",
		":root{--ha-gap:10px;--ha-gap:12px}", ":root{--ha-pad:17px !important}", ":root{display:none}", ":root{--ha-radius:5px}html{}",
		":root{--ha-rail:260px;/*extra*/}", ":root{--ha-radius:0px}", ":root{--ha-pad:16em}"} {
		if _, err := themeStyles([]byte(css)); err == nil {
			t.Fatal("accepted invalid CSS", css)
		}
	}
	for _, bad := range []themeDesign{
		{Template: map[string]string{"login": "hide"}}, {Template: map[string]string{"unknown": "split"}},
		{Styles: map[string]int{"display": 1}}, {Effects: "fly"}, {Effects: "drift"}, {Wallpaper: "https://example.test/bg"},
	} {
		if bad.valid() {
			t.Fatal("accepted invalid design", bad)
		}
	}
	request := themeArchiveRequest{Action: "preview", Package: &p, Preview: base64.StdEncoding.EncodeToString(images.Preview), Background: base64.StdEncoding.EncodeToString(images.Background)}
	res, _ := admin.call(t, "POST /themes/archive", themeJSON(t, request), 200)
	var result struct {
		SHA256 string
		Images themeImages
	}
	if err = json.Unmarshal(res, &result); err != nil || len(result.Images.Preview) == 0 {
		t.Fatal("preview missing")
	}
	request.Action, request.ID, request.SHA256, request.Revision = "install", p.ID, result.SHA256, 1
	admin.call(t, "POST /themes/archive", themeJSON(t, request), 200)
	admin.call(t, "POST /themes", themeJSON(t, themeCommand{Action: "publish", Revision: 2, ID: p.ID, Layout: p.Layout, Brand: p.Brand}), 200)
	pub, _ := guest.call(t, "GET /public/theme", "", 200)
	if !bytes.Contains(pub, []byte(`"wallpaper":"site"`)) || bytes.Contains(pub, []byte("preview")) || bytes.Contains(pub, []byte(themeDigest(result.Images.Preview))) {
		t.Fatal(string(pub))
	}
	guest.call(t, "GET /public/theme/preview/"+themeDigest(result.Images.Preview), "", 404)
	guest.call(t, "GET /themes/media/"+p.ID, "", 401)
}

type themeTransport func(*http.Request) (*http.Response, error)

func (f themeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestThemeDirectLink(t *testing.T) {
	guest, admin, s := themeFixture(t)
	svc := newMarketService(s)
	p := sampleTheme(t)
	blob, err := packTheme(p, themeImages{})
	if err != nil {
		t.Fatal(err)
	}
	pin := themeDigest(blob)
	const addr = "https://themes.example.test/harbor.zip"
	for _, bad := range []string{"http://themes.example.test/harbor.zip", addr + "?secret", addr + "#hash", "https://localhost/a.zip", "https://127.0.0.1/a.zip", "https://user@a.test/a.zip", "https://a.test/../a.zip", "https://a.test:444/a.zip"} {
		t.Setenv("HOPAXIS_THEME_LINKS", themeJSON(t, []themeLink{{bad, pin}}))
		if _, err := trustedThemeLinks(); err == nil {
			t.Fatal("accepted URL", bad)
		}
	}
	for _, bad := range []string{"127.0.0.1", "10.0.0.1", "100.65.64.3", "169.254.169.254", "::1", "::ffff:192.168.0.1", "fc00::1", "2001:db8::1234", "64:ff9b::a00:1", "192.0.2.9"} {
		if themePublicIP(netip.MustParseAddr(bad)) {
			t.Fatal("accepted address", bad)
		}
	}
	t.Setenv("HOPAXIS_THEME_LINKS", themeJSON(t, []themeLink{{addr, pin}}))
	guest.call(t, "GET /themes/link", "", 401)
	guest.call(t, "POST /themes/link", "{}", 401)
	admin.call(t, "GET /themes/link", "", 200)
	admin.call(t, "POST /themes/link", `{"url":"https://unknown.example.test/file.zip","action":"preview"}`, 422)
	body, code := blob, 200
	count := 0
	transport := themeTransport(func(r *http.Request) (*http.Response, error) {
		count++
		if r.URL.String() != addr || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Method != "GET" {
			t.Fatal("invalid outbound request")
		}
		return &http.Response{StatusCode: code, Header: http.Header{"Location": []string{"https://other.example.test/"}}, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}, nil
	})
	cmd := themeLinkRequest{URL: addr, Action: "preview"}
	run := func(want bool) {
		t.Helper()
		r := httptest.NewRequest("POST", "/themes/link", strings.NewReader(themeJSON(t, cmd)))
		r.Header.Set("Cookie", "sensitive")
		r.Header.Set("Authorization", "sensitive")
		_, err := svc.themeLink(r, transport)
		if want != (err == nil) {
			t.Fatal(err)
		}
	}
	run(true)
	c, _ := loadThemes(s.db)
	if len(c.Installed) != 0 {
		t.Fatal("preview changed configuration")
	}
	cmd.ID, cmd.SHA256, cmd.Revision, cmd.Action = p.ID, pin, 1, "install"
	code = 302
	run(false)
	if count != 2 {
		t.Fatal("followed redirect")
	}
	code = 200
	body = []byte("bad digest")
	run(false)
	body = make([]byte, themeMaxArchive+1)
	run(false)
	body = blob
	run(true)
	c, _ = loadThemes(s.db)
	if c.Active != "" || c.Revision != 2 || c.Installed[p.ID].Version != p.Version {
		t.Fatal("installation failed")
	}
}
