package control

import (
	"database/sql"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Layout tokens share the appearance revision, but never contain asset data.
type hostLayout struct {
	themeColumns
	Density string `json:"density"`
}

func (c *hostLayout) valid() bool {
	if c == nil {
		return true
	}
	keys := []string{"address", "country", "status", "rates", "cpu", "memory", "disk", "load", "connections", "drivers", "pool", "limit", "version", "last_seen"}
	if !slices.Contains([]string{"compact", "regular", "roomy"}, c.Density) || c.Order == nil || c.Hidden == nil || c.Widths == nil || !themeBindings(c.Order, true, keys...) || len(c.Hidden) > 0 && !themeBindings(c.Hidden, false, keys...) {
		return false
	}
	for key, w := range c.Widths {
		if w < 84 || w > 600 || key != "name" && !slices.Contains(keys, key) {
			return false
		}
	}
	return true
}

const hostDirectoryKey = "operator/inventory-v1"

// Keep the ISO assignment list independent of available address ranges in a
// particular database (e.g. territories with no allocations).
const hostCountries = "AD AE AF AG AI AL AM AO AQ AR AS AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BQ BR BS BT BV BW BY BZ CA CC CD CF CG CH CI CK CL CM CN CO CR CU CV CW CX CY CZ DE DJ DK DM DO DZ EC EE EG EH ER ES ET FI FJ FK FM FO FR GA GB GD GE GF GG GH GI GL GM GN GP GQ GR GS GT GU GW GY HK HM HN HR HT HU ID IE IL IM IN IO IQ IR IS IT JE JM JO JP KE KG KH KI KM KN KP KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MO MP MQ MR MS MT MU MV MW MX MY MZ NA NC NE NF NG NI NL NO NP NR NU NZ OM PA PE PF PG PH PK PL PM PN PR PS PT PW PY QA RE RO RS RU RW SA SB SC SD SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SX SY SZ TC TD TF TG TH TJ TK TL TM TN TO TR TT TV TW TZ UA UG UM US UY UZ VA VC VE VG VI VN VU WF WS YE YT ZA ZM ZW"

type hostGroup struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
}
type hostDirectory struct {
	Revision  int64             `json:"revision"`
	Catalog   int64             `json:"catalog"`
	Order     []string          `json:"order"`
	Groups    []hostGroup       `json:"groups"`
	Countries map[string]string `json:"countries"`
}

func readDirectory(db persist.DB, cur snapshot) (hostDirectory, error) {
	d := hostDirectory{Revision: 1, Order: []string{}, Groups: []hostGroup{}, Countries: map[string]string{}}
	if err := tgLoad(db, hostDirectoryKey, &d); err != nil {
		return d, err
	}
	d.Catalog = cur.Revision
	valid := map[string]bool{}
	for _, v := range cur.Catalog.Nodes {
		valid[v.ID] = true
	}
	missing := func(id string) bool { return !valid[id] }
	for k := range d.Countries {
		if missing(k) {
			delete(d.Countries, k)
		}
	}
	for i := range d.Groups {
		d.Groups[i].Members = slices.DeleteFunc(d.Groups[i].Members, missing)
	}
	d.Order = slices.DeleteFunc(d.Order, missing)
	for _, id := range d.Order {
		delete(valid, id)
	}
	for _, v := range cur.Catalog.Nodes {
		if valid[v.ID] {
			d.Order = append(d.Order, v.ID)
		}
	}
	return d, nil
}
func (d *hostDirectory) validate(nodes []spec.Node) error {
	valid := map[string]bool{}
	for _, n := range nodes {
		valid[n.ID] = true
	}
	unique := func(ids []string) bool {
		seen := map[string]bool{}
		for _, id := range ids {
			if seen[id] || !valid[id] {
				return false
			}
			seen[id] = true
		}
		return ids != nil
	}
	if d.Groups == nil || len(d.Groups) > 256 || d.Countries == nil || len(d.Order) != len(nodes) || !unique(d.Order) {
		return problem(422, "请提交完整且不重复的主机顺序、国家设置和至多 256 个分组")
	}
	names := map[string]bool{}
	for i := range d.Groups {
		g := &d.Groups[i]
		g.Name = strings.TrimSpace(g.Name)
		k := strings.ToLower(g.Name)
		if k == "" || !textOps(g.Name, 48) || names[k] || !unique(g.Members) {
			return problem(422, "组名须为 1 至 48 个字符且不重名，组内主机不可重复或已移除")
		}
		names[k] = true
	}
	for id, cc := range d.Countries {
		cc = strings.ToUpper(strings.TrimSpace(cc))
		if !valid[id] || len(cc) != 2 || !strings.Contains(" "+hostCountries+" ", " "+cc+" ") {
			return problem(422, "请选择现有主机并填写有效的 ISO 两位国家或地区代码")
		}
		d.Countries[id] = cc
	}
	return nil
}

func (s *Server) hostInventory(r *http.Request) (any, error) {
	var input hostDirectory
	if r.Method == http.MethodPost {
		if err := decode(r, &input); err != nil {
			return nil, err
		}
	}
	var out hostDirectory
	var nodes []spec.Node
	var statuses []spec.NodeStatus
	err := s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		nodes = cur.Catalog.Nodes
		out, e = readDirectory(tx, cur)
		if e != nil {
			return e
		}
		if r.Method == http.MethodPost {
			if input.Revision != out.Revision || input.Catalog != cur.Revision {
				return problem(409, "主机清单已更新，请刷新后重新编辑")
			}
			if e = input.validate(nodes); e != nil {
				return e
			}
			out = input
			out.Revision++
			if e = persist.Save(tx, hostDirectoryKey, out); e != nil {
				return e
			}
			if e = audit(tx, "admin", "hosts.inventory", "settings"); e != nil {
				return e
			}
		}
		statuses, e = stateNodes(tx, nodes)
		return e
	})
	if err != nil {
		return nil, err
	}
	_, db, _ := s.sources.geo.current(s.db)
	detected := map[string]string{}
	detail := map[string]sourceGeoLabel{}
	resolver := geoResolver(db, nil)
	now := time.Now()
	for i, n := range nodes {
		for _, ip := range dnsAddresses(n, statuses[i], now) {
			if !ip.IsValid() || !spec.PublicSelfIP(ip) {
				continue
			}
			if cc := db.Lookup(ip).Country; cc != "" {
				detected[n.ID] = cc
				detail[n.ID] = resolver.exact(ip)
				break
			}
		}
	}
	return map[string]any{"directory": out, "detected": detected, "details": detail, "codes": strings.Fields(hostCountries), "observe": s.appEnabled("observe"), "notifications": s.appEnabled("notifications")}, nil
}

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		for _, m := range []string{"GET", "POST"} {
			s.adminRoute(mux, m+" /hosts/inventory", s.hostInventory)
		}
	}})
}

// Called in the same transaction as catalog removal. A replacement created
// under an old ID must not inherit grouping, a mute or outbound permission.
// Previously recorded events keep their original time and node ID.
func pruneHostInventory(tx *sql.Tx, next snapshot, removed []string) error {
	valid := make(map[string]bool, len(next.Catalog.Nodes))
	for _, n := range next.Catalog.Nodes {
		valid[n.ID] = true
	}
	for _, id := range removed {
		if _, err := tx.Exec("DELETE FROM kv WHERE k=?", exitKey(id)); err != nil {
			return err
		}
	}
	var d hostDirectory
	if e := tgLoad(tx, hostDirectoryKey, &d); e != nil {
		return e
	}
	stale := func(id string) bool { return !valid[id] }
	if slices.ContainsFunc(d.Order, stale) {
		d.Order = slices.DeleteFunc(d.Order, stale)
		for i, g := range d.Groups {
			d.Groups[i].Members = slices.DeleteFunc(g.Members, stale)
		}
		for id := range d.Countries {
			if stale(id) {
				delete(d.Countries, id)
			}
		}
		d.Revision++
		if e := persist.Save(tx, hostDirectoryKey, d); e != nil {
			return e
		}
	}
	m, e := readHostMatrix(tx)
	if e != nil {
		return e
	}
	size := len(m.Hosts)
	for id := range m.Hosts {
		if stale(id) {
			delete(m.Hosts, id)
		}
	}
	if size != len(m.Hosts) {
		m.Revision++
		if e := persist.Save(tx, hostMatrixKey, m); e != nil {
			return e
		}
	}
	if len(removed) > 0 {
		var j hostJournal
		if e = tgLoad(tx, hostJournalKey, &j); e != nil {
			return e
		}
		size = len(j.Last)
		for _, id := range removed {
			delete(j.Last, id)
		}
		if size != len(j.Last) {
			return persist.Save(tx, hostJournalKey, j)
		}
	}
	return nil
}
