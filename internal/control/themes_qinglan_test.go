package control

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestThemeQinglanPublication(t *testing.T) {
	s, err := Open(Options{Version: "dev", DataDir: t.TempDir(), Password: "testing-credential-2026", Profile: "full"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	guest := testConsole(t, s)
	admin := guest.login(t)
	published := func(want string) {
		t.Helper()
		raw, res := guest.call(t, "GET /public/theme", "", 200)
		if marker := res.Header.Get("X-HopAxis-Default-Theme"); (want == "" && marker != "qinglan") || (want != "" && marker != "") {
			t.Fatalf("unexpected default marker %q for %q", marker, want)
		}
		if want == "" && strings.TrimSpace(string(raw)) != "{}" {
			t.Fatalf("legacy clients should receive an empty object: %s", raw)
		}
		var v struct {
			Layout string
			Design *themeDesign
		}
		if err := json.Unmarshal(raw, &v); err != nil || v.Layout != want {
			t.Fatalf("theme %s: %v", raw, err)
		}
		if want == "qinglan" && (v.Design == nil || v.Design.Template["login"] != "split" || v.Design.Template["console"] != "wide") {
			t.Fatalf("incomplete design: %s", raw)
		}
	}
	published("")
	defaults, _ := admin.call(t, "GET /themes", "", 200)
	var initial struct {
		Default   string                  `json:"default_theme"`
		Revision  int64                   `json:"revision"`
		Active    string                  `json:"active"`
		Installed map[string]themePackage `json:"installed"`
	}
	if err := json.Unmarshal(defaults, &initial); err != nil || initial.Default != "qinglan" || initial.Active != "" || initial.Revision != 1 || len(initial.Installed) != 0 {
		t.Fatalf("mutated defaults: %s", defaults)
	}
	// Installing does not supersede a site administrator's existing layout.
	admin.call(t, "POST /themes", `{"revision":1,"action":"install","id":"xboard"}`, 200)
	admin.call(t, "POST /themes", `{"revision":2,"action":"publish","id":"xboard","brand":"Sky","layout":"xboard"}`, 200)
	admin.call(t, "POST /themes", `{"revision":3,"action":"install","id":"qinglan"}`, 200)
	published("xboard")
	admin.call(t, "POST /themes", `{"revision":4,"action":"publish","id":"qinglan","brand":"青岚渡","layout":"qinglan"}`, 200)
	published("qinglan")
	admin.call(t, "POST /themes", `{"revision":5,"action":"uninstall","id":"qinglan"}`, 409)
	admin.call(t, "POST /themes", `{"revision":5,"action":"reset"}`, 200)
	published("")
	admin.call(t, "POST /themes", `{"revision":6,"action":"uninstall","id":"qinglan"}`, 200)
	cfg, err := loadThemes(s.db)
	if err != nil || cfg.Layout != "classic" || len(cfg.Installed) != 1 || cfg.Installed["xboard"].Brand != "" || cfg.Installed["xboard"].Layout != "xboard" {
		t.Fatalf("lost existing setup: %+v %v", cfg, err)
	}
}
