package control

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const sourceSettingsKey = "sources/settings-v1"

type sourceRegion struct {
	CIDR string `json:"cidr"`
	Name string `json:"name"`
}
type sourceSettings struct {
	Hours   int            `json:"hours"`
	Regions []sourceRegion `json:"regions"`
}

func (cfg *sourceSettings) validate() error {
	if cfg.Hours < 1 || cfg.Hours > 168 || len(cfg.Regions) > 512 {
		return problem(422, "保留时间须为 1–168 小时，最多 512 个网段")
	}
	seen := map[netip.Prefix]bool{}
	for i, r := range cfg.Regions {
		p, err := netip.ParsePrefix(strings.TrimSpace(r.CIDR))
		name := strings.TrimSpace(r.Name)
		if err != nil || p.Addr().Is4In6() || p != p.Masked() || seen[p] || name == "" || len(name) > 96 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return problem(422, "地区表须使用规范且不重复的网段，地区名限 1–96 字节")
		}
		seen[p] = true
		cfg.Regions[i] = sourceRegion{p.String(), name}
	}
	return nil
}

func init() {
	register(module{App: "sources", Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /sources", s.sourceView)
		s.adminRoute(mux, "POST /sources/geography", s.sourceGeography)
		s.adminRoute(mux, "POST /sources/geography/index", s.geoUpdateIndex)
		s.adminRoute(mux, "POST /sources", s.sourceChange)
	}, Run: func(ctx context.Context, s *Server) {
		for {
			next := time.Now().UTC().Truncate(time.Hour).Add(time.Hour)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Until(next)):
				s.sources.mu.Lock()
				s.sources.prune(time.Now().Unix() / 3600)
				s.sources.mu.Unlock()
			}
		}
	}})
}

func (s *Server) sourceChange(r *http.Request) (any, error) {
	var cmd struct {
		Action  string `json:"action"`
		Confirm bool   `json:"confirm"`
		sourceSettings
	}
	if err := decode(r, &cmd); err != nil {
		return nil, err
	}
	a := &s.sources
	if cmd.Action == "stop" {
		a.stop()
		s.wakeSourceEntries()
		return nil, audit(s.db, "admin", "sources_stop", "")
	}
	if cmd.Action != "enable" && cmd.Action != "configure" {
		return nil, problem(400, "无效的来源统计操作")
	}
	if cmd.Action == "enable" && !cmd.Confirm {
		return nil, problem(422, "请确认已获授权采集客户端 IP")
	}
	if err := cmd.validate(); err != nil {
		return nil, err
	}
	wake := false
	defer func() {
		if wake {
			s.wakeSourceEntries()
		}
	}()
	a.mu.Lock()
	defer a.mu.Unlock()
	if cmd.Action == "enable" && a.session != "" {
		return nil, problem(409, "采集已开启，请刷新")
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		if err := persist.Save(tx, sourceSettingsKey, cmd.sourceSettings); err != nil {
			return err
		}
		return audit(tx, "admin", "sources_"+cmd.Action, "")
	}); err != nil {
		return nil, err
	}
	a.hours = cmd.Hours
	a.prune(time.Now().Unix() / 3600)
	if cmd.Action == "enable" {
		wake = true
		a.session = identity.Random()
		a.tickets = make(map[string]string)
		a.records = make(map[sourceRecord]sourceCounters)
	}
	return nil, nil
}

type sourceRank struct {
	IP      string        `json:"ip,omitempty"`
	Region  string        `json:"region"`
	Clients int           `json:"clients,omitempty"`
	Routes  []sourceRoute `json:"routes,omitempty"`
	sourceCounters
}
type sourceRoute struct {
	Node    string `json:"node"`
	Service string `json:"service"`
	sourceCounters
}
type sourceOverview struct {
	sourceSettings
	Enabled bool         `json:"enabled"`
	Limited bool         `json:"limited"`
	Total   int          `json:"total"`
	Sources []sourceRank `json:"sources"`
	Areas   []sourceRank `json:"areas"`
}

func (s *Server) sourceView(r *http.Request) (any, error) {
	a := &s.sources
	a.mu.Lock()
	out := sourceOverview{sourceSettings: sourceSettings{Hours: 24}, Enabled: a.session != ""}
	if err := persist.Load(s.db, sourceSettingsKey, &out.sourceSettings); err != nil && !errors.Is(err, sql.ErrNoRows) {
		a.mu.Unlock()
		return nil, err
	}
	a.prune(time.Now().Unix() / 3600)
	out.Limited = a.limitedAt != 0
	if r != nil && r.URL.Query().Get("summary") == "1" {
		a.mu.Unlock()
		return out, nil
	}
	rows := make(map[sourceKey]sourceCounters, len(a.records))
	for k, v := range a.records {
		c := rows[k.sourceKey]
		c.RX += v.RX
		c.TX += v.TX
		rows[k.sourceKey] = c
	}
	a.mu.Unlock()
	out.rank(rows)
	return out, nil
}

func (out *sourceOverview) rank(rows map[sourceKey]sourceCounters) {
	labels := make(map[netip.Prefix]string)
	for _, r := range out.Regions {
		if p, e := netip.ParsePrefix(r.CIDR); e == nil {
			labels[p] = r.Name
		}
	}
	region := func(ip netip.Addr) string {
		if len(labels) > 0 {
			for bits := ip.BitLen(); bits >= 0; bits-- {
				p, _ := ip.Prefix(bits)
				if name, ok := labels[p]; ok {
					return name
				}
			}
		}
		return "未匹配"
	}
	ips := map[netip.Addr]*sourceRank{}
	areas := map[string]*sourceRank{}
	for k, v := range rows {
		i := ips[k.ip]
		if i == nil {
			i = &sourceRank{IP: k.ip.String(), Region: region(k.ip)}
			ips[k.ip] = i
			if areas[i.Region] == nil {
				areas[i.Region] = &sourceRank{Region: i.Region}
			}
			areas[i.Region].Clients++
		}
		i.Routes = append(i.Routes, sourceRoute{k.node, k.service, v})
		for _, r := range []*sourceRank{i, areas[i.Region]} {
			r.RX += v.RX
			r.TX += v.TX
		}
	}
	for _, i := range ips {
		out.Sources = append(out.Sources, *i)
	}
	for _, a := range areas {
		out.Areas = append(out.Areas, *a)
	}
	compare := func(a, b sourceRank) int {
		if a.RX+a.TX > b.RX+b.TX {
			return -1
		}
		if a.RX+a.TX < b.RX+b.TX {
			return 1
		}
		return strings.Compare(a.IP+a.Region, b.IP+b.Region)
	}
	slices.SortFunc(out.Sources, compare)
	slices.SortFunc(out.Areas, compare)
	out.Total = len(out.Sources)
	out.Sources = out.Sources[:min(200, out.Total)]
	for _, i := range out.Sources {
		slices.SortFunc(i.Routes, func(a, b sourceRoute) int {
			if a.Service != b.Service {
				return strings.Compare(a.Service, b.Service)
			}
			return strings.Compare(a.Node, b.Node)
		})
	}
}
