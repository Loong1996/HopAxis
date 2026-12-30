package geodata

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
)

// Selection is a union of independently chosen ranges. Subtract exclusions
// after explicit additions. Private addresses can only enter via Add.
type Selection struct {
	Mainland  bool     `json:"mainland,omitempty"`
	Provinces []string `json:"provinces,omitempty"`
	ASNs      []uint32 `json:"asns,omitempty"`
	Add       []string `json:"add,omitempty"`
	Exclude   []string `json:"exclude,omitempty"`
}

func (q Selection) Validate() error {
	if q.Mainland && len(q.Provinces) > 0 || len(q.Provinces) > len(provinces) || len(q.ASNs) > 64 || len(q.Add) > 128 || len(q.Exclude) > 128 {
		return errors.New("全国与省份不可同时选择，最多 64 个 ASN 及各 128 个例外网段")
	}
	for i, v := range q.Provinces {
		if !KnownProvince(v) || slices.Contains(q.Provinces[:i], v) {
			return errors.New("省份无效或重复")
		}
	}
	for i, v := range q.ASNs {
		if v == 0 || v == ^uint32(0) || slices.Contains(q.ASNs[:i], v) {
			return errors.New("ASN 无效或重复")
		}
	}
	for _, list := range [][]string{q.Add, q.Exclude} {
		for i, v := range list {
			p, e := netip.ParsePrefix(v)
			if e != nil || p.Addr().Is4In6() || p != p.Masked() || p.String() != v || p.Bits() < 8 || p.Addr().IsLoopback() || p.Addr().IsMulticast() || slices.Contains(list[:i], v) {
				return errors.New("例外网段需规范、互异并且前缀长度至少为 8")
			}
		}
	}
	return nil
}

type span struct{ first, last netip.Addr }

func end(p netip.Prefix) netip.Addr {
	b := p.Addr().AsSlice()
	for i := p.Bits(); i < len(b)*8; {
		b[i/8] |= byte(0xff) >> (i % 8)
		i = i/8*8 + 8
	}
	v, _ := netip.AddrFromSlice(b)
	return v
}
func (t table) matching(match func(uint32) bool, result []span) []span {
	for i := 0; i < t.len(); i++ {
		if !match(t.value(i)) {
			continue
		}
		first, _ := netip.AddrFromSlice(t.key(i))
		for i+1 < t.len() && match(t.value(i+1)) {
			i++
		}
		var last netip.Addr
		if i+1 < t.len() {
			next, _ := netip.AddrFromSlice(t.key(i + 1))
			last = next.Prev()
		} else {
			last = end(netip.PrefixFrom(first, 0))
		}
		result = append(result, span{first, last})
	}
	return result
}
func mergeRanges(a []span) []span {
	slices.SortFunc(a, func(x, y span) int { return x.first.Compare(y.first) })
	out := a[:0]
	for _, v := range a {
		if len(out) == 0 {
			out = append(out, v)
			continue
		}
		p := &out[len(out)-1]
		if p.last.Less(v.first) && p.last.Next() != v.first {
			out = append(out, v)
		} else if p.last.Less(v.last) {
			p.last = v.last
		}
	}
	return out
}
func subtract(a []span, exclusions []netip.Prefix) []span {
	cut := make([]span, 0, len(exclusions))
	for _, p := range exclusions {
		cut = append(cut, span{p.Addr(), end(p)})
	}
	cut = mergeRanges(cut)
	out := make([]span, 0, len(a))
	for _, v := range a {
		for len(cut) > 0 && cut[0].last.Less(v.first) {
			cut = cut[1:]
		}
		skip := false
		for _, x := range cut {
			if v.last.Less(x.first) {
				break
			}
			if v.first.Less(x.first) {
				out = append(out, span{v.first, x.first.Prev()})
			}
			if !x.last.Less(v.last) {
				skip = true
				break
			}
			v.first = x.last.Next()
		}
		if !skip {
			out = append(out, v)
		}
	}
	return out
}

type Networks struct {
	IPv4 []netip.Prefix
	IPv6 []netip.Prefix
}

func (f Networks) Len() int { return len(f.IPv4) + len(f.IPv6) }

const MaxPrefixes = 200000

func (n *Networks) add(v span) error {
	dst := &n.IPv4
	if v.first.Is6() {
		dst = &n.IPv6
	}
	for first := v.first; ; {
		b := first.AsSlice()
		bits := len(b) * 8
		for bits > 0 && b[(bits-1)/8]&(1<<(7-(bits-1)%8)) == 0 {
			bits--
		}
		p := netip.PrefixFrom(first, bits)
		last := end(p)
		for v.last.Less(last) {
			bits++
			p = netip.PrefixFrom(first, bits)
			last = end(p)
		}
		*dst = append(*dst, p)
		if n.Len() > MaxPrefixes {
			return fmt.Errorf("合并后超过 %d 个网段，请缩小选择范围", MaxPrefixes)
		}
		if last == v.last {
			return nil
		}
		first = last.Next()
	}
}

func (d *Database) Select(q Selection) (Networks, error) {
	var result Networks
	if d == nil {
		return result, errors.New("地址库不可用")
	}
	if err := q.Validate(); err != nil {
		return result, err
	}
	var found []span
	if len(q.Provinces) > 0 || q.Mainland {
		match := func(v uint32) bool {
			if q.Mainland {
				return v&province != 0 || v == 0x434e
			}
			return v&province != 0 && slices.Contains(q.Provinces, code(v))
		}
		found = d.geo4.matching(match, found)
		found = d.geo6.matching(match, found)
	}
	if len(q.ASNs) > 0 {
		asns := make(map[uint32]bool, len(q.ASNs))
		for _, v := range q.ASNs {
			asns[v] = true
		}
		match := func(v uint32) bool { return asns[v] }
		found = d.asn4.matching(match, found)
		found = d.asn6.matching(match, found)
	}
	if len(found) > 0 {
		omit := slices.Clone(reserved)
		for _, v := range []string{"10.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/4", "::/128", "::1/128", "fc00::/7", "fe80::/10", "ff00::/8"} {
			omit = append(omit, netip.MustParsePrefix(v))
		}
		found = subtract(mergeRanges(found), omit)
	}
	for _, v := range q.Add {
		p := netip.MustParsePrefix(v)
		found = append(found, span{p.Addr(), end(p)})
	}
	var omit []netip.Prefix
	for _, v := range q.Exclude {
		omit = append(omit, netip.MustParsePrefix(v))
	}
	for _, v := range subtract(mergeRanges(found), omit) {
		if err := result.add(v); err != nil {
			return Networks{}, err
		}
	}
	return result, nil
}
