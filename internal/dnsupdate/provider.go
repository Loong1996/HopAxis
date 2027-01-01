//go:build !hopaxis_lite

package dnsupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/libdns/alidns"
	"github.com/libdns/cloudflare"
	"github.com/libdns/huaweicloud"
	"github.com/libdns/libdns"
	"github.com/libdns/tencentcloud"
)

type provider interface {
	libdns.RecordGetter
	libdns.RecordSetter
}

func Apply(ctx context.Context, c Credential, r Rule, ip netip.Addr) error {
	return ApplySet(ctx, c, r, r.Family, []netip.Addr{ip})
}

// A managed rule never downgrades to a singleton write, even when only
// one address remains. The other family is an independent authorization.
func ApplySet(ctx context.Context, c Credential, r Rule, family string, ips []netip.Addr) error {
	if !r.Valid() || !r.Enabled || c.Secret == "" || !slices.Contains(r.Families(), family) || len(ips) == 0 || len(ips) > max(1, r.MaxAnswers) || (r.ManagedSet() && r.ID == "") {
		return errors.New("未授权的同步请求或无可用公网地址")
	}
	for i, ip := range ips {
		if !Public(ip, family) || slices.Contains(ips[:i], ip) {
			return errors.New("地址族不符、地址无效或重复")
		}
	}
	if e := c.Check(r); e != nil {
		return e
	}
	if r.ManagedSet() && c.Provider != "webhook" {
		if c.Provider == "cloudflare" {
			return syncCloudflare(ctx, dnsClient(), c, r, family, ips)
		}
		return syncCloudSet(ctx, dnsClient(), c, r, family, ips, nil)
	}
	ip := ips[0]
	var p provider
	switch c.Provider {
	case "cloudflare":
		p = &cloudflare.Provider{APIToken: c.Secret}
	case "alidns":
		p = &alidns.Provider{CredentialInfo: alidns.CredentialInfo{AccessKeyID: c.Key, AccessKeySecret: c.Secret, RegionID: c.Region}}
	case "dnspod":
		p = &tencentcloud.Provider{SecretId: c.Key, SecretKey: c.Secret, Region: c.Region}
	case "huaweicloud":
		p = &huaweicloud.Provider{AccessKeyId: c.Key, SecretAccessKey: c.Secret, RegionId: c.Region}
	case "webhook":
		return sendWebhook(ctx, c, r, family, ips, nil)
	default:
		return errors.New("未知 DNS 服务商")
	}
	return syncRecord(ctx, p, r, ip)
}

type clearGuard struct {
	expected []netip.Addr
	family   string
	active   []netip.Addr
}

// ClearMissing requires both the previously published values and the confirmed
// replacement family. ApplySet always rejects empty writes, including for dual
// stack rules. This separate path cannot clear the last usable family.
func ClearMissing(ctx context.Context, c Credential, r Rule, family string, expected, active []netip.Addr) error {
	other := "AAAA"
	if family == "AAAA" {
		other = "A"
	}
	valid := func(ips []netip.Addr, f string) bool {
		if len(ips) == 0 || len(ips) > 16 {
			return false
		}
		for i, ip := range ips {
			if !Public(ip, f) || slices.Contains(ips[:i], ip) {
				return false
			}
		}
		return true
	}
	if !r.Valid() || !r.Enabled || !r.ClearMissing || r.ID == "" || c.Secret == "" ||
		!valid(expected, family) || !valid(active, other) || len(active) > max(1, r.MaxAnswers) {
		return errors.New("缺少清理授权、原值或已确认的新地址")
	}
	if err := c.Check(r); err != nil {
		return err
	}
	guard := &clearGuard{expected: expected, family: other, active: active}
	switch c.Provider {
	case "cloudflare":
		return reconcileCloudflare(ctx, dnsClient(), c, r, family, nil, guard)
	case "webhook":
		return sendWebhook(ctx, c, r, family, []netip.Addr{}, guard)
	default:
		return syncCloudSet(ctx, dnsClient(), c, r, family, nil, guard)
	}
}

func sendWebhook(ctx context.Context, c Credential, r Rule, family string, ips []netip.Addr, clear *clearGuard) error {
	u, e := url.Parse(c.Secret)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" {
		return errors.New("仅支持 HTTPS Webhook")
	}
	payload := map[string]any{"zone": r.Zone, "name": r.Name, "type": family}
	if r.ManagedSet() {
		payload["owner"] = "hopaxis:" + r.ID
		payload["addresses"] = ips
		if clear != nil {
			payload["clear"] = true
			payload["expected"] = clear.expected
			payload["require_type"] = clear.family
			payload["require_addresses"] = clear.active
		}
	} else {
		payload["address"] = ips[0].String()
	}
	if r.TTL > 0 {
		payload["ttl"] = r.TTL
	}
	if r.Line != "" {
		payload["line"] = r.Line
	}
	if r.LineID != "" {
		payload["line_id"] = r.LineID
	}
	method := c.Method
	if method == "" {
		method = "POST"
	}
	body, _ := json.Marshal(payload)
	req, e := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if e != nil {
		return errors.New("Webhook 地址错误")
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	client := dnsClient()
	client.Transport = c.transport
	rsp, e := client.Do(req)
	if e != nil {
		return errors.New("Webhook 连接失败")
	}
	rsp.Body.Close()
	if rsp.StatusCode/100 != 2 {
		return errors.New("Webhook 拒绝更新")
	}
	return nil
}

func dnsClient() *http.Client {
	return &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func syncRecord(ctx context.Context, p provider, r Rule, ip netip.Addr) error {
	zone := r.Zone + "."
	list, e := p.GetRecords(ctx, zone)
	if e != nil {
		return errors.New("读取 DNS 记录失败，请核对区域和授权")
	}
	next := libdns.Address{Name: r.Name, TTL: time.Duration(r.ttl()) * time.Second, IP: ip}
	matches := 0
	current := ""
	var currentTTL time.Duration
	for _, item := range list {
		rr := item.RR()
		if !strings.EqualFold(rr.Name, r.Name) && !(r.Name == "@" && rr.Name == "") {
			continue
		}
		if rr.Type == "CNAME" {
			return errors.New("同名 CNAME 已存在")
		}
		if rr.Type != r.Family {
			continue
		}
		matches++
		current = rr.Data
		currentTTL = rr.TTL
		if v, ok := item.(libdns.Address); ok {
			next.ProviderData = v.ProviderData
			if r.TTL == 0 {
				next.TTL = v.TTL
			}
		}
	}
	if matches > 1 {
		return errors.New("同名记录有多个值，拒绝覆盖")
	}
	if current == ip.String() && (r.TTL == 0 || currentTTL == next.TTL) {
		return nil
	}
	_, e = p.SetRecords(ctx, zone, []libdns.Record{next})
	if e != nil {
		return errors.New("DNS 服务商拒绝更新")
	}
	return nil
}
