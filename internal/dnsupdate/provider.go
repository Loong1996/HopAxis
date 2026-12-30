// Package dnsupdate updates explicitly delegated A and AAAA records.
// Credentials come from private files or controller-sealed records. Nodes never receive them.
package dnsupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/libdns/alidns"
	"github.com/libdns/cloudflare"
	"github.com/libdns/huaweicloud"
	"github.com/libdns/libdns"
	"github.com/libdns/tencentcloud"
)

type Credential struct {
	Provider string            `json:"provider"`
	Key      string            `json:"key"`
	Secret   string            `json:"secret"`
	Region   string            `json:"region"`
	ZoneID   string            `json:"zone_id,omitempty"`
	Method   string            `json:"method,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
}
type Rule struct {
	AddressOnly    bool     `json:"address_only,omitempty"`
	TTL            int      `json:"ttl,omitempty"`
	Line           string   `json:"line,omitempty"`
	LineID         string   `json:"line_id,omitempty"`
	SameMember     bool     `json:"same_member,omitempty"`
	ClearMissing   bool     `json:"clear_missing,omitempty"`
	AllAddresses   bool     `json:"all_addresses,omitempty"`
	InterfacesOnly bool     `json:"interfaces_only,omitempty"`
	ID             string   `json:"id"`
	Profile        string   `json:"profile"`
	Zone           string   `json:"zone"`
	Name           string   `json:"name"`
	Family         string   `json:"family"`
	Nodes          []string `json:"nodes"`
	Enabled        bool     `json:"enabled"`
	EntryGroup     string   `json:"entry_group,omitempty"`
	ServiceID      string   `json:"service_id,omitempty"`
	Probe          string   `json:"probe,omitempty"`
	MaxAnswers     int      `json:"max_answers,omitempty"`
	FailSeconds    int      `json:"fail_seconds,omitempty"`
	RecoverSeconds int      `json:"recover_seconds,omitempty"`
	NoFailback     bool     `json:"no_failback,omitempty"`
}
type provider interface {
	libdns.RecordGetter
	libdns.RecordSetter
}

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func (r Rule) FQDN() string {
	if r.Name == "@" {
		return r.Zone
	}
	return r.Name + "." + r.Zone
}
func (r Rule) Families() []string {
	if r.Family == "A+AAAA" {
		return []string{"A", "AAAA"}
	}
	return []string{r.Family}
}
func (r Rule) ManagedSet() bool {
	return r.MaxAnswers > 1 || r.Family == "A+AAAA" || r.Line != "" || r.LineID != "" || r.AddressOnly
}

func (r Rule) Valid() bool {
	if r.Profile == "" || (len(r.Nodes) == 0) != (r.EntryGroup != "") || len(r.Nodes) > 16 ||
		!slices.Contains([]string{"A", "AAAA", "A+AAAA"}, r.Family) || !strings.Contains(r.Zone, ".") || len(r.FQDN()) > 253 ||
		r.MaxAnswers < 0 || r.MaxAnswers > 16 || r.FailSeconds < 0 || r.FailSeconds > 86400 || r.RecoverSeconds < 0 || r.RecoverSeconds > 86400 ||
		(r.SameMember && (r.Family != "A+AAAA" || r.MaxAnswers > 1 && !r.AllAddresses)) ||
		(r.ClearMissing && !r.SameMember) || (r.AllAddresses && r.MaxAnswers < 2) ||
		!r.validOptions() || (r.AddressOnly && (r.ServiceID != "" || r.Probe != "" || r.ClearMissing)) ||
		(r.ServiceID == "" && (r.Probe != "" || (!r.AddressOnly && (r.ManagedSet() || r.EntryGroup != "")))) ||
		(r.ServiceID != "" && r.Probe != "tcp" && r.Probe != "ping") {
		return false
	}
	for i, id := range r.Nodes {
		if id == "" || slices.Contains(r.Nodes[:i], id) {
			return false
		}
	}
	for part := range strings.SplitSeq(r.FQDN(), ".") {
		if !dnsLabel.MatchString(part) {
			return false
		}
	}
	return true
}
func Profiles() (map[string]Credential, error) {
	data, e := os.ReadFile(os.Getenv("HOPAXIS_DNS_FILE"))
	if e != nil {
		return nil, errors.New("请配置 HOPAXIS_DNS_FILE")
	}
	var m map[string]Credential
	if json.Unmarshal(data, &m) != nil {
		return nil, errors.New("DNS 凭据文件格式错误")
	}
	return m, nil
}
func Public(ip netip.Addr, family string) bool {
	return (family == "A" || family == "AAAA") && ip.IsValid() && ip.Zone() == "" && !ip.Is4In6() && ip.IsGlobalUnicast() && !ip.IsPrivate() && ip.Is4() == (family == "A") && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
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
	rsp, e := dnsClient().Do(req)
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
