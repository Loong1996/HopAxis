package control

import (
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The method policy is outside the catalog. Restoring a revision, publishing
// an offer, and changing the controller's directory cannot undo a restriction.
type forwardMethod struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

var forwardMethods = []forwardMethod{
	{"driver/native", "内置转发"}, {"driver/gost", "GOST"}, {"driver/realm", "Realm"}, {"driver/socat", "socat"},
	{"driver/nginx", "Nginx"}, {"driver/iptables", "iptables"}, {"driver/nftables", "nftables"}, {"driver/external", "本机传输服务"},
	{"driver/fxp-v1", "FXP V1"}, {"driver/fxp-v2udp", "FXP V2 UDP"}, {"driver/fxp-v3", "FXP V3"},
	{"mode/direct", "普通直连"}, {"mode/mapping", "商家映射"}, {"mode/forward", "正向隧道"}, {"mode/reverse", "反向连接"},
	{"mode/chain", "多级中转"}, {"mode/exits", "多出口"}, {"mode/private", "WireGuard 专网"}, {"mode/stream", "Nginx Stream 隧道"},
	{"mode/publish", "内网发布"}, {"mode/managed-nat", "Netfilter 计费转发"}, {"protocol/tcp", "TCP"}, {"protocol/udp", "UDP"},
}

func normalizeMethods(keys []string) ([]string, error) {
	out := slices.Clone(keys)
	slices.Sort(out)
	for i, key := range out {
		if i > 0 && key == out[i-1] || !slices.ContainsFunc(forwardMethods, func(v forwardMethod) bool { return key == v.ID }) {
			return nil, problem(422, "未知或重复的转发方式，请刷新后重试")
		}
	}
	return out, nil
}

func methodMatch(t spec.Template, key string) bool {
	if driver, ok := strings.CutPrefix(key, "driver/"); ok {
		return driver == t.Driver || spec.ManagedNAT(t.Driver) && driver+"-managed" == t.Driver
	}
	if proto, ok := strings.CutPrefix(key, "protocol/"); ok {
		return proto == t.Protocol || t.Protocol == "both"
	}
	reversed := t.Policy != nil && t.Policy.Strategy == "reverse"
	if key == "mode/managed-nat" {
		return spec.ManagedNAT(t.Driver)
	}
	if key == "mode/publish" {
		return reversed && t.Policy.PublishPrivate
	}
	if key == "mode/private" {
		return t.WireGuard != ""
	}
	if key == "mode/stream" {
		return t.StreamProfile != ""
	}
	if key == "mode/reverse" {
		return reversed
	}
	if key == "mode/exits" {
		return t.ExitGroup != "" || t.Policy != nil && len(t.Policy.Exits) > 1
	}
	path := func(p spec.Path) bool {
		depth := len(p.Hops)
		if t.Policy != nil || t.ExitGroup != "" {
			depth++
		}
		switch key {
		case "mode/mapping":
			return p.Mapping != "" || t.Policy != nil && slices.ContainsFunc(t.Policy.Exits, func(x string) bool { return strings.HasPrefix(x, "@") })
		case "mode/direct":
			return depth == 0 && p.Mapping == "" && t.StreamProfile == ""
		case "mode/chain":
			return depth > 1
		case "mode/forward":
			return !reversed && (depth > 0 || t.StreamProfile != "")
		}
		return false
	}
	return t.GroupPath != nil && path(*t.GroupPath) || slices.ContainsFunc(t.Paths, path)
}

func (p targetPolicy) index(c spec.Catalog) targetIndex {
	x := indexTargets(c, p.Targets)
	if len(p.DisabledMethods) == 0 {
		return x
	}
	for _, t := range c.Templates {
		for _, m := range p.DisabledMethods {
			if methodMatch(t, m) {
				x.mappings[t.ID] = append(x.mappings[t.ID], targetHit{"method", m})
			}
		}
	}
	return x
}

// New and modified templates must be usable. Already deployed resources stay
// visible to operators, who can still deactivate or retire their services.
func guardMethodTemplates(old, next spec.Catalog, disabled []string) error {
	if len(disabled) == 0 {
		return nil
	}
	prev := make(map[string]spec.Template, len(old.Templates))
	for _, t := range old.Templates {
		prev[t.ID] = t
	}
	for _, t := range next.Templates {
		if prior, ok := prev[t.ID]; ok && reflect.DeepEqual(t, prior) {
			continue
		}
		if slices.ContainsFunc(disabled, func(k string) bool { return methodMatch(t, k) }) {
			return problem(409, "该模板使用了全局停用的转发方式，请改用其他内核、协议或路径")
		}
	}
	return nil
}

func guardSaleMethods(db persist.DB, c spec.Catalog, id string, g *selfGrant) error {
	policy, e := loadTargetPolicy(db)
	if e != nil {
		return e
	}
	if len(policy.DisabledMethods) == 0 {
		return nil
	}
	for _, t := range c.Templates {
		relevant := t.ID == id && id != "" || g != nil && slices.ContainsFunc(g.Templates, func(x selfOption) bool { return x.ID == t.ID })
		if relevant && slices.ContainsFunc(policy.DisabledMethods, func(k string) bool { return methodMatch(t, k) }) {
			return problem(409, "套餐中的转发方式已暂停，请选择其他套餐或联系管理员")
		}
	}
	return nil
}

func validateStoredMethods(p targetPolicy) error {
	keys, e := normalizeMethods(p.DisabledMethods)
	if e != nil || !slices.Equal(keys, p.DisabledMethods) {
		return errors.New("全局转发方式配置无效")
	}
	return nil
}
