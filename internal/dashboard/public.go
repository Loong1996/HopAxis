package dashboard

import "net/http"

// The controller resolves the public slug and checks current publication
// before serving this shell. It cannot select arbitrary embedded files.
func Monitor(w http.ResponseWriter, r *http.Request) {
	servePublic(w, r, "monitor.html", false)
}
func servePublic(w http.ResponseWriter, r *http.Request, file string, frame bool) {
	h := w.Header()
	h.Set("Cache-Control", "private, no-store, max-age=0")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	csp := "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'"
	if frame {
		csp += "; frame-src 'self'"
	}
	h.Set("Content-Security-Policy", csp)
	b, e := bundle.ReadFile(file)
	if e != nil {
		http.NotFound(w, r)
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	if r.Method != http.MethodHead {
		_, _ = w.Write(b)
	}
}

// PortalUnavailable keeps the public landing page available on light
// controllers without enabling commerce or advertising an admin sign-in.
func PortalUnavailable(w http.ResponseWriter, r *http.Request) {
	servePublic(w, r, "closed.html", false)
}

func Homepage(w http.ResponseWriter, r *http.Request) {
	servePublic(w, r, "home.html", true)
}
