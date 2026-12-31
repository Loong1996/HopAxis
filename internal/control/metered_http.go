package control

import (
	"database/sql"
	"net/http"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func meteredView(tx *sql.Tx, account string) (map[string]any, error) {
	cur, err := current(tx)
	if err != nil {
		return nil, err
	}
	grants, err := meteredLoad(tx)
	if err != nil {
		return nil, err
	}
	store, err := loadStorefront(tx)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"account": account, "metered_closed": store.MeteredClosed}
	published, err := publishedRoutes(tx, cur)
	if err != nil {
		return nil, err
	}
	stock, err := meteredInventory(tx, cur.Catalog, grants)
	if err != nil {
		return nil, err
	}
	items := []map[string]any{}
	taken := map[string]bool{}
	for _, g := range grants {
		if account != "" && account != g.Account {
			continue
		}
		orders, err := meteredOrders(tx, g.ID)
		if err != nil {
			return nil, err
		}
		rows := make([]meteredOrder, 0, len(orders))
		for _, o := range orders {
			rows = append(rows, o)
		}
		slices.SortFunc(rows, func(a, b meteredOrder) int { return strings.Compare(b.Day, a.Day) })
		item := map[string]any{"id": g.ID, "name": g.Name, "rate": g.Rate, "orders": rows, "entries": len(g.Entries), "state": g.State, "start": g.Start, "end": g.End, "due": g.Due, "stop": g.Stop}
		if g.WaivedAt != 0 {
			item["waived_at"] = g.WaivedAt
		}
		if err := g.credit(g.billingDirection()).view(tx, item); err != nil {
			return nil, err
		}
		if g.Product != nil {
			item["product_rate"] = g.Product
		}
		if g.Double {
			item["double_total"] = true
		}
		if err = showMeteredCarry(tx, g.ID, g.Rate, item); err != nil {
			return nil, err
		}
		if r := stock.byGrant[g.ID]; r != nil {
			item["inventory"] = map[string]any{"rules": r.byAccount[g.Account], "rule_limit": r.RuleLimit, "remaining": r.Remaining}
			if account == "" {
				item["template"] = r.Template
			}
		}
		if account == "" {
			item["account"] = g.Account
			item["service"] = g.Service
			item["job"] = g.Job
		}
		if g.End == "" && g.State != "failed" {
			taken[g.Service] = true
		}
		svc, ok := meteredService(cur.Catalog, g.Service)
		if ok && !svc.Disabled && !g.Stop && g.End == "" && g.State == "active" && meteredBinding(cur.Catalog, svc) == g.Binding {
			endpoints := []string{}
			for _, r := range published {
				if r.ServiceID == svc.ID {
					endpoints = append(endpoints, r.Endpoint)
				}
			}
			item["endpoints"] = endpoints
		}
		items = append(items, item)
	}
	result["items"] = items
	if account == "" {
		if len(cur.Plan.MeterPools) > 0 {
			reviews, e := meterReviews(tx, grants)
			if e != nil {
				return nil, e
			}
			if len(reviews) > 0 {
				result["credit_reviews"] = reviews
			}
		}
		result["revision"] = cur.Revision
		resources := []*meteredResource{}
		for _, t := range cur.Catalog.Templates {
			if r := stock.resources[t.ID]; r != nil {
				resources = append(resources, r)
			}
		}
		result["resources"] = resources
		result["accounts"], err = commerceRows(tx, "SELECT id,email,enabled,invite,sponsor,cents,created FROM commerce_accounts ORDER BY rowid DESC")
		if err != nil {
			return nil, err
		}
		if err = showMeterBalances(tx, result["accounts"].([]map[string]any)); err != nil {
			return nil, err
		}
		services := []spec.Service{}
		for _, s := range cur.Catalog.Services {
			if !taken[s.ID] && meteredEligible(cur.Catalog, s) {
				services = append(services, s)
			}
		}
		result["services"] = services
	}
	return result, nil
}

func (s *Server) meteredRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "POST /metered/release", s.releaseMeterCredit)
	s.adminRoute(mux, "GET /metered", func(r *http.Request) (any, error) {
		var out any
		err := s.db.Update(func(tx *sql.Tx) error {
			var err error
			out, err = meteredView(tx, "")
			return err
		})
		return out, err
	})
	mux.HandleFunc("GET /api/v2/portal/metered", func(w http.ResponseWriter, r *http.Request) {
		var out any
		err := s.db.Update(func(tx *sql.Tx) error {
			id, err := commercePrincipal(tx, r)
			if err != nil {
				return err
			}
			if id == "" {
				return problem(401, "请重新登录")
			}
			out, err = meteredView(tx, id)
			return err
		})
		write(w, out, err)
	})
	s.adminRoute(mux, "POST /metered", func(r *http.Request) (any, error) {
		var cmd meteredCommand
		if err := decode(r, &cmd); err != nil {
			return nil, err
		}
		if cmd.Action == "reconcile" && cmd.ReserveCents == 0 {
			return nil, s.meteredReconcile()
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		var id string
		err := s.db.Update(func(tx *sql.Tx) error {
			var err error
			id, err = meteredChange(tx, cmd)
			return err
		})
		return map[string]string{"id": id}, err
	})
}
