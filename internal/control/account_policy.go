package control

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type accountAccess struct {
	spec.AccountThresholds
	NoCreate     bool     `json:"no_create,omitempty"`
	MaxRules     int      `json:"max_rules,omitempty"`
	MaxPorts     int      `json:"max_ports,omitempty"`
	Drivers      []string `json:"drivers,omitempty"`
	Tunnels      []string `json:"tunnels,omitempty"`
	AllowReset   bool     `json:"allow_reset,omitempty"`
	DisplayCycle string   `json:"display_cycle,omitempty"`
	OverMbps     int      `json:"over_mbps,omitempty"`
	Cooldown     int      `json:"cooldown,omitempty"`
}

func (r accountLimitRule) restricted() bool {
	return r.NoCreate || r.MaxRules > 0 || r.MaxPorts > 0 || len(r.Drivers) > 0 || len(r.Tunnels) > 0
}
func (r accountLimitRule) onNode() bool {
	return r.Enabled && (r.QuotaBytes > 0 || r.Dynamic != nil || r.admission() || r.Expires > 0)
}
func (r accountLimitRule) expired(now time.Time) bool {
	return r.Enabled && r.Expires > 0 && now.Unix() >= r.Expires
}
func (r accountLimitRule) checkAccess() error {
	if !r.AccountThresholds.Valid(r.MaxIPs) || r.MaxRules < 0 || r.MaxRules > spec.MaxServices || r.MaxPorts < 0 || r.MaxPorts > 1000000 {
		return errors.New("请核对账户到期时间、名额和活跃来源门槛。设置门槛前请填写来源 IP 上限")
	}
	if r.OverMbps < 0 || r.OverMbps > 1000000 || r.OverMbps > 0 && r.QuotaBytes == 0 || r.Cooldown < 0 || r.Cooldown > 86400 || r.Cooldown > 0 && r.Dynamic == nil {
		return errors.New("超额限速需设置共享额度，冷却时间需开启动态限速且不超过一天")
	}
	if !slices.Contains([]string{"", "daily", "weekly", "monthly"}, r.DisplayCycle) {
		return errors.New("展示周期不正确")
	}
	valid := func(items, allowed []string) bool {
		for i, id := range items {
			if !slices.Contains(allowed, id) || slices.Contains(items[:i], id) {
				return false
			}
		}
		return true
	}
	if !valid(r.Drivers, []string{"native", "realm", "gost", "nginx", "socat", "fxp-v1", "fxp-v2udp", "fxp-v3", "external", "nftables-managed", "iptables-managed", "nftables", "iptables"}) ||
		!valid(r.Tunnels, []string{"direct", "relay", "reverse", "wireguard", "external"}) {
		return errors.New("驱动或隧道类型无效或重复")
	}
	return nil
}
func tunnelClass(t spec.Template) string {
	switch {
	case t.Driver == "external":
		return "external"
	case t.Policy != nil && t.Policy.Strategy == "reverse":
		return "reverse"
	case t.WireGuard != "":
		return "wireguard"
	case t.Policy != nil || spec.FXPDriver(t.Driver) || slices.ContainsFunc(t.Paths, func(p spec.Path) bool { return len(p.Hops) > 0 || len(p.HopCandidates) > 0 }):
		return "relay"
	}
	return "direct"
}
func (r accountLimitRule) allows(t spec.Template) bool {
	if !r.Enabled {
		return true
	}
	return (len(r.Drivers) == 0 || slices.Contains(r.Drivers, t.Driver)) &&
		(len(r.Tunnels) == 0 || slices.Contains(r.Tunnels, tunnelClass(t)) && (t.WireGuard == "" || slices.Contains(r.Tunnels, "wireguard")))
}

// Count each logical rule once and each path's public listening port once,
// including paused self-service rules. Stopping/removing is always allowed.
func checkAccountCatalog(tx *sql.Tx, account string, prev, next spec.Catalog, additional ...string) error {
	return accountCatalogWithHolds(tx, account, prev, next, nil, "", additional...)
}

func accountCatalogWithHolds(tx *sql.Tx, account string, prev, next spec.Catalog, holds map[string]spec.SelfPortHold, order string, additional ...string) error {
	rules, e := accountLimitRules(tx)
	if e != nil {
		return e
	}
	r := rules[account]
	if !r.Enabled {
		return nil
	}
	owners := map[string]bool{"portal-" + account: true, "selfservice-" + account: true}
	grants, e := meteredLoad(tx)
	if e != nil {
		return e
	}
	for _, g := range grants {
		if g.Account == account && g.End == "" && g.State != "failed" {
			owners["metered-"+g.ID] = true
		}
	}
	for _, id := range additional {
		owners[id] = true
	}
	old := map[string]spec.Service{}
	for _, v := range prev.Services {
		if owners[v.Owner] {
			old[v.ID] = v
		}
	}
	count, ports := 0, 0
	if r.MaxRules > 0 || r.MaxPorts > 0 {
		if holds == nil {
			staged := snapshot{Catalog: next}
			if e = attachSelfHolds(tx, &staged); e != nil {
				return e
			}
			holds = staged.Plan.SelfHolds
		}
		for _, h := range holds {
			if h.Owner == "selfservice-"+account {
				for _, perNode := range h.Ports {
					ports += len(perNode)
				}
			}
		}
		direct, e := directHolds(tx)
		if e != nil {
			return e
		}
		for key, h := range direct {
			if h.Owner == "portal-"+account && key != "direct-"+order {
				count++
				for _, perNode := range h.Ports {
					ports += len(perNode)
				}
			}
		}
	}
	for _, v := range next.Services {
		if !owners[v.Owner] || v.Disabled && strings.HasPrefix(v.Owner, "portal-") {
			continue
		}
		before, exists := old[v.ID]
		create := !exists || before.Owner != v.Owner || before.Disabled && !v.Disabled && strings.HasPrefix(v.Owner, "portal-")
		if create && r.NoCreate {
			return problem(403, "账户已停止新增规则")
		}
		if r.expired(time.Now()) && (create || !v.Disabled && before.Disabled) {
			return problem(403, "账户已到期，不能新增或恢复线路")
		}
		t := selfTemplateByID(next, v.TemplateID)
		if (!v.Disabled || create || before.TemplateID != v.TemplateID) && !r.allows(t) {
			return problem(403, "账户未获准使用此驱动或隧道类别")
		}
		count++
		// A rule using its own reserved segment does not consume another
		// slot. Never cancel a hold based on a matching numeric port alone.
		if len(t.Paths) == 0 {
			ports++
		}
		for _, path := range t.Paths {
			if v.Self != nil {
				h := holds[v.Self.Source]
				if h.Owner == v.Owner && h.First <= v.Port && v.Port <= h.Last && len(h.Ports[path.Entry]) > 0 {
					continue
				}
			}
			ports++
		}
	}
	if r.MaxRules > 0 && count > r.MaxRules || r.MaxPorts > 0 && ports > r.MaxPorts {
		return problem(409, "超过账户的总规则数或入口总端口上限")
	}
	return nil
}

func checkAccountProduct(tx *sql.Tx, account string, c spec.Catalog, g selfGrant, creating bool) error {
	rules, e := accountLimitRules(tx)
	if e != nil {
		return e
	}
	r := rules[account]
	if r.expired(time.Now()) || r.Enabled && creating && r.NoCreate {
		return problem(403, "账户已到期或禁止新增线路")
	}
	for _, option := range g.Templates {
		t := selfTemplateByID(c, option.ID)
		if !r.allows(t) {
			return problem(403, "账户策略不允许此商品的驱动或隧道类别")
		}
		dynamic := g.Limits != nil && g.Limits.ProductRate != (spec.ProductRate{})
		if !dynamic && !r.onNode() {
			continue
		}
		for _, path := range t.Paths {
			st, e := status(tx, path.Entry)
			if e != nil {
				return e
			}
			if !t.Meter && (r.needsMeter() || dynamic && g.Limits.TriggerMbps > 0) || dynamic && !slices.Contains(st.Drivers, spec.AccountPolicyFeature) || r.onNode() && !r.supported(st) {
				return problem(409, "商品入口无法执行当前策略，请联系管理员核对入口计量及节点版本")
			}
		}
	}
	return nil
}
