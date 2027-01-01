package spec

import (
	"errors"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

const NodeSettingsFeature = "node-settings-v1"

// NodeSettings is a closed set of values, never a process environment. Nil
// means inherit the local policy. A zero port explicitly disables measurement.
type NodeSettings struct {
	ProbePort       *int            `json:"probe_port,omitempty"`
	NoTrace         bool            `json:"no_trace,omitempty"`
	TracePaths      []string        `json:"trace_paths,omitempty"`
	WGPeers         []string        `json:"wg_peers,omitempty"`
	Ingress         []string        `json:"ingress,omitempty"`
	Transports      []NodeTransport `json:"transports,omitempty"`
	NoHealth        bool            `json:"no_health,omitempty"`
	NoSources       bool            `json:"no_sources,omitempty"`
	NoKernelSources bool            `json:"no_kernel_sources,omitempty"`
}
type NodeTransport struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Target   string `json:"target"`
	Local    string `json:"local"`
	Health   string `json:"health,omitempty"`
}
type NodeSettingsCommand struct {
	Node     string       `json:"node"`
	ID       string       `json:"id"`
	Revision int64        `json:"revision"`
	Value    NodeSettings `json:"value"`
}
type NodeSettingsReceipt struct {
	ID       string `json:"id,omitempty"`
	Revision int64  `json:"revision,omitempty"`
	Code     string `json:"code,omitempty"`
}

func (v NodeSettings) Empty() bool {
	return v.ProbePort == nil && !v.NoTrace && !v.NoHealth && !v.NoSources && !v.NoKernelSources && len(v.TracePaths)+len(v.WGPeers)+len(v.Ingress)+len(v.Transports) == 0
}

func (v NodeSettings) Check() error {
	if v.ProbePort != nil && *v.ProbePort != 0 && (*v.ProbePort < 1024 || *v.ProbePort > 65535) {
		return errors.New("诊断端口应为 1024 至 65535，或选择自动与关闭")
	}
	if len(v.TracePaths) > 64 || len(v.WGPeers) > 128 || len(v.Ingress) > 256 || len(v.Transports) > 32 || v.NoTrace && len(v.TracePaths) != 0 {
		return errors.New("节点参数项目过多，或路由诊断关闭后仍选择了区段")
	}
	for i, path := range v.TracePaths {
		parts := strings.Split(path, "@")
		if len(path) > 464 || len(parts) != 3 || parts[0] == "" || parts[1] == "" || strings.ContainsAny(path, ", \t\r\n\x00") || slices.Contains(v.TracePaths[:i], path) {
			return errors.New("仅可选择不重复的自管诊断区段")
		}
		host, port, e := net.SplitHostPort(parts[2])
		n, err := strconv.ParseUint(port, 10, 16)
		if e != nil || err != nil || host == "" || n == 0 {
			return errors.New("诊断区段地址无效")
		}
	}
	for i, raw := range v.WGPeers {
		ip, e := netip.ParseAddr(raw)
		if e != nil {
			prefix, err := netip.ParsePrefix(raw)
			if err != nil || prefix.Bits() <= 0 || prefix.Masked().String() != raw {
				return errors.New("请填写规范的对端 IP 或网段，不允许全网段")
			}
			ip = prefix.Addr()
		}
		if ip.Is4In6() || ip.Zone() != "" || !ip.IsGlobalUnicast() && !ip.IsLoopback() || slices.Contains(v.WGPeers[:i], raw) {
			return errors.New("对端 IP 或网段无效或重复")
		}
	}
	for i, entry := range v.Ingress {
		proto, p, ok := strings.Cut(entry, "/")
		n, err := strconv.Atoi(p)
		if !ok || err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p || proto != "tcp" && proto != "udp" || slices.Contains(v.Ingress[:i], entry) {
			return errors.New("入站范围需为不重复的 tcp/端口 或 udp/端口")
		}
	}
	for i, item := range v.Transports {
		ep, e := netip.ParseAddrPort(item.Local)
		if e != nil || ep.String() != item.Local || ep.Port() < 1024 || (ep.Addr().String() != "127.0.0.1" && ep.Addr() != netip.IPv6Loopback()) ||
			!WireGuardName(item.Name) || len(item.Target) > 265 || item.Target == "" || strings.ContainsAny(item.Target, "@/?# \r\n\x00") ||
			!slices.Contains([]string{"tcp", "udp", "both"}, item.Protocol) || item.Health != "" && (item.Protocol == "udp" || item.Health != "tcp") {
			return errors.New("外置服务只接受具名固定目标和本机非特权回环端口，健康检查仅限 TCP")
		}
		for _, other := range v.Transports[:i] {
			if item.Name == other.Name || item.Local == other.Local && (item.Protocol == other.Protocol || item.Protocol == "both" || other.Protocol == "both") {
				return errors.New("外置服务名称或回环端口冲突")
			}
		}
	}
	return nil
}

func (v NodeSettings) AllowsWG(addr netip.Addr) bool {
	if len(v.WGPeers) == 0 {
		return true
	}
	for _, s := range v.WGPeers {
		if p, e := netip.ParsePrefix(s); e == nil && p.Contains(addr) {
			return true
		}
		if ip, e := netip.ParseAddr(s); e == nil && ip == addr {
			return true
		}
	}
	return false
}
func (v NodeSettings) AllowsTrace(listener, peer, endpoint string) bool {
	return !v.NoTrace && (len(v.TracePaths) == 0 || slices.Contains(v.TracePaths, listener+"@"+peer+"@"+endpoint))
}
