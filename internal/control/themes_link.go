package control

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"time"
)

// Links are local, immutable trust decisions. A browser can select an exact
// URL, never supply a new target, a digest to trust, or network options.
type themeLink struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}
type themeLinkRequest struct {
	URL      string `json:"url"`
	Action   string `json:"action"`
	ID       string `json:"id,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	Revision int64  `json:"revision,omitempty"`
}

var themeLinkName = regexp.MustCompile(`^https://([a-z0-9][a-z0-9-]{0,62}\.)+[a-z]{2,63}/[a-zA-Z0-9._/-]+\.zip$`)
var themeLinkDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)

func trustedThemeLinks() ([]themeLink, error) {
	return parseThemeLinks(os.Getenv("HOPAXIS_THEME_LINKS"))
}
func parseThemeLinks(raw string) ([]themeLink, error) {
	links := []themeLink{}
	if raw == "" {
		return links, nil
	}
	invalid := problem(422, "控制器的 HOPAXIS_THEME_LINKS 配置无效")
	if len(raw) > 32<<10 || !decodeThemeJSON([]byte(raw), &links) {
		return nil, invalid
	}
	seen := map[string]bool{}
	for _, link := range links {
		u, err := url.Parse(link.URL)
		if err != nil || len(link.URL) > 1024 || !themeLinkName.MatchString(link.URL) || len(u.Host) > 253 ||
			path.Clean(u.Path) != u.Path || !themeLinkDigest.MatchString(link.SHA256) || seen[link.URL] {
			return nil, invalid
		}
		seen[link.URL] = true
	}
	return links, nil
}

// Also exclude shared, documentation, benchmarking and translation ranges.
// Resolve once per connection, check every answer, dial a literal, and retain
// the original hostname for certificate validation. No proxy or redirects.
var themeReserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func themePublicIP(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	for _, block := range themeReserved {
		if block.Contains(ip) {
			return false
		}
	}
	return true
}
func themeDial(ctx context.Context, _, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	invalid := problem(422, "主题来源地址不可用")
	if err != nil || port != "443" {
		return nil, invalid
	}
	return publicEndpointDial(ctx, host, port)
}
func publicEndpointDial(ctx context.Context, host, port string) (net.Conn, error) {
	invalid := problem(422, "服务地址解析结果不可用")
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host+".")
	if err != nil || len(ips) == 0 {
		return nil, invalid
	}
	for _, ip := range ips {
		if !themePublicIP(ip.Unmap()) {
			return nil, invalid
		}
	}
	var dial net.Dialer
	for _, ip := range ips {
		var conn net.Conn
		conn, err = dial.DialContext(ctx, "tcp", net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, err
}
func (svc *marketService) themeLink(r *http.Request, transport http.RoundTripper) (any, error) {
	links, err := trustedThemeLinks()
	if svc.server != nil {
		if extra, ok := svc.server.setting("theme-links").parsed.([]themeLink); ok {
			for _, item := range extra {
				if slices.ContainsFunc(links, func(v themeLink) bool { return v.URL == item.URL }) {
					return nil, problem(409, "主题直链与本机记录重复")
				}
				links = append(links, item)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if r.Method == http.MethodGet {
		return links, nil
	}
	var in themeLinkRequest
	if err := readThemeRequest(r, 2048, &in); err != nil {
		return nil, err
	}
	if in.Action != "preview" && in.Action != "install" && in.Action != "upgrade" {
		return nil, problem(400, "未知主题包操作")
	}
	var pin string
	for _, link := range links {
		if in.URL == link.URL {
			pin = link.SHA256
			break
		}
	}
	if pin == "" {
		return nil, problem(422, "仅可导入控制器登记的主题直链")
	}
	if in.Action != "preview" && (in.SHA256 != pin || !themeCustomID.MatchString(in.ID)) {
		return nil, problem(409, "主题内容与预览不一致，请重新核对")
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, in.URL, nil)
	if err != nil {
		return nil, problem(422, "主题来源地址不可用")
	}
	req.Header.Set("Accept", "application/zip")
	client := http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	bad := problem(422, "主题直链读取失败，请检查 HTTPS、文件大小及来源")
	if err != nil {
		return nil, bad
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength > themeMaxArchive || res.Header.Get("Content-Encoding") != "" {
		return nil, bad
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, themeMaxArchive+1))
	if err != nil || len(data) > themeMaxArchive {
		return nil, bad
	}
	if themeDigest(data) != pin {
		return nil, problem(409, "主题文件与登记的 SHA-256 不一致")
	}
	p, images, err := unpackTheme(data)
	if err != nil {
		return nil, err
	}
	if in.Action == "preview" {
		return map[string]any{"package": p, "images": images, "sha256": pin}, nil
	}
	if p.ID != in.ID {
		return nil, problem(409, "主题内容与预览不一致，请重新核对")
	}
	return svc.applyTheme(themeCommand{Revision: in.Revision, Action: in.Action, ID: p.ID, Package: &p}, images)
}
func (svc *marketService) mountThemeLinks(s *Server, mux *http.ServeMux) {
	transport := &http.Transport{DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10, DialContext: themeDial}
	for _, method := range []string{"GET", "POST"} {
		s.adminRoute(mux, method+" /themes/link", func(r *http.Request) (any, error) { return svc.themeLink(r, transport) })
	}
}
