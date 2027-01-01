// Package dashboard serves HopAxis's embedded control console.
package dashboard

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed *.html assets
var bundle embed.FS

// UIFingerprint binds the native client bundle to the exact console files.
var UIFingerprint = func() string {
	names := []string{"index.html"}
	err := fs.WalkDir(bundle, "assets", func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !d.IsDir() && slices.Contains([]string{".js", ".css", ".svg"}, path.Ext(p)) {
			names = append(names, p)
		}
		return nil
	})
	if err != nil {
		panic(err)
	}
	slices.Sort(names)
	digest := sha256.New()
	for _, p := range names {
		raw, e := bundle.ReadFile(p)
		if e != nil {
			panic(e)
		}
		fmt.Fprintf(digest, "%x  %s\n", sha256.Sum256(raw), p)
	}
	return fmt.Sprintf("%x", digest.Sum(nil))
}()

// Handler serves only the console and its embedded assets. Never cache
// assets because their filenames are stable across in-place upgrades.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Cache-Control", "no-store")
		header.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
		if r.URL.Path == "/" || r.URL.Path == "/portal" {
			// The isolated challenge has a separate sandboxed response policy.
			header.Set("Content-Security-Policy", header.Get("Content-Security-Policy")+"; frame-src 'self'")
		}
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("X-Frame-Options", "DENY")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			header.Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case r.URL.Path == "/" || r.URL.Path == "/portal":
			name = "portal.html"
		case r.URL.Path == "/pay" || r.URL.Path == "/status":
			name += ".html"
		case r.URL.Path == "/admin":
			name = "index.html"
			header.Set("X-HopAxis-UI-SHA256", UIFingerprint)
		case !strings.HasPrefix(r.URL.Path, "/assets/") || !fs.ValidPath(name):
			http.NotFound(w, r)
			return
		}
		file, err := bundle.ReadFile(name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		header.Add("Vary", "Accept-Encoding")
		zip, plain := encoding(r)
		if zip {
			if body := compressed.encode(name, file); body != nil && (len(body) < len(file) || !plain) {
				header.Set("Content-Encoding", "gzip")
				header.Set("Content-Length", strconv.Itoa(len(body)))
				if r.Header.Get("Range") != "" {
					r = r.Clone(r.Context())
					r.Header.Del("Range")
				}
				file = body
			}
		}
		if !plain && header.Get("Content-Encoding") == "" {
			http.Error(w, "No acceptable encoding", http.StatusNotAcceptable)
			return
		}
		header.Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(file))
	})
}
