package control

import (
	"bytes"
	"io"
	"net/http"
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
	fetch := func(method, path, agent string, console, vary bool) []byte {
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
			t.Fatalf("unsafe native routing %s %s %q", method, path, agent)
		}
		if (method == "HEAD") != (len(data) == 0) {
			t.Fatal("GET/HEAD payload mismatch")
		}
		if vary && !slices.Contains(res.Header.Values("Vary"), "User-Agent") {
			t.Fatal("cache may mix homepage and console")
		}
		if console {
			if res.Header.Get("X-HopAxis-UI-SHA256") != dashboard.UIFingerprint || !slices.Contains(res.Header.Values("Vary"), "Accept-Encoding") {
				t.Fatal("incorrect console fingerprint or compression variation")
			}
		} else if res.Header.Get("X-HopAxis-UI-SHA256") != "" {
			t.Fatal("homepage asserted a console fingerprint")
		}
		return data
	}
	original := fetch("GET", "/", "Browser/1", true, false)
	fetch("HEAD", "/", marker, true, false)
	// The homepage and navigation metadata normally come from publication.
	// Test the transport independently of editing and approval.
	s.site.active.Store(&siteSnapshot{siteRelease: siteRelease{Site: siteContent{Enabled: true, Pages: []sitePage{{Name: private, Roles: []string{"admin"}}}}}})
	for _, method := range []string{"HEAD", "GET"} {
		for _, agent := range []string{marker, "Browser/1 " + marker, "Browser/1\t" + marker + " Other/1"} {
			data := fetch(method, "/", agent, true, true)
			if method == "GET" && !bytes.Equal(data, original) {
				t.Fatal("native console body changed")
			}
		}
		for _, agent := range []string{"Browser/1", "NotHopAxisMobile/1", "HopAxisMobile/11", "HopAxisMobile/1.0", "hopaxismobile/1", "(HopAxisMobile/1)"} {
			if bytes.Equal(fetch(method, "/", agent, false, true), original) {
				t.Fatal("public user received console")
			}
		}
		fetch(method, "/admin", "Browser/1", true, false)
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
