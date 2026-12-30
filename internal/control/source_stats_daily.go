package control

import (
	"maps"
	"net/netip"
	"slices"
	"time"
)

// Apply geographical filters before the ranking limit. Distinct source IPs
// are counted per UTC day across all selected listeners and accounts.
func (out *sourceGeoReport) filterDaily(rows map[sourceRecord]sourceCounters, resolver sourceGeoResolver, q sourceGeoFilter) {
	type dayIP struct {
		day int64
		ip  netip.Addr
	}
	seen := map[dayIP]bool{}
	countries, provinces, custom := map[string]bool{}, map[string]bool{}, map[string]bool{}
	days := map[int64]*sourceDay{}
	for k, v := range rows {
		l := resolver.lookup(k.ip)
		if l.Country != "" {
			countries[l.Country] = true
		}
		if l.Province != "" {
			provinces[l.Province] = true
		}
		if l.Custom != "" {
			custom[l.Custom] = true
		}
		if q.Country != "" && l.Country != q.Country || q.Province != "" && l.Province != q.Province || q.Custom != "" && l.Custom != q.Custom {
			delete(rows, k)
			continue
		}
		day := k.hour / 24
		if days[day] == nil {
			days[day] = &sourceDay{Day: time.Unix(day*86400, 0).UTC().Format(time.DateOnly)}
		}
		x := days[day]
		key := dayIP{day, k.ip}
		if !seen[key] {
			x.Clients++
			seen[key] = true
		}
		x.RX += v.RX
		x.TX += v.TX
	}
	out.Countries = slices.Sorted(maps.Keys(countries))
	out.Provinces = slices.Sorted(maps.Keys(provinces))
	out.Customs = slices.Sorted(maps.Keys(custom))
	for _, day := range slices.Sorted(maps.Keys(days)) {
		out.Daily = append(out.Daily, *days[day])
	}
}
