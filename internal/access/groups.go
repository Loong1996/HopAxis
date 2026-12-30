// Package access compiles the source rules shared by the planner, controller
// preview and user-space Node listeners. It performs no network I/O.
package access

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	MaxGroups  = 256
	MaxDomains = 256
	MaxFamily  = 64
	MaxRules   = 64
)

//go:embed operators.json
var operatorData []byte

type Operator struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Ranges [][2]uint32 `json:"ranges"`
}

var Operators = sync.OnceValue(func() []Operator {
	var out []Operator
	if err := json.Unmarshal(operatorData, &out); err != nil {
		panic(err)
	}
	return out
})

var operatorIndex = sync.OnceValue(func() map[uint32]string {
	out := map[uint32]string{}
	for _, op := range Operators() {
		for _, r := range op.Ranges {
			for i := r[0]; i <= r[1]; i++ {
				out[i] = op.ID
			}
		}
	}
	return out
})

func OperatorID(asn uint32) string { return operatorIndex()[asn] }

func GoodIP(ip netip.Addr) bool {
	return ip.IsValid() && ip.Zone() == "" && !ip.Is4In6() && !ip.IsUnspecified() && !ip.IsMulticast() && ip != netip.AddrFrom4([4]byte{255, 255, 255, 255})
}

func source(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if ip, err := netip.ParseAddr(raw); err == nil && GoodIP(ip) {
		return ip.String(), nil
	}
	if p, err := netip.ParsePrefix(raw); err == nil && !p.Addr().Is4In6() && p == p.Masked() && !p.Addr().IsMulticast() {
		if !p.IsSingleIP() {
			return p.String(), nil
		}
		if GoodIP(p.Addr()) {
			return p.Addr().String(), nil
		}
	}
	if name, err := spec.SelfDomain(strings.TrimSuffix(raw, ".")); err == nil {
		return name, nil
	}
	return "", errors.New("来源请填写有效 IP、对齐的 CIDR 或完整域名，不含端口和通配符")
}

func clean(s string, n int) bool {
	return s == strings.TrimSpace(s) && utf8.ValidString(s) && utf8.RuneCountInString(s) <= n && strings.IndexFunc(s, unicode.IsControl) < 0
}

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

func decision(s string) bool { return s == "allow" || s == "deny" }

func normalizeList(values []string, parse func(string) (string, error)) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(values))
	for _, v := range values {
		s, err := parse(v)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func region(value string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(value))
	if strings.HasPrefix(v, "CN-") && geodata.KnownProvince(v[3:]) {
		return v, nil
	}
	countries, e := geodata.Countries()
	if e != nil {
		return "", e
	}
	if !slices.Contains(countries, v) {
		return "", errors.New("地址库中没有这个国家、地区或省份代码")
	}
	return v, nil
}
func operator(value string) (string, error) {
	if !slices.ContainsFunc(Operators(), func(v Operator) bool { return v.ID == value }) {
		return "", errors.New("运营商未收录，请改用 ASN")
	}
	return value, nil
}

func normalizeRule(v spec.AccessRule) (spec.AccessRule, error) {
	if !decision(v.Action) || !clean(v.Note, 80) {
		return v, errors.New("请选择允许或拒绝，备注最多 80 字")
	}
	if len(v.Sources)+len(v.Regions)+len(v.Operators)+len(v.ASNs) == 0 {
		return v, errors.New("请至少添加一个匹配条件，其他来源由默认动作决定")
	}
	if len(v.Sources) > 1024 || len(v.Regions) > 320 || len(v.Operators) > len(Operators()) || len(v.ASNs) > 256 {
		return v, errors.New("条件过多，每条最多 1024 个来源、320 个地区、256 个 ASN")
	}
	var e error
	if v.Sources, e = normalizeList(v.Sources, source); e != nil {
		return v, e
	}
	if v.Regions, e = normalizeList(v.Regions, region); e != nil {
		return v, e
	}
	if v.Operators, e = normalizeList(v.Operators, operator); e != nil {
		return v, e
	}
	if len(v.ASNs) == 0 {
		v.ASNs = nil
	} else {
		v.ASNs = slices.Clone(v.ASNs)
		slices.Sort(v.ASNs)
		if v.ASNs[0] < 1 || v.ASNs[len(v.ASNs)-1] >= 4294967295 {
			return v, errors.New("ASN 须为 1 到 4294967294 的整数")
		}
		v.ASNs = slices.Compact(v.ASNs)
	}
	return v, nil
}

// Normalize returns a fresh canonical catalog. Reordering rules changes the
// decision. Reordering or repeating terms within a rule does not.
func Normalize(groups []spec.AccessGroup) ([]spec.AccessGroup, error) {
	if len(groups) == 0 {
		return nil, nil
	}
	if len(groups) > MaxGroups {
		return nil, errors.New("访问规则组最多 256 个")
	}
	out := slices.Clone(groups)
	ids, names := map[string]bool{}, map[string]bool{}
	total, domainTerms := 0, 0
	for i := range out {
		g := &out[i]
		name := strings.ToLower(g.Name)
		if !idPattern.MatchString(g.ID) || ids[g.ID] || g.Name == "" || !clean(g.Name, 64) || names[name] {
			return nil, errors.New("访问规则组的编号和名称须唯一，名称限 64 字")
		}
		ids[g.ID], names[name] = true, true
		if !decision(g.Default) || len(g.Rules) < 1 || len(g.Rules) > MaxRules {
			return nil, fmt.Errorf("规则组 %s 需要 1 至 64 条规则和明确的默认动作", g.Name)
		}
		g.Rules = slices.Clone(g.Rules)
		for k, r := range g.Rules {
			total += len(r.Sources) + len(r.Regions) + len(r.Operators) + len(r.ASNs)
			if total > 16384 {
				return nil, errors.New("整个目录的访问控制条件超过 16384 项")
			}
			v, e := normalizeRule(r)
			if e != nil {
				return nil, fmt.Errorf("规则组 %s 第 %d 条 · %w", g.Name, k+1, e)
			}
			for _, item := range v.Sources {
				if _, err := netip.ParseAddr(item); err != nil && !strings.Contains(item, "/") {
					domainTerms++
				}
			}
			if domainTerms > 2048 {
				return nil, errors.New("域名引用合计超过 2048 次，请复用规则组")
			}
			g.Rules[k] = v
		}
	}
	if len(Domains(out)) > MaxDomains {
		return nil, errors.New("访问控制最多使用 256 个不同域名")
	}
	b, _ := json.Marshal(out)
	if len(b) > 1<<20 {
		return nil, errors.New("访问规则组总大小超过 1 MiB")
	}
	return out, nil
}

func Domains(groups []spec.AccessGroup) []string {
	var names []string
	for _, g := range groups {
		for _, r := range g.Rules {
			for _, v := range r.Sources {
				if _, err := netip.ParseAddr(v); err != nil && !strings.Contains(v, "/") {
					names = append(names, v)
				}
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func usesGeo(r spec.AccessRule) bool { return len(r.Regions)+len(r.ASNs)+len(r.Operators) > 0 }

// Revision pins the exact matching inputs, including the database if used.
// A label or note change alone must not restart an active listener.
func Revision(g spec.AccessGroup) string {
	g.Name = ""
	g.Rules = slices.Clone(g.Rules)
	for i := range g.Rules {
		g.Rules[i].Note = ""
	}
	h := sha256.New()
	_ = json.NewEncoder(h).Encode(g)
	if slices.ContainsFunc(g.Rules, usesGeo) {
		h.Write([]byte(geodata.BuiltinDigest))
		if slices.ContainsFunc(g.Rules, func(r spec.AccessRule) bool { return len(r.Operators) > 0 }) {
			h.Write(operatorData)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
