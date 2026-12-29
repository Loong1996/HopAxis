package control

import (
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"net/http"
)

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /nodes/{id}/ports", func(r *http.Request) (any, error) {
			cur, err := current(s.db)
			if err != nil {
				return nil, err
			}
			result, e := planner.InspectPool(cur.Catalog, cur.Plan, r.PathValue("id"), r.URL.Query().Get("protocol"))
			if e != nil {
				return nil, problem(422, e.Error())
			}
			return result, nil
		})
	}})
}
