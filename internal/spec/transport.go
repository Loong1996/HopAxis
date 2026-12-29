package spec

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"
)

// Transport options are interpreted exactly once, on the client-facing
// listener. All intermediate hops carry the resulting byte stream unchanged.
type Transport struct {
	ProxyReceive  bool     `json:"proxy_receive,omitempty"`
	ProxyTrusted  []string `json:"proxy_trusted,omitempty"`
	ProxySend     string   `json:"proxy_send,omitempty"`
	FastOpen      bool     `json:"fast_open,omitempty"`
	TLSServerName string   `json:"tls_server_name,omitempty"`
	WebSocketPath string   `json:"websocket_path,omitempty"`
}

func (t *Transport) Validate(protocol, driver string) error {
	if t == nil {
		return nil
	}
	if driver == "iptables" || driver == "nftables" || protocol != "tcp" {
		return errors.New("传输选项仅适用于非 NAT 的 TCP 线路")
	}
	if t.ProxySend != "" && t.ProxySend != "v1" && t.ProxySend != "v2" {
		return errors.New("PROXY Protocol 发送版本须为 v1 或 v2")
	}
	if len(t.ProxyTrusted) > 64 || t.ProxyReceive != (len(t.ProxyTrusted) > 0) {
		return errors.New("启用 PROXY 接收时必须指定 1 至 64 个可信代理 IP 或网段")
	}
	for _, s := range t.ProxyTrusted {
		if ip, err := netip.ParseAddr(s); err == nil && ip.Zone() == "" && !ip.IsMulticast() && !ip.IsUnspecified() && !ip.Is4In6() {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil || p.Bits() == 0 || p.Masked() != p || p.Addr().Is4In6() || p.Addr().IsMulticast() || p.Addr().IsUnspecified() {
			return errors.New("可信代理须填写具体 IP 或对齐的 CIDR，不能是任意来源")
		}
	}
	if t.WebSocketPath != "" {
		p, err := url.ParseRequestURI(t.WebSocketPath)
		if t.TLSServerName == "" || err != nil || p.Host != "" || !strings.HasPrefix(t.WebSocketPath, "/") || strings.HasPrefix(t.WebSocketPath, "//") || len(t.WebSocketPath) > 512 || strings.ContainsAny(t.WebSocketPath, "?#\\ ") {
			return errors.New("WSS 需要 TLS 校验名和以 / 开头、不带查询参数的路径")
		}
	}
	if s := t.TLSServerName; s != "" {
		if len(s) > 253 {
			return errors.New("TLS 证书校验名过长")
		}
		if ip, e := netip.ParseAddr(s); e == nil && ip.Zone() == "" && !ip.IsMulticast() && !ip.IsUnspecified() && !ip.Is4In6() {
			return nil
		}
		for label := range strings.SplitSeq(s, ".") {
			if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return errors.New("TLS 证书校验名必须是有效域名或 IP")
			}
			for _, r := range label {
				if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
					return errors.New("TLS 证书校验名必须是有效域名或 IP")
				}
			}
		}
	}
	return nil
}
