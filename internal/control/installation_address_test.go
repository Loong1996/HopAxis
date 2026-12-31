package control

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestDirectInstallOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		" https://Panel.Example.org:443/ ": "https://panel.example.org",
		"https://192.0.2.4:09800":          "https://192.0.2.4:9800",
		"https://[2001:db8:0:0::5]:9800":   "https://[2001:db8::5]:9800",
		"https://[2001:db8::1]":            "https://[2001:db8::1]",
		"https://controller:9800":          "https://controller:9800",
	} {
		if got := directInstallOrigin(raw); got != want {
			t.Errorf("%q -> %q want %q", raw, got, want)
		}
	}
	for _, raw := range []string{"http://panel.test", "https://", "https://name:pass@panel.test", "https://panel.test/portal",
		"https://panel.test?key=secret", "https://panel.test#admin", "https://panel.test//", "https://panel.test:0",
		"https://localhost:9800", "https://xx.localhost", "https://127.0.0.12", "https://[::1]", "https://[::ffff:127.0.0.1]",
		"https://0.0.0.0", "https://[::]", "https://127.1", "https://0x7f000001", "https://0x7f.0.0.1", "https://[fe80::1%25en0]",
		"https://224.0.0.1", "https://panel.test:65536", "https://panel.test?q", "https://panel.test:8080/path"} {
		if got := directInstallOrigin(raw); got != "" {
			t.Errorf("accepted %q as %q", raw, got)
		}
	}
}

func TestInstallAddressSettings(t *testing.T) {
	opts := Options{DataDir: filepath.Join(t.TempDir(), "controller"), Version: "dev", Password: "testing-credential-2026", Advertise: "https://panel.example.org:9800"}
	start := func() (*Server, webClient) {
		s, err := Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		return s, testConsole(t, s).login(t)
	}
	s, admin := start()
	read := func(path string, rev int64, origin string) {
		t.Helper()
		raw, _ := admin.call(t, "GET /"+path, "", 200)
		if path != "installation-address" {
			var record map[string]json.RawMessage
			if err := json.Unmarshal(raw, &record); err != nil {
				t.Fatal(err)
			}
			raw = record["join_address"]
		}
		var v installAddressView
		if json.Unmarshal(raw, &v) != nil || v.Revision != rev || v.Origin != origin || v.Advertised != opts.Advertise {
			t.Fatalf("%s unexpected address state %s", path, raw)
		}
	}
	update := func(want int, rev int, origin string) {
		t.Helper()
		admin.call(t, "POST /installation-address", fmt.Sprintf(`{"revision":%d,"origin":%q}`, rev, origin), want)
	}
	read("installation-address", 0, "")
	admin.call(t, "POST /installation-address", `{"origin":"https://example.org"}`, 422)
	admin.call(t, "POST /installation-address", `{"revision":0}`, 422)
	admin.call(t, "POST /installation-address", `{"revision":0,"origin":"https://panel.test"}`, 403, func(req *http.Request) { req.Header.Set("Origin", "https://other.test") })
	update(422, 0, "https://127.0.0.1:9800")
	update(422, 0, "https://user:rejected-secret@example.org")
	const custom = "https://[2001:db8::55]:9843"
	update(200, 0, custom+"/")
	update(409, 0, "")
	update(200, 1, custom)
	for _, path := range []string{"installation-config", "ssh-installs", "installation-address"} {
		read(path, 1, custom)
	}
	raw, _ := admin.call(t, "GET /state", "", 200)
	var state struct{ Controller string }
	if json.Unmarshal(raw, &state) != nil || state.Controller != opts.Advertise || strings.Contains(string(raw), custom) {
		t.Fatal("enrollment preference changed controller identity")
	}
	if s.packageView().Settings.PublicURL != "" || strings.Contains(strings.Join(s.trustedOrigins(), ","), custom) {
		t.Fatal("hint changed trusted URLs")
	}
	raw, _ = admin.call(t, "GET /audit", "", 200)
	if !strings.Contains(string(raw), "installation_address") || strings.Contains(string(raw), "rejected-secret") {
		t.Fatal("invalid installation audit")
	}
	s.Close()
	s, admin = start()
	defer s.Close()
	read("installation-config", 1, custom)
	update(200, 1, "")
	read("installation-address", 2, "")
	read("ssh-installs", 2, "")
}
