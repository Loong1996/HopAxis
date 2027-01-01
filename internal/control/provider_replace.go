package control

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/hostguard"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A provider implements a single atomic replace_public_ip operation. The
// operator binds its scope, TLS name and address outside the web console.
// No redirect, proxy, discovery, caller-supplied endpoint or automatic retry.
type addressAdapter struct {
	Executor  string `json:"executor,omitempty"`
	Permit    string `json:"permit,omitempty"`
	Name      string `json:"name"`
	Node      string `json:"node"`
	Instance  string `json:"instance"`
	URL       string `json:"url"`
	Address   string `json:"address"`
	MaxCost   string `json:"max_cost"`
	MayReboot bool   `json:"may_reboot"`
}
type addressOrder struct {
	Operation string `json:"operation"`
	RequestID string `json:"request_id"`
	Instance  string `json:"instance"`
	Previous  string `json:"previous"`
}
type addressAnswer struct {
	RequestID string `json:"request_id"`
	State     string `json:"state"`
	Address   string `json:"address,omitempty"`
	Charged   bool   `json:"charged"`
}

func providerOrigin(p addressAdapter) (*url.URL, error) {
	bad := errors.New("供应商授权表无效，请核对节点、HTTPS 地址和固定访问 IP")
	u, e := url.Parse(p.URL)
	if e != nil || u.Scheme != "https" || u.Host == "" || u.Path == "" || u.RawPath != "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(u.Path, "..") || len(p.URL) > 512 || !spec.HealthIP(p.Address) {
		return nil, bad
	}
	if _, e = spec.SelfDomain(u.Hostname()); e != nil {
		return nil, bad
	}
	if q := u.Port(); q != "" {
		n, e := strconv.ParseUint(q, 10, 16)
		if e != nil || n == 0 {
			return nil, bad
		}
	}
	if !spec.WireGuardName(p.Node) || !spec.WireGuardName(p.Instance) || !textOps(p.Name, 60) || p.Name == "" || !textOps(p.MaxCost, 50) || p.MaxCost == "" {
		return nil, bad
	}
	return u, nil
}
func (p addressAdapter) valid() bool {
	if p.Executor != "" || p.Permit != "" {
		return spec.WireGuardName(p.Executor) && hostguard.Digest(p.Permit) && p.URL == "" && p.Address == "" && spec.WireGuardName(p.Node) && spec.WireGuardName(p.Instance) && textOps(p.Name, 60) && p.Name != "" && textOps(p.MaxCost, 50) && p.MaxCost != ""
	}
	_, e := providerOrigin(p)
	return e == nil
}

func readAddressProviders() (map[string]addressAdapter, error) {
	out := map[string]addressAdapter{}
	path := os.Getenv("HOPAXIS_RECOVERY_PROVIDERS")
	if path == "" {
		return out, nil
	}
	info, e := os.Lstat(path)
	if e != nil || !filepath.IsAbs(path) || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 1<<20 {
		return nil, errors.New("请配置私有的主机供应商授权文件")
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return nil, errors.New("主机供应商授权不可用")
	}
	var rows []addressAdapter
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&rows) != nil || d.Decode(&struct{}{}) != io.EOF || len(rows) > 1000 {
		return nil, errors.New("主机供应商授权格式错误")
	}
	seen := map[string]bool{}
	for _, p := range rows {
		if !p.valid() || out[p.Node].Node != "" || p.Permit != "" && seen[p.Permit] {
			return nil, errors.New("授权地址无效或同一主机重复授权")
		}
		seen[p.Permit] = true
		out[p.Node] = p
	}
	return out, nil
}
func addressCredential(p addressAdapter) string { return "replace_public_ip/" + memberHash(p) }
func validProviderToken(raw string) bool {
	return len(raw) >= 12 && len(raw) <= 2048 && strings.IndexFunc(raw, func(r rune) bool { return r <= 32 || r > 126 }) < 0
}
func requestAddress(ctx context.Context, client *http.Client, p addressAdapter, token string, order addressOrder) addressAnswer {
	unknown := addressAnswer{RequestID: order.RequestID, State: "unknown"}
	if !validProviderToken(token) || order.Instance != p.Instance || order.RequestID == "" || order.Operation != "replace_public_ip" || !spec.HealthIP(order.Previous) {
		return unknown
	}
	body, _ := json.Marshal(order)
	req, e := http.NewRequestWithContext(ctx, "POST", p.URL, bytes.NewReader(body))
	if e != nil {
		return unknown
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Idempotency-Key", order.RequestID)
	resp, e := client.Do(req)
	if e != nil {
		return unknown
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return unknown
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if e != nil || len(b) > 4096 {
		return unknown
	}
	var ans addressAnswer
	if json.Unmarshal(b, &ans) != nil || ans.RequestID != order.RequestID || !slices.Contains([]string{"accepted", "changed", "rejected", "unchanged"}, ans.State) {
		return unknown
	}
	if ans.Address != "" {
		addr, e := netip.ParseAddr(ans.Address)
		if e != nil || !spec.HealthIP(ans.Address) || addr.BitLen() != netip.MustParseAddr(order.Previous).BitLen() {
			return unknown
		}
	}
	if ans.State == "changed" && (ans.Address == "" || ans.Address == order.Previous) || ans.State == "rejected" && ans.Charged {
		return unknown
	}
	return ans
}
func sendAddressOrder(ctx context.Context, p addressAdapter, token string, order addressOrder) addressAnswer {
	fail := addressAnswer{RequestID: order.RequestID, State: "unknown"}
	u, e := providerOrigin(p)
	if e != nil {
		return fail
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 8192,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: u.Hostname()}, TLSHandshakeTimeout: 5 * time.Second}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != net.JoinHostPort(u.Hostname(), port) || network != "tcp" {
			return nil, errors.New("unexpected endpoint")
		}
		d := net.Dialer{Timeout: 5 * time.Second}
		return d.DialContext(ctx, "tcp", net.JoinHostPort(p.Address, port))
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return requestAddress(ctx, client, p, token, order)
}
func providerToken(root string, p addressAdapter, secret string) (string, error) {
	return identity.OpenMaterial(root, addressCredential(p), secret)
}
