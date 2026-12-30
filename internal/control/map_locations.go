package control

import (
	"context"
	"database/sql"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const mapCacheKey = "route-map/answers/v1"

type regionPoint struct {
	Code      string  `json:"code"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type mapResolution struct {
	Addresses []string `json:"addresses"`
	Updated   int64    `json:"updated"`
}
type mapLookup struct {
	Revision int64    `json:"revision"`
	Services []string `json:"services"`
	Resolve  bool     `json:"resolve"`
}

type locationRow struct {
	Key     string        `json:"key"`
	Regions []regionPoint `json:"regions"`
	Stale   bool          `json:"stale,omitempty"`
	Cached  int64         `json:"cached,omitempty"`
	Missing int           `json:"missing,omitempty"`
}
type mapResult struct {
	Revision int64         `json:"revision"`
	Rows     []locationRow `json:"rows"`
}
type mapAddresses map[string]mapResolution

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		// A temporary failure on either A or AAAA must not replace a good dual-stack answer.
		resolver := &net.Resolver{PreferGo: true, StrictErrors: true}
		muxRoute := func(r *http.Request) (any, error) { return s.resolveMap(r, resolver.LookupNetIP) }
		s.adminRoute(mux, "POST /map/locations", muxRoute)
	}})
}

type mapResolver func(context.Context, string, string) ([]netip.Addr, error)

func mapName(addr string) string {
	if h, _, e := net.SplitHostPort(addr); e == nil {
		addr = h
	}
	return strings.ToLower(strings.TrimSuffix(addr, "."))
}
func nameKey(host string) string { return identity.Hash("map/region/" + host) }
func mapIPs(host string, answers mapAddresses) []netip.Addr {
	if ip, e := netip.ParseAddr(host); e == nil {
		return []netip.Addr{ip.Unmap()}
	}
	var out []netip.Addr
	for _, v := range answers[nameKey(host)].Addresses {
		if a, e := netip.ParseAddr(v); e == nil {
			out = append(out, a.Unmap())
		}
	}
	return out
}

func lookupPoint(db *geodata.Database, ip netip.Addr) (regionPoint, bool) {
	id, x, y, found := geodata.Representative(db.Lookup(ip))
	return regionPoint{id, x, y}, found
}
func mapRows(db *geodata.Database, hosts map[string][]string, answers mapAddresses, failed map[string]bool) []locationRow {
	out := make([]locationRow, 0, len(hosts))
	for k, lookup := range hosts {
		row := locationRow{Key: k}
		seen := map[string]bool{}
		for _, host := range lookup {
			ips := mapIPs(host, answers)
			if len(ips) == 0 {
				row.Missing++
				continue
			}
			if then := answers[nameKey(host)].Updated; then > 0 && (row.Cached == 0 || then < row.Cached) {
				row.Cached = then
			}
			if failed[host] {
				row.Stale = true
			}
			for _, ip := range ips {
				point, ok := lookupPoint(db, ip)
				if !ok {
					row.Missing++
					continue
				}
				if !seen[point.Code] {
					row.Regions = append(row.Regions, point)
					seen[point.Code] = true
				}
			}
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}
func mapInventory(cur snapshot, ids []string) (map[string][]string, error) {
	if len(ids) == 0 || len(ids) > 256 {
		return nil, problem(422, "一次可定位 1–256 条可见线路")
	}
	services := map[string]spec.Service{}
	for _, v := range cur.Catalog.Services {
		services[v.ID] = v
	}
	templates := map[string]spec.Template{}
	for _, v := range cur.Catalog.Templates {
		templates[v.ID] = v
	}
	marked := map[string]bool{}
	for _, v := range cur.Catalog.Destinations {
		marked[v.ID] = v.Location != nil
	}
	nodes := map[string]bool{}
	out := map[string][]string{}
	for _, id := range ids {
		v, ok := services[id]
		if !ok {
			return nil, problem(404, "所选线路已经变更")
		}
		t := templates[v.TemplateID]
		for _, node := range forwardStageNodes(t) {
			nodes[node] = true
		}
		key := "services/" + v.ID
		if v.DestinationID != "" {
			if marked[v.DestinationID] {
				continue
			}
			key = "destinations/" + v.DestinationID
		}
		out[key] = []string{mapName(v.Target)}
		if v.Targets != nil && len(v.Targets.Addresses) > 1 {
			for _, target := range v.Targets.Addresses[1:] {
				out[key] = append(out[key], mapName(target))
			}
		}
	}
	for _, n := range cur.Catalog.Nodes {
		if nodes[n.ID] && n.Location == nil {
			out["nodes/"+n.ID] = []string{mapName(n.Address)}
		}
	}
	return out, nil
}
func runMapDNS(ctx context.Context, resolve mapResolver, hosts map[string][]string, now int64) (mapAddresses, map[string]bool, error) {
	names := map[string]bool{}
	for _, item := range hosts {
		for _, name := range item {
			if _, e := netip.ParseAddr(name); e != nil && strings.Contains(name, ".") && len(name) <= 253 {
				names[name] = true
			}
		}
	}
	if len(names) > 128 {
		return nil, nil, problem(422, "此批包含超过 128 个域名，请缩小筛选范围后分批定位")
	}
	updated := mapAddresses{}
	failed := map[string]bool{}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	var lock sync.Mutex
	var workers sync.WaitGroup
	work := make(chan string, len(names))
	for name := range names {
		work <- name
	}
	close(work)
	for range min(len(names), 8) {
		workers.Go(func() {
			for name := range work {
				query, stop := context.WithTimeout(ctx, 1800*time.Millisecond)
				ips, e := resolve(query, "ip", name+".")
				stop()
				var list []string
				for _, a := range ips {
					a = a.Unmap()
					if !a.IsValid() || a.Zone() != "" || !a.IsGlobalUnicast() || a.IsPrivate() {
						continue
					}
					list = append(list, a.String())
				}
				slices.Sort(list)
				list = slices.Compact(list)
				lock.Lock()
				if e != nil || len(list) == 0 || len(list) > 64 {
					failed[name] = true
				} else {
					updated[nameKey(name)] = mapResolution{list, now}
				}
				lock.Unlock()
			}
		})
	}
	workers.Wait()
	return updated, failed, nil
}

func (s *Server) resolveMap(r *http.Request, lookup mapResolver) (any, error) {
	cookie, e := r.Cookie(cookieName)
	if e != nil {
		return nil, problem(403, "仅限主管理员会话")
	}
	var q mapLookup
	if e = decode(r, &q); e != nil {
		return nil, e
	}
	s.mu.Lock()
	if !time.Now().Before(s.sessions[identity.Hash(cookie.Value)]) {
		s.mu.Unlock()
		return nil, problem(401, "会话已过期")
	}
	cur, e := current(s.db)
	s.mu.Unlock()
	if e != nil {
		return nil, e
	}
	if cur.Revision != q.Revision {
		return nil, problem(409, "线路目录已变更，请刷新")
	}
	hosts, e := mapInventory(cur, q.Services)
	if e != nil {
		return nil, e
	}
	var answers mapAddresses
	var updated mapAddresses
	var failed map[string]bool
	if q.Resolve {
		updated, failed, e = runMapDNS(r.Context(), lookup, hosts, time.Now().UnixMilli())
		if e != nil {
			return nil, e
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !time.Now().Before(s.sessions[identity.Hash(cookie.Value)]) {
		return nil, problem(401, "会话已过期")
	}
	e = s.db.Update(func(tx *sql.Tx) error {
		var rev int64
		if e := tx.QueryRow("SELECT MAX(revision) FROM versions").Scan(&rev); e != nil {
			return e
		}
		if rev != q.Revision {
			return problem(409, "配置已改变，未保存解析结果")
		}
		if e := tgLoad(tx, mapCacheKey, &answers); e != nil {
			return e
		}
		if len(updated) == 0 {
			return nil
		}
		if answers == nil {
			answers = mapAddresses{}
		}
		for key, value := range updated {
			if answers[key].Updated <= value.Updated {
				answers[key] = value
			}
		}
		if len(answers) > 4096 {
			keys := make([]string, 0, len(answers))
			for k := range answers {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			sort.SliceStable(keys, func(i, j int) bool { return answers[keys[i]].Updated < answers[keys[j]].Updated })
			for _, k := range keys[:len(keys)-4096] {
				delete(answers, k)
			}
		}
		if err := persist.Save(tx, mapCacheKey, answers); err != nil {
			return err
		}
		return audit(tx, "admin", "map_dns", "approved route hostnames")
	})
	if e != nil {
		return nil, e
	}
	_, db, e := s.sources.geo.current(s.db)
	if e != nil {
		return nil, problem(409, "本机地址库不可用，请先核对本地索引")
	}
	return mapResult{cur.Revision, mapRows(db, hosts, answers, failed)}, nil
}
