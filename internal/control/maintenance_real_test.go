package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/node"
)

func TestLifecycleRealNode(t *testing.T) {
	t.Setenv("HOPAXIS_WG_FILE", "")
	s, _ := fixture(t)
	c := testConsole(t, s).login(t)
	old := strings.TrimSuffix(c.base, "/api/v2")
	dir := t.TempDir()
	token, err := s.registration("a", false)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "join")
	if err = os.WriteFile(path, []byte(token["token"].(string)), 0600); err != nil {
		t.Fatal(err)
	}
	var reconnected atomic.Int32
	h := s.Handler()
	alt := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/node/exchange" || r.URL.Path == "/api/v2/node/pulse" {
			reconnected.Add(1)
		}
		h.ServeHTTP(w, r)
	}))
	alt.TLS = testTLSConfig(t, s)
	alt.StartTLS()
	defer alt.Close()
	wrong := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("pin failure must precede any HTTP request") }))
	defer wrong.Close()
	t.Setenv("HOPAXIS_MANAGEMENT_ORIGINS", wrong.URL+","+alt.URL)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- node.Run(ctx, node.Options{ID: "a", Controller: old, Fingerprint: s.Fingerprint(), TokenFile: path, Version: "v2.4.0", Driver: driver.Options{DataDir: dir}})
	}()
	defer func() {
		cancel()
		if e := <-done; e != nil {
			t.Error(e)
		}
	}()
	wait := func(label string, ok func() bool) {
		t.Helper()
		end := time.Now().Add(24 * time.Second)
		for time.Now().Before(end) {
			if ok() {
				return
			}
			time.Sleep(150 * time.Millisecond)
		}
		t.Fatal(label)
	}
	current := func() originView {
		b, _ := c.call(t, "GET /maintenance/origin/a", "", 200)
		var v originView
		if e := json.Unmarshal(b, &v); e != nil {
			t.Fatal(e)
		}
		return v
	}
	wait("initial authenticated report", func() bool { return current().Block == "" })
	for _, url := range []string{wrong.URL, alt.URL} {
		lifecyclePost(t, c, "/maintenance/origin/a", map[string]any{"address": url, "review": current().Review}, 200)
		wait("address receipt", func() bool {
			v := current()
			if url == wrong.URL {
				return strings.Contains(v.State, "探测失败")
			}
			return v.State == "已确认回连" && reconnected.Load() > 0
		})
	}
	removal := func() removalView {
		b, _ := c.call(t, "GET /maintenance/removal/a", "", 200)
		var v removalView
		if e := json.Unmarshal(b, &v); e != nil {
			t.Fatal(e)
		}
		return v
	}
	v := removal()
	if v.Action != "cleanup" {
		t.Fatal(v)
	}
	lifecyclePost(t, c, "/maintenance/removal/a", map[string]any{"action": "cleanup", "review": v.Review, "confirm_id": "a"}, 200)
	wait("node cleanup receipt", func() bool { return removal().Action == "remove" })
}

func TestLifecycleBrowser(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_LIFECYCLE_UI") != "1" {
		t.Skip("requires local WebKit")
	}
	s, _ := fixture(t)
	c := testConsole(t, s).login(t)
	s.options.UpdateDir = t.TempDir()
	source := filepath.Join(s.options.UpdateDir, "v2.3.0")
	if e := os.Mkdir(source, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(source, "SHA256SUMS"), []byte("offline"), 0600); e != nil {
		t.Fatal(e)
	}
	origin := strings.TrimSuffix(c.base, "/api/v2")
	t.Setenv("HOPAXIS_MANAGEMENT_ORIGINS", origin)
	a := join(t, s, "a")
	lifecycleBeat(t, s, a, "v2.4.0", nil)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "-c", selfBrowserStart+`
    page.set_viewport_size(dict(width=390,height=844))
    def click(action):
        loc('[data-do="'+action+'"]').first.click()
    def check():
        assert page.evaluate("document.documentElement.scrollWidth<=window.innerWidth")
    page.goto(origin+'/admin#maintenance',wait_until='networkidle')
    click('host-origin')
    expect(loc('#sheet [name=address]')).to_have_value(origin)
    check()
    click('back')
    click('host-removal')
    expect(loc('#sheet')).to_contain_text("在线清理")
    click('back')
    loc('[data-do=maintain][data-id=upgrade]').click()
    expect(loc('#sheet [name=size]')).to_have_count(0)
    loc('#sheet [name=deployment]').select_option('waves')
    expect(loc('#sheet [name=size]')).to_have_value("5")
    expect(loc('#sheet [name=interval]')).to_have_value("15")
    click('back')
    page.goto(origin+'/admin#updates')
    click('history-page')
    click('history-panel')
    click('history-node')
    loc('#sheet [type=submit]').click()
    expect(loc('#sheet')).to_contain_text("可提交回退")
    check()
    click('history-wave')
    expect(loc('#sheet [name=version]')).to_have_value("v2.3.0")
    expect(loc('#sheet [name=version]')).not_to_be_editable()
    expect(loc('#sheet [name=deployment]')).to_have_count(0)
    expect(loc('#sheet [name=size]')).to_have_value("5")
    expect(loc('#sheet [name=password]')).to_be_visible()
    expect(loc('#sheet [name=confirm]')).not_to_be_checked()
    click('back')
    page.goto(origin+'/admin#handoff')
    click('pair-status')
    click('pair-issue')
    loc('#sheet [name=password]').fill('testing-credential-2026')
    loc('#sheet [name=confirm]').check()
    loc('#sheet [type=submit]').click()
    expect(loc('#pair-code')).to_be_visible()
    assert '--migration-code-file' in loc('#pair-receive').input_value()
    assert loc('#pair-code').input_value() not in loc('#pair-receive').input_value()
    check()
    browser.close()
`)
	cmd.Stdin = strings.NewReader(requestJSON(t, []string{origin, c.cookie.Value, "test"}))
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("%v %s", e, out)
	}
}
