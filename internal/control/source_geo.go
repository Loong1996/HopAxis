package control

import (
	"cmp"
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type sourceGeoFilter struct {
	History  bool   `json:"history"`
	Node     string `json:"node"`
	Country  string `json:"country"`
	Province string `json:"province"`
	Custom   string `json:"custom"`
	From     string `json:"from"`
	Until    string `json:"until"`
	Owner    string `json:"owner"`
	Service  string `json:"service"`
	Exact    bool   `json:"exact"`
	Confirm  bool   `json:"confirm"`
	Lookup   string `json:"lookup"`
}
type sourceGeoLabel struct {
	geodata.Detail
	Operator string `json:"operator,omitempty"`
	Kind     string `json:"kind"`
	Country  string `json:"country,omitempty"`
	Province string `json:"province,omitempty"`
	Custom   string `json:"custom,omitempty"`
}
type sourceGeoArea struct {
	sourceGeoLabel
	Clients int `json:"clients"`
	sourceCounters
}
type sourceGeoRank struct {
	sourceGeoArea
	Address  string `json:"address"`
	Services int    `json:"services"`
}
type sourceDay struct {
	Day     string `json:"day"`
	Clients int    `json:"clients"`
	sourceCounters
}
type sourceGeoReport struct {
	History   bool             `json:"history"`
	Days      int              `json:"days"`
	Daily     []sourceDay      `json:"daily"`
	Countries []string         `json:"countries"`
	Provinces []string         `json:"provinces"`
	Customs   []string         `json:"customs"`
	Nodes     []string         `json:"nodes"`
	Manifest  geoManifest      `json:"manifest"`
	Data      geodata.Metadata `json:"data"`
	Issue     string           `json:"issue,omitempty"`
	Enabled   bool             `json:"enabled"`
	Limited   bool             `json:"limited"`
	Gap       bool             `json:"gap"`
	Exact     bool             `json:"exact"`
	FirstDay  string           `json:"first_day"`
	LastDay   string           `json:"last_day"`
	Owners    []string         `json:"owners"`
	Services  []string         `json:"services"`
	Total     int              `json:"total"`
	Matched   int              `json:"matched"`
	Shared    int              `json:"shared"`
	IPv4      int              `json:"ipv4"`
	IPv6      int              `json:"ipv6"`
	Rows      int              `json:"rows"`
	Sources   []sourceGeoRank  `json:"sources"`
	Areas     []sourceGeoArea  `json:"areas"`
	Lookup    *sourceGeoLabel  `json:"lookup,omitempty"`
	sourceCounters
}
type sourceGeoResolver struct {
	data   *geodata.Database
	labels map[netip.Prefix]string
	depths []int
}

func geoResolver(data *geodata.Database, regions []sourceRegion) sourceGeoResolver {
	r := sourceGeoResolver{data: data, labels: map[netip.Prefix]string{}}
	for _, v := range regions {
		p, e := netip.ParsePrefix(v.CIDR)
		if e != nil {
			continue
		}
		r.labels[p] = v.Name
		if !slices.Contains(r.depths, p.Bits()) {
			r.depths = append(r.depths, p.Bits())
		}
	}
	slices.Sort(r.depths)
	slices.Reverse(r.depths)
	return r
}
func (r sourceGeoResolver) lookup(ip netip.Addr) sourceGeoLabel {
	for _, n := range r.depths {
		if n > ip.BitLen() {
			continue
		}
		p, e := ip.Prefix(n)
		if e == nil && r.labels[p] != "" {
			return sourceGeoLabel{Kind: "custom", Custom: r.labels[p]}
		}
	}
	label := r.data.Lookup(ip)
	return sourceGeoLabel{Kind: label.Kind, Country: label.Country, Province: label.Province}
}
func (r sourceGeoResolver) exact(ip netip.Addr) sourceGeoLabel {
	label := r.lookup(ip)
	if label.Kind != "custom" {
		label.Detail = r.data.Details(ip)
		if id := access.OperatorID(label.ASN); id != "" {
			for _, op := range access.Operators() {
				if op.ID == id {
					label.Operator = op.Name
					break
				}
			}
		}
	}
	return label
}
func sourceMask(ip netip.Addr, exact bool) string {
	if exact {
		return ip.String()
	}
	bits := 24
	if ip.Is6() {
		bits = 48
	}
	p, _ := ip.Prefix(bits)
	return p.String()
}
func (out *sourceGeoReport) aggregate(rows map[sourceRecord]sourceCounters, resolver sourceGeoResolver) {
	type rankKey struct {
		address string
		geo     sourceGeoLabel
	}
	clients := map[netip.Addr]sourceGeoLabel{}
	targets := map[netip.Addr]string{}
	shared := map[netip.Addr]bool{}
	areas := map[sourceGeoLabel]*sourceGeoArea{}
	ranking := map[rankKey]*sourceGeoRank{}
	services := map[rankKey]map[string]bool{}
	for k, v := range rows {
		label, known := clients[k.ip]
		if !known {
			label = resolver.lookup(k.ip)
			clients[k.ip] = label
			targets[k.ip] = k.service
			if label.Kind == "region" || label.Kind == "custom" {
				out.Matched++
			}
			if k.ip.Is4() {
				out.IPv4++
			} else {
				out.IPv6++
			}
		} else if targets[k.ip] != k.service {
			shared[k.ip] = true
		}
		group := areas[label]
		if group == nil {
			group = &sourceGeoArea{sourceGeoLabel: label}
			areas[label] = group
		}
		id := rankKey{sourceMask(k.ip, out.Exact), label}
		rank := ranking[id]
		if rank == nil {
			rank = &sourceGeoRank{Address: id.address, sourceGeoArea: sourceGeoArea{sourceGeoLabel: label}}
			ranking[id] = rank
			services[id] = map[string]bool{}
		}
		if !known {
			group.Clients++
			rank.Clients++
		}
		services[id][k.service] = true
		group.RX += v.RX
		group.TX += v.TX
		rank.RX += v.RX
		rank.TX += v.TX
		out.RX += v.RX
		out.TX += v.TX
	}
	out.Total, out.Shared, out.Rows = len(clients), len(shared), len(ranking)
	for k, v := range ranking {
		v.Services = len(services[k])
		out.Sources = append(out.Sources, *v)
	}
	for _, v := range areas {
		out.Areas = append(out.Areas, *v)
	}
	compare := func(a, b sourceGeoArea) int {
		return cmp.Or(cmp.Compare(b.RX+b.TX, a.RX+a.TX), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Custom, b.Custom), cmp.Compare(a.Country, b.Country), cmp.Compare(a.Province, b.Province))
	}
	slices.SortFunc(out.Areas, compare)
	slices.SortFunc(out.Sources, func(a, b sourceGeoRank) int {
		return cmp.Or(compare(a.sourceGeoArea, b.sourceGeoArea), cmp.Compare(a.Address, b.Address))
	})
	out.Sources = out.Sources[:min(len(out.Sources), 200)]
	if out.Exact {
		for i := range out.Sources {
			rank := &out.Sources[i]
			if ip, e := netip.ParseAddr(rank.Address); e == nil {
				rank.sourceGeoLabel = resolver.exact(ip)
			}
		}
	}
}
func (s *Server) sourceGeography(r *http.Request) (any, error) {
	var q sourceGeoFilter
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	if q.Exact && !q.Confirm {
		return nil, problem(422, "请确认确需查看完整来源地址")
	}
	if len(q.Node) > 128 || len(q.Province) > 8 || len(q.Country) > 8 || len(q.Custom) > 96 || len(q.Owner) > 128 || len(q.Service) > 128 || len(q.Lookup) > 64 {
		return nil, problem(422, "筛选条件过长")
	}
	now := time.Now().UTC()
	hour := now.Unix() / 3600
	a := &s.sources
	var cfg sourceSettings
	a.mu.Lock()
	a.prune(hour)
	out := sourceGeoReport{Enabled: a.session != "", Exact: q.Exact, Sources: []sourceGeoRank{}, Areas: []sourceGeoArea{}, LastDay: now.Format(time.DateOnly)}
	out.FirstDay = time.Unix((hour-int64(max(1, a.hours))+1)*3600, 0).UTC().Format(time.DateOnly)
	out.Days = a.days
	out.History = q.History
	records := a.records
	if q.History {
		if !out.Enabled || a.days == 0 {
			a.mu.Unlock()
			return nil, problem(409, "尚未授权保留按日历史")
		}
		out.FirstDay = now.AddDate(0, 0, 1-a.days).Format(time.DateOnly)
		records = a.daily
	}
	if q.From == "" {
		q.From = out.FirstDay
	}
	if q.Until == "" {
		q.Until = out.LastDay
	}
	from, e1 := time.Parse(time.DateOnly, q.From)
	until, e2 := time.Parse(time.DateOnly, q.Until)
	if e1 != nil || e2 != nil || from.After(until) || (until.Sub(from) > 7*24*time.Hour && !q.History) || until.Sub(from) > 89*24*time.Hour {
		a.mu.Unlock()
		return nil, problem(422, "请核对 UTC 日期范围，小时记录最多覆盖 8 个日期，按日历史最多 90 天")
	}
	if !out.Enabled && (q.Lookup != "" || q.Exact) {
		a.mu.Unlock()
		return nil, problem(409, "请先确认来源采集授权")
	}
	if e := persist.Load(s.db, sourceSettingsKey, &cfg); e != nil && !errors.Is(e, sql.ErrNoRows) {
		a.mu.Unlock()
		return nil, e
	}
	out.Limited = a.limitedAt != 0
	out.Gap = a.gapAt != 0
	session, change := a.session, a.change
	rows := make(map[sourceRecord]sourceCounters, len(records))
	nodes := map[string]bool{}
	owners := map[string]bool{}
	services := map[string]bool{}
	for k, v := range records {
		if k.hour < from.Unix()/3600 || k.hour >= until.Unix()/3600+24 {
			continue
		}
		nodes[k.node] = true
		if q.Node != "" && q.Node != k.node {
			continue
		}
		if k.owner != "" {
			owners[k.owner] = true
		}
		if q.Owner != "" && k.owner != q.Owner {
			continue
		}
		services[k.service] = true
		if q.Service != "" && k.service != q.Service {
			continue
		}
		rows[k] = v
	}
	a.mu.Unlock()
	out.Nodes = slices.Sorted(maps.Keys(nodes))
	out.Owners = slices.Sorted(maps.Keys(owners))
	out.Services = slices.Sorted(maps.Keys(services))
	m, index, e := a.geo.current(s.db)
	out.Manifest = m
	if e != nil {
		out.Issue = "本地地址库未通过校验，仅使用自定义网段和地址类别"
	}
	out.Data = index.Metadata()
	resolver := geoResolver(index, cfg.Regions)
	if q.Lookup != "" {
		addr, e := netip.ParseAddr(q.Lookup)
		if e != nil || addr.Zone() != "" {
			return nil, problem(422, "请填写单个 IPv4 或 IPv6 地址")
		}
		label := resolver.exact(addr.Unmap())
		out.Lookup = &label
	}
	out.filterDaily(rows, resolver, q)
	out.aggregate(rows, resolver)
	if q.Exact {
		if e = audit(s.db, "admin", "sources_detail", ""); e != nil {
			return nil, e
		}
	}
	// A concurrent stop or new approval must not return an old unredacted view.
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.session != session || a.change != change || !s.appEnabled("sources") {
		return nil, problem(409, "来源授权已变化，请刷新")
	}
	return out, nil
}
