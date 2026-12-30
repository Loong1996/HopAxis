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
		case "reverse":
			if (t.Driver != "gost" && t.Driver != "fxp-v2udp") || len(t.Paths) != 1 || len(t.Policy.Exits) != 1 || len(t.Paths[0].Hops) != 0 || t.Carrier != "" {
				return fmt.Errorf("WireGuard 反向承载要求单入口、单出口且无固定中转")
			}
			if t.Policy.ReverseAddress != "" {
				ip, err := netip.ParseAddr(t.Policy.ReverseAddress)
				if err != nil || !WireGuardIP(ip) {
					return fmt.Errorf("反向入口须指定对端获准访问的 WireGuard 私网地址")
				}
			}
		case "round_robin", "failover", "latency", "random", "ip_hash":
			if t.Driver != "gost" && !FXPDriver(t.Driver) {
				return fmt.Errorf("WireGuard 多出口需要使用 GOST 或 FXP")
			}
		default:
			return fmt.Errorf("WireGuard 不支持该出口策略")
		}
	}
	for _, p := range t.Paths {
		switch t.Driver {
		case "native":
			if len(p.Hops) != 0 || p.Mapping != "" {
				return fmt.Errorf("内置 WireGuard 仅支持直达已授权的私网 IP")
			}
		case "gost", "fxp-v1", "fxp-v2udp", "fxp-v3":
			if t.Policy == nil && len(p.Hops) == 0 {
				return fmt.Errorf("GOST over WireGuard 需要自管中转或多出口策略")
			}
		default:
			return fmt.Errorf("WireGuard 仅支持内置直转或 GOST 共享隧道")
		}
	}
	return nil
}
