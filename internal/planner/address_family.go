package planner

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func checkFamilyShape(t spec.Template) error {
	if !spec.ValidFamily(t.ListenFamily) || !spec.ValidFamily(t.TargetFamily) {
		return errors.New("监听与回源地址族只能选择自动、IPv4 或 IPv6")
	}
	if t.ListenFamily == "" && t.TargetFamily == "" {
		return nil
	}
	if !slices.Contains([]string{"native", "gost", "realm", "socat", "nginx"}, t.Driver) || t.WireGuard != "" || t.Policy != nil || t.StreamProfile != "" ||
		slices.ContainsFunc(t.Paths, func(p spec.Path) bool { return p.Mapping != "" || len(p.Hops) > 0 }) {
		return errors.New("独立地址族仅适用于用户态直连，请检查隧道、专网和商家映射")
	}
	return nil
}
func entryBinding(n *node, family string) (string, error) {
	if family == "" {
		return n.Bind, nil
	}
	ipv4 := family == "ipv4"
	if n.address.IsValid() && n.address.Is4() != ipv4 {
		return "", fmt.Errorf("入口 %s 对外 IP 不匹配所选地址族，请改用匹配的 IP 或双栈域名", n.ID)
	}
	b, e := netip.ParseAddr(n.Bind)
	if e != nil || !b.IsUnspecified() && b.Is4() != ipv4 {
		return "", fmt.Errorf("不能覆盖节点 %s 的指定监听 IP", n.ID)
	}
	if !b.IsUnspecified() || b.Is4() == ipv4 {
		return n.Bind, nil
	}
	if ipv4 {
		return "0.0.0.0", nil
	}
	return "::", nil
}
func (inv *inventory) checkFamilies(t spec.Template, s *spec.Service) error {
	if t.ListenFamily != "" && s.ListenFamily != "" && t.ListenFamily != s.ListenFamily || t.TargetFamily != "" && s.TargetFamily != "" && t.TargetFamily != s.TargetFamily {
		return errors.New("线路地址族与模板指定的范围冲突")
	}
	if s.ListenFamily == "" {
		s.ListenFamily = t.ListenFamily
	}
	if s.TargetFamily == "" {
		s.TargetFamily = t.TargetFamily
	}
	if s.ListenFamily == "" && s.TargetFamily == "" {
		return nil
	}
	t.ListenFamily, t.TargetFamily = s.ListenFamily, s.TargetFamily
	if err := checkFamilyShape(t); err != nil {
		return err
	}
	if s.ListenFamily != "" {
		for _, p := range t.Paths {
			bind, e := entryBinding(inv.nodes[p.Entry], s.ListenFamily)
			if e != nil {
				return e
			}
			if err := checkListenSources(t, bind); err != nil {
				return err
			}
		}
	}
	if s.TargetFamily != "" {
		targets := []string{s.Target}
		if s.Targets != nil {
			targets = s.Targets.Addresses
		}
		for _, target := range targets {
			h, _, _ := net.SplitHostPort(target)
			if a, e := netip.ParseAddr(h); e == nil && a.Is4() != (s.TargetFamily == "ipv4") {
				return errors.New("落地 IP 与所选回源地址族不符")
			}
		}
	}
	return nil
}
func checkListenSources(t spec.Template, bind string) error {
	same := func(s string) bool { return strings.Contains(s, ":") == strings.Contains(bind, ":") }
	if t.Transport != nil && t.Transport.ProxyReceive {
		if !slices.ContainsFunc(t.Transport.ProxyTrusted, same) {
			return fmt.Errorf("可信代理未匹配监听地址族")
		}
	} else if t.AccessGroup == "" && !slices.ContainsFunc(t.Allow, same) {
		return fmt.Errorf("允许来源中没有与监听地址 %s 匹配的地址族", bind)
	}
	return nil
}
