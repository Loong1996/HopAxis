package control

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/dashboard"
)

func TestSiteNativeConsoleRoot(t *testing.T) {
	s, c := testFactorServer(t)
	root := strings.TrimSuffix(c.base, "/api/v2")
	const marker = "HopAxisMobile/1"
	const private = "private-menu-only-7291"
	fetch := func(method, path, agent, script string) []byte {
		t.Helper()
		req, err := http.NewRequest(method, root+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("User-Agent", agent)
		req.Header.Set("Accept-Encoding", "identity")
		res, err := c.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Cache-Control"), "no-store") ||
			len(res.Cookies()) != 0 || bytes.Contains(data, []byte(private)) {
			t.Fatalf("unsafe routing %s %s %q", method, path, agent)
		}
		if (method == "HEAD") != (len(data) == 0) {
			t.Fatal("GET/HEAD payload mismatch")
		}
		if method == "GET" && !bytes.Contains(data, []byte("/assets/"+script+".js")) {
			t.Fatalf("wrong shell %s: want %s", path, script)
		}
		if slices.Contains(res.Header.Values("Vary"), "User-Agent") {
			t.Fatal("routing varies by user agent")
		}
		if script == "app" {
			if res.Header.Get("X-HopAxis-UI-SHA256") != dashboard.UIFingerprint || !slices.Contains(res.Header.Values("Vary"), "Accept-Encoding") {
				t.Fatal("incorrect console fingerprint or compression variation")
			}
		} else if res.Header.Get("X-HopAxis-UI-SHA256") != "" || bytes.Contains(data, []byte("/assets/app.js")) || bytes.Contains(data, []byte(`href="/admin`)) {
			t.Fatal("public host asserted a console shell or fingerprint")
		}
		if script == "portal" && !strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-src 'self'") {
			t.Fatal("portal challenge CSP")
		}
		return data
	}
	agents := []string{marker, "Browser/1 " + marker, "Browser/1\t" + marker + " Other/1", "Browser/1", "NotHopAxisMobile/1", "HopAxisMobile/11", "HopAxisMobile/1.0", "hopaxismobile/1", "(HopAxisMobile/1)"}
	original := fetch("GET", "/admin", "Browser/1", "app")
	portal := fetch("GET", "/portal", "Browser/1", "portal")
	for _, method := range []string{"GET", "HEAD"} {
		for _, agent := range agents {
			fetch(method, "/admin", agent, "app")
			for _, path := range []string{"/", "/?setup=1", "/?admin=1", "/portal"} {
				body := fetch(method, path, agent, "portal")
				if method == "GET" && !bytes.Equal(body, portal) {
					t.Fatal("portal response changed")
				}
			}
		}
	}
	// An intentionally published site takes precedence for all user agents.
	s.site.active.Store(&siteSnapshot{siteRelease: siteRelease{Site: siteContent{Enabled: true, Pages: []sitePage{{Name: private, Roles: []string{"admin"}}}}}})
	for _, method := range []string{"HEAD", "GET"} {
		for _, agent := range agents {
			fetch(method, "/", agent, "home")
			fetch(method, "/portal", agent, "portal")
			if body := fetch(method, "/admin", agent, "app"); method == "GET" && !bytes.Equal(body, original) {
				t.Fatal("admin shell changed after publishing homepage")
			}
		}
	}
	asMobile := func(r *http.Request) { r.Header.Set("User-Agent", marker) }
	for _, path := range []string{"GET /site", "GET /state", "GET /audit", "GET /backup"} {
		c.call(t, path, "", 401, asMobile)
	}
	admin := c.login(t)
	admin.call(t, "GET /state", "", 200, asMobile)
	admin.call(t, "POST /logout", "{}", 200, asMobile)
	admin.call(t, "GET /state", "", 401, asMobile)
}

func TestSiteLightNeverExposesConsoleAtRoot(t *testing.T) {
	s, err := Open(Options{Version: "dev", DataDir: t.TempDir(), Password: "testing-credential-2026", Profile: "light"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	h := s.Handler()
	for _, method := range []string{"GET", "HEAD"} {
		for _, tc := range []struct {
			path    string
			code    int
			content string
		}{
			{"/", 200, "用户中心暂未开放"}, {"/portal", 404, ""}, {"/admin", 200, "/assets/app.js"},
			{"/setup", 303, ""}, {"/index.html", 404, ""}, {"/admin.html", 404, ""}, {"/admin/", 404, ""},
		} {
			req := httptest.NewRequest(method, tc.path, nil)
			req.Header.Set("User-Agent", "HopAxisMobile/1")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != tc.code || method == "GET" && !strings.Contains(w.Body.String(), tc.content) {
				t.Fatalf("%s %s returned %d %s", method, tc.path, w.Code, w.Body)
			}
			if tc.path == "/setup" && w.Header().Get("Location") != "/admin?setup=1#database" {
				t.Fatal("setup route")
			}
			if tc.path == "/" && (strings.Contains(w.Body.String(), "/admin") || strings.Contains(w.Body.String(), "/assets/app.js") ||
				w.Header().Get("X-HopAxis-UI-SHA256") != "" || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") ||
				method == "HEAD" && w.Body.Len() != 0) {
				t.Fatal("unsafe disabled portal")
			}
		}
	}
}

// A profile change must take effect without a restart, even in an existing
// administrator's browser. A hidden menu is not an app permission.
func TestSitePortalFollowsActivation(t *testing.T) {
	s, err := Open(Options{Version: "dev", DataDir: t.TempDir(), Password: "testing-credential-2026", Profile: "light"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	admin := testConsole(t, s).login(t)
	h := s.Handler()
	check := func(wantPortal bool) {
		t.Helper()
		for _, path := range []string{"/", "/portal", "/admin"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.AddCookie(admin.cookie)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			wantCode, wantBody := http.StatusOK, "/assets/portal.js"
			switch {
			case path == "/admin":
				wantBody = "/assets/app.js"
			case !wantPortal && path == "/portal":
				wantCode, wantBody = http.StatusNotFound, "此页面尚未启用"
			case !wantPortal:
				wantBody = "用户中心暂未开放"
			}
			if rec.Code != wantCode || !strings.Contains(rec.Body.String(), wantBody) ||
				(path != "/admin" && strings.Contains(rec.Body.String(), "/assets/app.js")) {
				t.Fatalf("route %s with portal %v returned %d, expected %d and %q", path, wantPortal, rec.Code, wantCode, wantBody)
			}
		}
	}
	check(false)
	admin.call(t, "POST /apps", `{"id":"commerce","action":"install","revision":1}`, 200)
	check(false)
	admin.call(t, "POST /apps", `{"id":"commerce","action":"enable","revision":2}`, 200)
	check(true)
	admin.call(t, "POST /apps", `{"action":"menu","hidden":["commerce"],"revision":3}`, 200)
	check(true)
	admin.call(t, "POST /apps", `{"id":"commerce","action":"disable","revision":4}`, 200)
	check(false)
}
