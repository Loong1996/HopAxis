package observe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Immutable public landing pages. No credentials, account cookies, playback
// requests, script execution, redirect following or selectable URL.
var publicHosts = map[string]string{
	"netflix": "www.netflix.com", "disney": "www.disneyplus.com", "youtube": "www.youtube.com",
	"spotify": "open.spotify.com", "bilibili": "www.bilibili.tv", "bahamut": "ani.gamer.com.tw",
	"abema": "abema.tv", "tiktok": "www.tiktok.com", "gemini": "gemini.google.com",
	"grok": "grok.com", "chatgpt": "chatgpt.com", "claude": "claude.ai",
}

func init() { healthMethods["public"] = runPublicHealth }
func runPublicHealth(ctx context.Context, r healthRun) spec.HealthResult {
	t := r.task
	if t.Binding != nil || t.Iperf != nil || t.Expected != 0 || t.Endpoint.Kind != "public" || t.Endpoint.Address != "" || t.TimeoutMS > 5000 || t.Family != 4 && t.Family != 6 ||
		!slices.Contains(r.local.Policy.Public, t.Endpoint.Target) {
		return healthUnavailable("authorization")
	}
	resolver := &net.Resolver{PreferGo: true, StrictErrors: true}
	dial := (&net.Dialer{}).DialContext
	if !t.CompareDNS {
		return publicHealthRequest(ctx, t, resolver.LookupNetIP, dial, nil)
	}
	reference := r.local.Policy.ReferenceDNS
	if healthDenied(t, reference) {
		return healthUnavailable("authorization")
	}
	var primary []netip.Addr
	result := publicHealthRequest(ctx, t, func(ctx context.Context, family, host string) ([]netip.Addr, error) {
		ips, err := resolver.LookupNetIP(ctx, family, host)
		if err == nil {
			primary = ips
		}
		return ips, err
	}, dial, nil)
	result.DNS = "unknown"
	if result.Code != "authorization" && ctx.Err() == nil {
		result.DNS = comparePublicDNS(ctx, t, reference, primary, dial, nil)
	}
	return result
}

type healthLookup func(context.Context, string, string) ([]netip.Addr, error)

func publicHealthRequest(ctx context.Context, t spec.HealthTask, lookup healthLookup, dial healthDial, roots *x509.CertPool) (out spec.HealthResult) {
	begin := time.Now()
	defer func() { out.LatencyMS = time.Since(begin).Milliseconds() }()
	host := publicHosts[t.Endpoint.Target]
	if host == "" || spec.SelfHostProtected(t.Protected, host) {
		return healthUnavailable("authorization")
	}
	family, network := "ip4", "tcp4"
	if t.Family == 6 {
		family, network = "ip6", "tcp6"
	}
	ips, e := lookup(ctx, family, host+".")
	if e != nil {
		if d, ok := e.(*net.DNSError); ok && d.IsNotFound {
			return healthUnavailable("family")
		}
		return healthNetworkError(ctx, e)
	}
	if len(ips) == 0 {
		return healthUnavailable("family")
	}
	if len(ips) > 64 {
		return healthUnavailable("invalid")
	}
	for _, ip := range ips {
		if ip.Is4In6() || ip.Is4() != (t.Family == 4) || healthDenied(t, ip.String()) {
			return healthUnavailable("authorization")
		}
	}
	transport := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host, RootCAs: roots},
		DialContext: func(ctx context.Context, _, authority string) (net.Conn, error) {
			if authority != net.JoinHostPort(host, "443") {
				return nil, spec.ErrHealthPermit
			}
			return dial(ctx, network, net.JoinHostPort(ips[0].String(), "443"))
		}}
	defer transport.CloseIdleConnections()
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/", nil)
	if e != nil {
		return healthUnavailable("invalid")
	}
	req.Header.Set("User-Agent", "HopAxis-Public-Check/1")
	req.Header.Set("Accept", "text/html,application/json")
	res, e := transport.RoundTrip(req)
	if e != nil {
		return healthNetworkError(ctx, e)
	}
	defer res.Body.Close()
	raw, e := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if e != nil {
		return healthNetworkError(ctx, e)
	}
	return publicVerdict(res.StatusCode, res.Header, raw)
}
func publicRegion(raw string) string {
	if len(raw) != 2 {
		return ""
	}
	raw = strings.ToUpper(raw)
	for _, v := range raw {
		if v < 'A' || v > 'Z' {
			return ""
		}
	}
	if raw == "XX" || raw == "ZZ" {
		return ""
	}
	return raw
}

// Absence of an explicit regional availability statement only establishes
// reachability. It never establishes playback, subscription or login rights.
func publicVerdict(code int, header http.Header, body []byte) spec.HealthResult {
	out := spec.HealthResult{State: "ok", Code: "public_unknown", HTTP: code}
	for _, key := range []string{"X-Country-Code", "X-User-Country", "CF-IPCountry"} {
		if v := publicRegion(header.Get(key)); v != "" {
			out.Region = v
			break
		}
	}
	text := strings.ToLower(string(body))
	contains := func(needles ...string) bool {
		return slices.ContainsFunc(needles, func(v string) bool { return strings.Contains(text, v) })
	}
	login := false
	if target, e := url.Parse(header.Get("Location")); e == nil && code >= 300 && code < 400 {
		for _, segment := range strings.Split(strings.ToLower(target.Path), "/") {
			if slices.Contains([]string{"login", "signin", "auth", "challenge", "verify", "captcha"}, segment) {
				login = true
			}
		}
	}
	var metadata struct {
		Available *bool  `json:"availableInRegion"`
		Country   string `json:"countryCode"`
	}
	if strings.HasPrefix(header.Get("Content-Type"), "application/json") && json.Unmarshal(body, &metadata) == nil {
		if out.Region == "" {
			out.Region = publicRegion(metadata.Country)
		}
	} else {
		metadata.Available = nil
	}
	switch {
	case code == 451 || contains("not available in your country", "not available in your region", "unavailable in your region", "所在地区暂不支持", "所在地區無法使用", "この地域ではご利用いただけません") || metadata.Available != nil && !*metadata.Available:
		out.Code = "public_region"
	case code == 401 || login || contains("please verify you are human", "verify you are human", "sign in to continue", "login required", "请先登录", "驗證您是人類"):
		out.Code = "public_login"
	case code >= 200 && code < 300 && (metadata.Available != nil && *metadata.Available || contains("this service is available in your region", "该服务在您所在地区可用")):
		out.Code = "public_available"
	case code >= 200 && code < 400:
		out.Code = "public_reachable"
	}
	return out
}
