package control

import (
	"context"
	"mime"
	"net/http"
	"strings"
)

// Modules register during package initialization. Each worker is stopped
// and joined before the controller closes the SQLite connection.
type module struct {
	// Optional live settings. Rebuild just this route group when its inputs change.
	Settings string
	App      string
	Schema   string
	Routes   func(*Server, *http.ServeMux)
	Run      func(context.Context, *Server)
}

var modules []module

func register(m module) { modules = append(modules, m) }
func moduleSchema() string {
	var all strings.Builder
	for _, m := range modules {
		all.WriteString(m.Schema)
		all.WriteString(";\n")
	}
	return all.String()
}

// Feature handlers are private by default. Browser sessions, their CSRF
// protection and size limits are shared; API keys do not inherit admin access.
func (s *Server) adminRoute(mux *http.ServeMux, pattern string, handler func(*http.Request) (any, error)) {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok || !strings.HasPrefix(path, "/") {
		panic("invalid feature route " + pattern)
	}
	mux.HandleFunc(method+" /api/v2"+path, func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.authenticate(r)
		if !ok {
			write(w, nil, problem(401, "请重新登录"))
			return
		}
		if p.staff != nil {
			if err := s.checkStaff(p, pattern); err != nil {
				write(w, nil, err)
				return
			}
		} else if p.scope != "admin" {
			write(w, nil, problem(403, "需要管理员权限"))
			return
		}
		if method != "GET" && r.ContentLength != 0 {
			kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if kind != "application/json" {
				write(w, nil, problem(415, "请求须使用 application/json"))
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
		result, err := handler(withPrincipal(r, p))
		write(w, result, err)
	})
}
