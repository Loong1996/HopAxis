package spec

import (
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

const FXPMultiFeature = "fxp-multi-v1"
const FXPOptionsFeature = "fxp-v3-options-v1"

// These are request metadata, never a dial address. Only a configured hop
// can be contacted. Values are ordinary catalog fields, not secret storage.
type FXPV3Options struct {
	Host       string `json:"host,omitempty"`
	Path       string `json:"path,omitempty"`
	UserAgent  string `json:"user_agent,omitempty"`
	ServerName string `json:"server_name,omitempty"`
	Multiplex  *bool  `json:"multiplex,omitempty"`
}

func (v *FXPV3Options) Clone() *FXPV3Options {
	if v == nil {
		return nil
	}
	w := *v
	if v.Multiplex != nil {
		x := *v.Multiplex
		w.Multiplex = &x
	}
	return &w
}
func (v *FXPV3Options) Scope() string {
	if v == nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func validFXPHost(raw string, serverName bool) bool {
	host := raw
	if !serverName && strings.Contains(raw, ":") {
		if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
			ip, e := netip.ParseAddr(raw[1 : len(raw)-1])
			return e == nil && ip.Is6() && ip.Zone() == ""
		}
		h, p, e := net.SplitHostPort(raw)
		port, err := strconv.ParseUint(p, 10, 16)
		if e != nil || err != nil || port == 0 {
			return false
		}
		host = h
	}
	if a, e := netip.ParseAddr(host); e == nil {
		return !serverName && a.Zone() == ""
	}
	if len(host) < 1 || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !streamDNS.MatchString(label) {
			return false
		}
	}
	return true
}
func (v *FXPV3Options) Validate(driver, proto, mode string) error {
	if v == nil {
		return nil
	}
	if driver != "fxp-v3" || (proto != "tcp" && proto != "both") || *v == (FXPV3Options{}) {
		return errors.New("附加连接参数需要 FXP V3 的 TCP 或双协议模板，空配置请删除")
	}
	if (mode == "" || mode == "tls") && (v.Host != "" || v.UserAgent != "" || v.Path != "") {
		return errors.New("请求 Host、路径和客户端标识仅用于 HTTP 或 WebSocket 的外层握手")
	}
	if v.Host != "" && !validFXPHost(v.Host, false) {
		return errors.New("FXP 请求 Host 只能包含主机和可选端口")
	}
	if v.ServerName != "" && ((mode != "" && mode != "tls") || !validFXPHost(v.ServerName, true)) {
		return errors.New("FXP 服务名必须是 TLS 模式的有效域名")
	}
	if path := v.Path; path != "" {
		u, e := url.ParseRequestURI(path)
		if len(path) > 4096 || e != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "#?\\") || strings.ContainsAny(u.Path, "\r\n\x00") || u.EscapedPath() != path {
			return errors.New("FXP 请求路径需要以 / 开头，不得包含查询、片段或控制字符")
		}
	}
	if len(v.UserAgent) > 512 || v.UserAgent != strings.TrimSpace(v.UserAgent) || strings.IndexFunc(v.UserAgent, func(r rune) bool { return r < 32 || r > 126 }) >= 0 {
		return errors.New("FXP 客户端标识只能使用最多 512 个可打印 ASCII 字符")
	}
	return nil
}
func (l Listener) FXPRouteCapability() string {
	if l.FXP == nil || !l.FXP.Routed {
		return ""
	}
	if l.Driver == "fxp-v2udp" {
		return FXPRouteFeature
	}
	return FXPMultiFeature
}
