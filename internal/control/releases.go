package control

import (
	"net/http"
	"os"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
)

func init() { register(module{Routes: (*Server).releaseRoutes}) }

// Cache and release roots are bound at process start. A restored database
// cannot grant filesystem access or change either root.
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
	publisher := distribution.NewPublisher()
	if path != "" {
		mux.Handle("GET /releases/{version}/{file}", http.StripPrefix("/releases", publisher.ReadOnly(path)))
	}
	if cache := s.nodePackages.cache; cache != nil {
		mux.Handle("GET /node-packages/{digest}/{version}/{file}", publisher.Cached(cache))
	}
}
