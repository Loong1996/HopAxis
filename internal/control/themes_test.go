package control

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestThemeMarket(t *testing.T) {
	s, err := Open(Options{Version: "dev", DataDir: t.TempDir(), Password: "testing-credential-2026", Profile: "full"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	guest := testConsole(t, s)
	guest.call(t, "GET /themes", "", 401)
	guest.call(t, "POST /themes", "{}", 401)
	admin := guest.login(t)
	public := func(want string) {
		t.Helper()
		raw, _ := guest.call(t, "GET /public/theme", "", 200)
		var v map[string]string
		if err := json.Unmarshal(raw, &v); err != nil || v["brand"] != want || (want == "" && len(v) != 0) || (want != "" && len(v) != 4) {
			t.Fatalf("public theme = %s", raw)
		}
	}
	public("")
	raw, _ := admin.call(t, "GET /themes", "", 200)
	var initial struct {
		Catalog []themePackage `json:"catalog"`
	}
	if json.Unmarshal(raw, &initial) != nil || len(initial.Catalog) < 3 {
		t.Fatal(string(raw))
	}
	for _, p := range initial.Catalog {
		if !p.valid() {
			t.Fatal("unreadable catalog color", p.ID)
		}
	}
	cmd := func(body string, code int) {
		t.Helper()
		admin.call(t, "POST /themes", body, code)
	}
	cmd(`{"revision":1,"action":"install","id":"tide"}`, 200)
	cmd(`{"revision":1,"action":"install","id":"iris"}`, 409)
	cmd(`{"revision":2,"action":"publish","id":"tide","brand":"<img>","layout":"classic"}`, 422)
	cmd(`{"revision":2,"action":"publish","id":"tide","brand":"测试","layout":"url(bad)"}`, 422)
	public("")
	const custom = `{"id":"custom-sea","version":1,"name":"海岸","light":"#0750aa","dark":"#9ccaff"}`
	install := func(p string, code int) {
		t.Helper()
		cmd(fmt.Sprintf(`{"revision":2,"action":"install","id":"custom-sea","package":%s}`, p), code)
	}
	install(strings.Replace(custom, "#0750aa", "#ffffff", 1), 422)
	install(strings.Replace(custom, "#9ccaff", "url(bad)", 1), 422)
	install(strings.Replace(custom, "海岸", "<script>", 1), 422)
	install(strings.Replace(custom, "{", `{"css":"x",`, 1), 400)
	install(custom, 200)
	cmd(`{"revision":3,"action":"publish","id":"custom-sea","brand":"海岸","layout":"top"}`, 200)
	public("海岸")
	cmd(`{"revision":4,"action":"uninstall","id":"custom-sea"}`, 409)
	upgrade := `{"revision":4,"action":"upgrade","id":"custom-sea","package":` + custom + `}`
	cmd(upgrade, 409)
	cmd(strings.NewReplacer(`"version":1`, `"version":2`, "#0750aa", "#005c59").Replace(upgrade), 200)
	c, err := loadThemes(s.db)
	if err != nil || c.Revision != 5 || c.Installed[c.Active].Version != 2 || c.Layout != "top" {
		t.Fatalf("theme state %+v %v", c, err)
	}
	raw, _ = guest.call(t, "GET /public/theme", "", 200)
	if !strings.Contains(string(raw), "#005c59") {
		t.Fatal(string(raw))
	}
	admin.call(t, "POST /apps", `{"revision":1,"action":"disable","id":"themes"}`, 200)
	admin.call(t, "GET /themes", "", 404)
	public("")
	admin.call(t, "POST /apps", `{"revision":2,"action":"enable","id":"themes"}`, 200)
	public("海岸")
	cmd(`{"revision":5,"action":"reset"}`, 200)
	cmd(`{"revision":6,"action":"uninstall","id":"custom-sea"}`, 200)
	public("")
}
