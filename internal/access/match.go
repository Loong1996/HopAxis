package access

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Only the policy definitions for live entry listeners travel to a Node.
// Repeating a 1,000-address rule for each port would exhaust deployment limits.
func Assigned(groups []spec.AccessGroup, listeners []spec.Listener) ([]spec.AccessGroup, error) {
	wanted := map[string]string{}
	add := func(id, rev string) error {
		if id == "" || rev == "" {
			return errors.New("缺少访问规则组或版本")
		}
		if v, ok := wanted[id]; ok && v != rev {
			return errors.New("访问规则组版本冲突")
		}
		wanted[id] = rev
		return nil
	}
	for _, l := range listeners {
		if p := l.SelfTargets; p != nil && (p.AccessGroup != "" || p.AccessRevision != "") {
			if err := add(p.AccessGroup, p.AccessRevision); err != nil {
				return nil, err
			}
		}
		if l.AccessGroup == "" {
			if l.AccessRevision != "" {
				return nil, errors.New("访问控制缺少规则组")
			}
			continue
		}
		if l.Role != "entry" || len(l.Allow) != 0 || l.AccessRevision == "" || l.Driver == "iptables" || l.Driver == "nftables" {
			return nil, errors.New("访问规则组只适用于用户态入口，不能混用独立来源列表")
		}
		if err := add(l.AccessGroup, l.AccessRevision); err != nil {
			return nil, err
		}
	}
	var out []spec.AccessGroup
	for _, g := range groups {
		if rev, ok := wanted[g.ID]; ok {
			if rev != Revision(g) {
				return nil, fmt.Errorf("访问规则组 %s 或离线库版本不一致，请核对控制器和入口节点版本", g.ID)
			}
			out = append(out, g)
			delete(wanted, g.ID)
		}
	}
	if len(wanted) != 0 {
		return nil, errors.New("找不到入口使用的访问规则组")
	}
	return out, nil
}

func Digest(d *spec.AccessDNS) string {
	if d == nil {
		return ""
	}
	b, _ := json.Marshal(d)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}

type rule struct {
	spec.AccessRule
	hosts                    map[netip.Addr]bool
	nets                     []netip.Prefix
	unresolved4, unresolved6 bool
}
type compiled struct {
	rules []rule
	allow bool
	db    *geodata.Database
}
type table map[string]*compiled
type Runtime struct {
	groups  []spec.AccessGroup
	names   []string
	rev     map[string]string
	current atomic.Pointer[table]
}

type Decision struct {
	Allow      bool `json:"allow"`
	Rule       int  `json:"rule"`
	Unresolved bool `json:"unresolved,omitempty"`
}

func validateAnswers(names []string, d *spec.AccessDNS) error {
	if d == nil {
		if len(names) == 0 {
			return nil
		}
		return errors.New("缺少访问域名快照")
	}
	if len(names) != len(d.Answers) || len(names) == 0 {
		return errors.New("访问域名快照的主机数不匹配")
	}
	for _, name := range names {
		a, ok := d.Answers[name]
		if !ok || a.NoA && len(a.IPv4) != 0 || a.NoAAAA && len(a.IPv6) != 0 || a.NoA && a.NoAAAA {
			return errors.New("访问域名快照格式无效")
		}
		for i, entries := range [][]string{a.IPv4, a.IPv6} {
			if len(entries) > MaxFamily {
				return errors.New("域名解析地址过多")
			}
			for j, v := range entries {
				ip, err := netip.ParseAddr(v)
				if err != nil || !GoodIP(ip) || ip.Is4() != (i == 0) || ip.String() != v || j > 0 && v <= entries[j-1] {
					return errors.New("访问域名快照含异常或重复地址")
				}
			}
		}
	}
	return nil
}

// Prefixes of the same family are either disjoint or nested. Keep the
// outermost prefix at each start, then only its predecessor can contain ip.
func disjoint(nets []netip.Prefix) []netip.Prefix {
	slices.SortFunc(nets, func(a, b netip.Prefix) int {
		if n := a.Addr().Compare(b.Addr()); n != 0 {
			return n
		}
		return a.Bits() - b.Bits()
	})
	out := nets[:0]
	for _, p := range nets {
		if len(out) == 0 || !out[len(out)-1].Contains(p.Addr()) {
			out = append(out, p)
		}
	}
	return out
}

func (r *rule) contains(ip netip.Addr) bool {
	if r.hosts[ip] {
		return true
	}
	if len(r.nets) <= 4 {
		for _, p := range r.nets {
			if p.Contains(ip) {
				return true
			}
		}
		return false
	}
	i := sort.Search(len(r.nets), func(i int) bool { return ip.Less(r.nets[i].Addr()) })
	return i > 0 && r.nets[i-1].Contains(ip)
}

func compile(g spec.AccessGroup, answers map[string]spec.AccessAnswer) (*compiled, error) {
	c := &compiled{allow: g.Default == "allow"}
	if slices.ContainsFunc(g.Rules, usesGeo) {
		var err error
		if c.db, err = geodata.Builtin(); err != nil {
			return nil, err
		}
	}
	for _, v := range g.Rules {
		r := rule{AccessRule: v}
		if len(v.Sources) > 0 {
			r.hosts = map[netip.Addr]bool{}
		}
		for _, s := range v.Sources {
			if strings.Contains(s, "/") {
				r.nets = append(r.nets, netip.MustParsePrefix(s))
			} else if ip, e := netip.ParseAddr(s); e == nil {
				r.hosts[ip] = true
			} else {
				a := answers[s]
				r.unresolved4 = r.unresolved4 || len(a.IPv4) == 0 && !a.NoA
				r.unresolved6 = r.unresolved6 || len(a.IPv6) == 0 && !a.NoAAAA
				for _, set := range [][]string{a.IPv4, a.IPv6} {
					for _, value := range set {
						r.hosts[netip.MustParseAddr(value)] = true
					}
				}
			}
		}
		r.nets = disjoint(r.nets)
		c.rules = append(c.rules, r)
	}
	return c, nil
}

func (c *compiled) decide(ip netip.Addr) Decision {
	ip = ip.Unmap()
	if !GoodIP(ip) {
		return Decision{}
	}
	var geo geodata.Result
	if c.db != nil {
		geo = c.db.Lookup(ip)
	}
	for i := range c.rules {
		r := &c.rules[i]
		if len(r.Regions) > 0 {
			_, ok := slices.BinarySearch(r.Regions, geo.Country)
			if !ok && geo.Province != "" {
				_, ok = slices.BinarySearch(r.Regions, "CN-"+geo.Province)
			}
			if !ok {
				continue
			}
		}
		if len(r.Operators) > 0 && !slices.Contains(r.Operators, OperatorID(geo.ASN)) {
			continue
		}
		if len(r.ASNs) > 0 {
			if _, ok := slices.BinarySearch(r.ASNs, int64(geo.ASN)); !ok {
				continue
			}
		}
		if len(r.Sources) > 0 && !r.contains(ip) {
			// Never skip a not-yet-resolved deny and reach a permissive
			// fallback. A known absence of this family is a valid non-match.
			if r.Action == "deny" && (ip.Is4() && r.unresolved4 || ip.Is6() && r.unresolved6) {
				return Decision{Rule: i + 1, Unresolved: true}
			}
			continue
		}
		return Decision{Allow: r.Action == "allow", Rule: i + 1}
	}
	return Decision{Allow: c.allow}
}

// New validates the complete snapshot before the driver binds any ports.
func New(groups []spec.AccessGroup, dns *spec.AccessDNS) (*Runtime, error) {
	canonical, err := Normalize(groups)
	if err != nil {
		return nil, err
	}
	v := &Runtime{groups: canonical, names: Domains(canonical), rev: map[string]string{}}
	for _, g := range canonical {
		v.rev[g.ID] = Revision(g)
	}
	if err = v.Refresh(dns); err != nil {
		return nil, err
	}
	return v, nil
}

func (v *Runtime) Valid(id, revision string) bool {
	return v != nil && revision != "" && v.rev[id] == revision
}

// Refresh swaps one immutable table for every port at once. It neither looks
// up hosts on the forwarding path nor mutates live sessions or traffic meters.
func (v *Runtime) Refresh(d *spec.AccessDNS) error {
	return v.Store(d, nil)
}

// Store prepares the whole replacement before the caller durably commits it.
func (v *Runtime) Store(d *spec.AccessDNS, persist func() error) error {
	if err := validateAnswers(v.names, d); err != nil {
		return err
	}
	values := table{}
	var answers map[string]spec.AccessAnswer
	if d != nil {
		answers = d.Answers
	}
	for _, g := range v.groups {
		c, e := compile(g, answers)
		if e != nil {
			return e
		}
		values[g.ID] = c
	}
	if persist != nil {
		if err := persist(); err != nil {
			return err
		}
	}
	v.current.Store(&values)
	return nil
}
func (v *Runtime) Match(id string, ip netip.Addr) Decision {
	if v != nil {
		if current := v.current.Load(); current != nil {
			if c := (*current)[id]; c != nil {
				return c.decide(ip)
			}
		}
	}
	return Decision{}
}

// AllowsAll checks a complete answer against one table, even if a DNS
// refresh commits concurrently. No partial answer can authorize a dial.
func (v *Runtime) AllowsAll(id string, ips []netip.Addr) bool {
	if v == nil || len(ips) == 0 {
		return false
	}
	table := v.current.Load()
	if table == nil {
		return false
	}
	g := (*table)[id]
	if g == nil {
		return false
	}
	for _, ip := range ips {
		if !g.decide(ip).Allow {
			return false
		}
	}
	return true
}
