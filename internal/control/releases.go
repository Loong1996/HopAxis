package control

import (
	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"net/http"
	"os"
)

func init() { register(module{Routes: (*Server).releaseRoutes}) }

// Public serving is local operator opt-in only. Neither HTTP clients nor
// database restores can change the filesystem path or publish files.
func (s *Server) releaseRoutes(mux *http.ServeMux) {
	path := s.options.ReleaseDir
	s.adminRoute(mux, "GET /releases", func(r *http.Request) (any, error) {
		if path == "" {
			return []distribution.Snapshot{}, nil
		}
		root, err := os.OpenRoot(path)
		if err != nil {
			return nil, problem(503, "分发目录不可用，请核对 --release-dir 的路径与权限")
		}
		defer root.Close()
		return distribution.ReadCatalog(root)
	})
	if path == "" {
		return
	}
	capacity := make(chan struct{}, 8)
	mux.Handle("GET /releases/{version}/{file}", http.StripPrefix("/releases", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case capacity <- struct{}{}:
			defer func() { <-capacity }()
		default:
			w.Header().Set("Retry-After", "10")
			http.Error(w, "下载繁忙，请重试", 503)
			return
		}
		root, err := os.OpenRoot(path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer root.Close()
		distribution.Handler(root).ServeHTTP(w, r)
	})))
}
