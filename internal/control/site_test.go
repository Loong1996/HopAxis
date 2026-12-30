package control

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestSiteHostnamePolicy(t *testing.T) {
	for _, raw := range []string{"http://docs.example.org", "https://0x7f.0.0.1/", "https://192.168.1.2", "https://example.internal", "https://foo.local", "https://example.org:8443/", "https://home.example.org/", "https://advertised.example.org/", "https://a.example.org/\\x", "https://a.example.org/#", "https://user:pass@a.example.org", "https://a.example.org/?", "https://[::1]", "https://a.example.org./", "javascript:foo()", "https://a.example.org#fragment"} {
		if _, err := siteLinkURL(raw, "Home.Example.org.:80", "https://advertised.example.org:1200"); err == nil {
			t.Fatalf("unsafe link %q", raw)
		}
	}
	if _, err := siteLinkURL("https://docs.example.org:443/guide", "home.example.org", ""); err != nil {
		t.Fatal(err)
	}
}
func TestSiteSessionsAndRetention(t *testing.T) {
	s, c := testFactorServer(t)
	admin, other := c.login(t), c.login(t)
	d, err := loadSite(s.db)
	if err != nil {
		t.Fatal(err)
	}
	site := d.Draft
	site.Enabled = true
	site.Pages = []sitePage{{"guide", "guide", "window", "globe", []string{"public", "observer"}, "https://support.example.org"}}
	site.Body.Source = `<strong>hello</strong><script>mistake()</script><a href="https://n.example.org/account">guide</a>`
	payload := func(value any) string {
		b, e := json.Marshal(value)
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	proof := func(v siteAction) string {
		v.Action = "preview"
		b, _ := admin.call(t, "POST /site", payload(v), 200)
		var r siteAction
		if json.Unmarshal(b, &r) != nil || r.Proof == "" {
			t.Fatal("missing proof")
		}
		return r.Proof
	}
	for i := uint64(0); i < 12; i++ {
		site.Title = fmt.Sprintf("edition %d", i)
		cmd := siteAction{Version: i, Site: site, Action: "publish"}
		cmd.Proof = proof(cmd)
		if i == 0 {
			other.call(t, "POST /site", payload(cmd), 409)
			tampered := cmd
			tampered.Site.Title = "hidden change"
			admin.call(t, "POST /site", payload(tampered), 409)
		}
		admin.call(t, "POST /site", payload(cmd), 200)
		admin.call(t, "POST /site", payload(cmd), 409)
	}
	page, _ := c.call(t, "GET /public/home", "", 200)
	if !strings.Contains(string(page), "hello") || strings.Contains(string(page), "example.org") || strings.Contains(string(page), "mistake()") || strings.Contains(string(page), "observer") {
		t.Fatal("exposed draft or navigation")
	}
	if len(s.siteMenu("admin")) != 0 || len(s.siteMenu("observer")) != 1 {
		t.Fatal("wrong audience")
	}
	h, e := loadSite(s.db)
	if e != nil || len(h.Published) != 10 || h.Published[9].Number != 3 {
		t.Fatal(e)
	}
	admin.call(t, "POST /site", `{"action":"preview","version":12,"from":2}`, 409)
	back := siteAction{Version: 12, Action: "publish", From: 3}
	back.Proof = proof(back)
	admin.call(t, "POST /site", payload(back), 200)
	var restarted siteRuntime
	if e := restarted.load(s.db); e != nil || !reflect.DeepEqual(restarted.active.Load(), s.site.active.Load()) || restarted.active.Load().home.Title != "edition 2" {
		t.Fatal("restart inconsistent")
	}
	for _, roles := range [][]string{{}, {"member"}, {"admin", "admin"}, {"user"}} {
		site.Pages[0].Roles = roles
		if _, err := site.project("", ""); err == nil {
			t.Fatal("accepted roles", roles)
		}
	}
}
