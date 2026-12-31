// Package ingress limits the plugin's authority to this node's current
// managed business sockets. It cannot accept arbitrary packet-filter input.
package ingress

import (
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	Lease    = 60 * time.Second
	Renew    = 15 * time.Second
	MaxRules = 64
)

func Protected(port int) bool {
	return port < 1024 || port > 65535 || port == 2222 || port == 9800 || port == 9810
}

func Options(node string, listeners []spec.Listener) []spec.IngressRule {
	result := []spec.IngressRule{}
	for _, l := range listeners {
		if l.NodeID != node || l.Role != "entry" || l.ServiceID == "" || l.ID == "" || Protected(l.Port) || l.Strategy == "reverse-exit" {
			continue
		}
		// Only select the exact business tuple. A driver change must not
		// inherit the previous socket's grant. No NAT or external profiles.
		driver := l.Driver
		switch driver {
		case "native":
			driver = ""
		case "gost", "realm", "socat", "nginx":
			if l.ExternalProfile != "" || l.RelayHop || l.WireGuard != "" || l.FXP != nil || l.SelfTargets != nil || len(l.Shared) > 0 || l.DrainService != "" || strings.HasPrefix(l.Strategy, "reverse") {
				continue
			}
		default:
			continue
		}
		a, e := netip.ParseAddr(l.Bind)
		if e != nil || a.Zone() != "" || a.Is4In6() || a.IsMulticast() || a.IsLoopback() {
			continue
		}
		for _, protocol := range []string{"tcp", "udp"} {
			if l.Protocol != "both" && l.Protocol != protocol {
				continue
			}
			result = append(result, spec.IngressRule{Driver: driver, Listener: l.ID, Service: l.ServiceID, Bind: a.String(), Port: l.Port, Protocol: protocol})
		}
	}
	return result
}
func Selection(p spec.IngressPolicy) geodata.Selection {
	return geodata.Selection{Mainland: p.Mainland, Provinces: p.Provinces, ASNs: p.ASNs, Add: p.Add, Exclude: p.Exclude}
}

// Authorize compares normalized, typed fields with the exact assignment in
// effect. A new listener reusing the same port needs another approval.
func Authorize(node string, listeners []spec.Listener, p spec.IngressPolicy) error {
	if len(p.Rules) == 0 || len(p.Rules) > MaxRules || (p.Backend != "nft" && p.Backend != "iptables") {
		return errors.New("后端或规则数量无效")
	}
	if len(p.Digest) != 64 {
		return errors.New("缺少已核验的地址库摘要")
	}
	if err := Selection(p).Validate(); err != nil {
		return err
	}
	options := Options(node, listeners)
	seen := map[spec.IngressRule]bool{}
	active := false
	for _, v := range p.Rules {
		switch v.Mode {
		case "filter", "deny":
			active = true
		case "open":
		default:
			return errors.New("端口策略无效")
		}
		v.Mode = ""
		if seen[v] || !slices.Contains(options, v) {
			return errors.New("重复、受保护或已变化的业务入口")
		}
		seen[v] = true
	}
	if !active {
		return errors.New("没有需要限制的端口，请使用清除操作")
	}
	return nil
}

func Networks(db *geodata.Database, p spec.IngressPolicy) (geodata.Networks, error) {
	if db == nil || db.Metadata().Digest != p.Digest {
		return geodata.Networks{}, errors.New("控制器和本机入站地址库摘要不一致")
	}
	sets, e := db.Select(Selection(p))
	if e != nil {
		return sets, e
	}
	for _, v := range p.Rules {
		if v.Mode != "filter" {
			continue
		}
		a, e := netip.ParseAddr(v.Bind)
		if e != nil || a.Is4() && len(sets.IPv4) == 0 || a.Is6() && len(sets.IPv6) == 0 {
			return geodata.Networks{}, errors.New("所选协议族的白名单为空，请改用明确的拒绝策略或补充网段")
		}
	}
	return sets, nil
}

func PortScope(text string) (map[string]bool, error) {
	parts := strings.Split(text, ",")
	result := map[string]bool{}
	for _, part := range parts {
		proto, port, ok := strings.Cut(part, "/")
		n, e := strconv.Atoi(port)
		if !ok || e != nil || Protected(n) || strconv.Itoa(n) != port || proto != "tcp" && proto != "udp" || result[part] || len(result) >= 256 {
			return nil, errors.New("无效的本地入站端口授权")
		}
		result[part] = true
	}
	return result, nil
}
func WithinScope(ports map[string]bool, protected map[int]bool, p spec.IngressPolicy) error {
	for _, v := range p.Rules {
		if v.Mode == "open" {
			continue
		}
		if !ports[v.Protocol+"/"+strconv.Itoa(v.Port)] || protected[v.Port] || Protected(v.Port) {
			return errors.New("本机未授权该业务协议与端口，或与管理通道冲突")
		}
	}
	return nil
}
