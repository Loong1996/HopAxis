package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDashboard(t *testing.T) {
	for _, tt := range []struct {
		method, url string
		status      int
		mime        string
	}{
		{"GET", "/", 200, "text/html"},
		{"GET", "/admin", 200, "text/html"},
		{"HEAD", "/admin", 200, "text/html"},
		{"GET", "/portal", 200, "text/html"},
		{"GET", "/index.html", 404, ""},
		{"GET", "/admin.html", 404, ""},
		{"POST", "/admin", 405, ""},
		{"HEAD", "/", 200, "text/html"},
		{"GET", "/assets/app.js", 200, "javascript"},
		{"GET", "/assets/style.css", 200, "text/css"},
		{"GET", "/assets/logo.svg", 200, "image/svg+xml"},
		{"GET", "/assets/", 404, ""},
		{"GET", "/assets/%2e%2e/index.html", 404, ""},
		{"GET", "/api/v2/unknown", 404, ""},
		{"GET", "/dashboard.go", 404, ""},
		{"POST", "/", 405, ""},
	} {
		t.Run(tt.method+" "+tt.url, func(t *testing.T) {
			rec := httptest.NewRecorder()
			Handler().ServeHTTP(rec, httptest.NewRequest(tt.method, tt.url, nil))
			if rec.Code != tt.status || !strings.Contains(rec.Header().Get("Content-Type"), tt.mime) {
				t.Fatalf("response %d %v", rec.Code, rec.Header())
			}
			csp := rec.Header().Get("Content-Security-Policy")
			if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-inline") || rec.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(rec.Header())
			}
			if tt.method == http.MethodHead && rec.Body.Len() != 0 {
				t.Fatal("body on HEAD")
			}
		})
	}
}
