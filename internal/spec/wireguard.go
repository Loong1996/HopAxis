package spec

import (
	"fmt"
	"net/netip"
	"regexp"
)

var wgName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)

func WireGuardName(s string) bool { return wgName.MatchString(s) }

func WireGuardIP(ip netip.Addr) bool {
	return ip.IsPrivate() && !ip.Is4In6() && ip.Zone() == ""
}

// WireGuard configuration is provisioned locally. Templates never carry keys.
func ValidateWireGuard(t Template) error {
	if t.WireGuard == "" {
		return nil
	}
	if !WireGuardName(t.WireGuard) {
		return fmt.Errorf("WireGuard 配置名格式错误")
	}
	if t.Policy != nil {
		switch t.Policy.Strategy {
		case "round_robin", "failover", "latency":
			if t.Driver != "gost" {
				return fmt.Errorf("WireGuard 多出口需要使用 GOST")
			}
		default:
			return fmt.Errorf("WireGuard 不支持反向或未知出口策略")
		}
	}
	for _, p := range t.Paths {
		switch t.Driver {
		case "native":
			if len(p.Hops) != 0 || p.Mapping != "" {
				return fmt.Errorf("内置 WireGuard 仅支持直达已授权的私网 IP")
			}
		case "gost":
			if t.Policy == nil && len(p.Hops) == 0 {
				return fmt.Errorf("GOST over WireGuard 需要自管中转或多出口策略")
			}
		default:
			return fmt.Errorf("WireGuard 仅支持内置直转或 GOST 共享隧道")
		}
	}
	return nil
}
