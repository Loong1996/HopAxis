package control

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const storefrontKey = "commerce/storefront/v1"

type storefront struct {
	Version       int64    `json:"version"`
	Closed        bool     `json:"closed"`
	MeteredClosed bool     `json:"metered_closed"`
	Plans         []string `json:"plans,omitempty"`
	Metered       []string `json:"metered,omitempty"`
}

func loadStorefront(db persist.DB) (storefront, error) {
	var p storefront
	e := persist.Load(db, storefrontKey, &p)
	if errors.Is(e, sql.ErrNoRows) {
		return storefront{Version: 1}, nil
	}
	return p, e
}

// New listings stay at the end in their original order until explicitly sorted.
// A buyer only receives the filtered view, never the IDs of private listings.
func arrangeStore[T any](rows []T, ids []string, id func(T) string) {
	if len(ids) == 0 {
		return
	}
	ranks := make(map[string]int, len(ids))
	for i, k := range ids {
		ranks[k] = i + 1
	}
	rank := func(k string) int {
		if i := ranks[k]; i > 0 {
			return i
		}
		return len(ids) + 1
	}
	slices.SortStableFunc(rows, func(a, b T) int { return cmp.Compare(rank(id(a)), rank(id(b))) })
}

type storeItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type storeEditor struct {
	Store   storefront  `json:"store"`
	Plans   []storeItem `json:"plans"`
	Metered []storeItem `json:"metered"`
}

func storeCatalog(tx *sql.Tx) (storeEditor, error) {
	var out storeEditor
	store, e := loadStorefront(tx)
	if e != nil {
		return out, e
	}
	out.Store = store
	out.Plans = []storeItem{}
	out.Metered = []storeItem{}
	rows, e := commerceRows(tx, `SELECT id,enabled,body FROM commerce_plans WHERE ?='' OR
  enabled=1 AND (id IN (SELECT plan FROM commerce_grants WHERE account=?) OR json_extract(CAST(body AS TEXT),'$.public')=1)
  OR id IN (SELECT plan FROM commerce_subscriptions WHERE account=?) ORDER BY rowid DESC`, "", "", "")
	if e != nil {
		return out, e
	}
	for _, r := range rows {
		var p storeItem
		if e = json.Unmarshal(r["body"].([]byte), &p); e != nil {
			return out, e
		}
		p.ID = r["id"].(string)
		out.Plans = append(out.Plans, p)
	}
	b, e := selfBillingBook(tx)
	if e != nil {
		return out, e
	}
	for id, item := range b.Offers {
		out.Metered = append(out.Metered, storeItem{id, item.Product.Name})
	}
	slices.SortFunc(out.Metered, func(a, b storeItem) int { return cmp.Compare(a.ID, b.ID) })
	key := func(v storeItem) string { return v.ID }
	arrangeStore(out.Plans, store.Plans, key)
	arrangeStore(out.Metered, store.Metered, key)
	return out, nil
}

type storeRequest struct {
	Key   string     `json:"key"`
	Store storefront `json:"store"`
}
type storeReceipt struct {
	Digest  string
	Version int64
}

func sameListings(items []storeItem, order []string) bool {
	if len(items) != len(order) {
		return false
	}
	remaining := make(map[string]bool, len(items))
	for _, item := range items {
		remaining[item.ID] = true
	}
	for _, id := range order {
		if !remaining[id] {
			return false
		}
		delete(remaining, id)
	}
	return true
}
func saveStorefront(tx *sql.Tx, cmd storeRequest) (any, error) {
	if !commerceKey.MatchString(cmd.Key) {
		return nil, problem(422, "商店请求编号无效")
	}
	key := "commerce/store-receipt/" + cmd.Key
	var receipt storeReceipt
	digest := paymentFingerprint(cmd)
	if e := persist.Load(tx, key, &receipt); e == nil {
		if receipt.Digest != digest {
			return nil, problem(409, "商店请求编号已用于其他设置")
		}
		return receipt.Version, nil
	} else if !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	prev, e := storeCatalog(tx)
	if e != nil {
		return nil, e
	}
	next := cmd.Store
	if prev.Store.Version != next.Version || !sameListings(prev.Plans, next.Plans) || !sameListings(prev.Metered, next.Metered) {
		return nil, problem(409, "商店或商品列表已变化，请刷新并核对排序")
	}
	next.Version++
	if e = persist.Save(tx, storefrontKey, next); e != nil {
		return nil, e
	}
	if e = persist.Save(tx, key, storeReceipt{digest, next.Version}); e != nil {
		return nil, e
	}
	return next.Version, audit(tx, "admin", "commerce_store", cmd.Key+"/"+digest)
}

func (s *Server) storeRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /commerce/store", func(*http.Request) (any, error) {
		var out storeEditor
		e := s.db.Update(func(tx *sql.Tx) error { var e error; out, e = storeCatalog(tx); return e })
		return out, e
	})
	s.adminRoute(mux, "POST /commerce/store", func(r *http.Request) (any, error) {
		var cmd storeRequest
		if e := decode(r, &cmd); e != nil {
			return nil, e
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		var out any
		e := s.db.Update(func(tx *sql.Tx) error { var e error; out, e = saveStorefront(tx, cmd); return e })
		return out, e
	})
	s.adminRoute(mux, "POST /commerce/contract", s.editSubscription)
}
func init() { register(module{App: "commerce", Routes: (*Server).storeRoutes}) }
