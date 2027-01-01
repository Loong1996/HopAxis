// Package dnsupdate updates explicitly delegated A and AAAA records.
// Credentials come from private files or controller-sealed records. Nodes never receive them.
package dnsupdate

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Credential struct {
	transport http.RoundTripper
	Provider  string            `json:"provider"`
	Key       string            `json:"key"`
	Secret    string            `json:"secret"`
	Region    string            `json:"region"`
	ZoneID    string            `json:"zone_id,omitempty"`
	Method    string            `json:"method,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
}

// WithWebhookTransport pins the caller's network policy to the lifetime of
// a credential. Transport details cannot be supplied by a JSON request.
func (c Credential) WithWebhookTransport(rt http.RoundTripper) Credential {
	c.transport = rt
	return c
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

var lineIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_.=-]{1,64}$`)
var cfID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

func (r Rule) validOptions() bool {
	if r.TTL != 0 && (r.TTL < 1 || r.TTL > 86400) || len(r.Line) > 96 || !utf8.ValidString(r.Line) || strings.TrimSpace(r.Line) != r.Line ||
		(r.LineID != "" && !lineIDPattern.MatchString(r.LineID)) {
		return false
	}
	for _, ch := range r.Line {
		if !unicode.IsLetter(ch) && !unicode.IsDigit(ch) && !strings.ContainsRune(" ._:-", ch) {
			return false
		}
	}
	return true
}
func (c Credential) Check(r Rule) error {
	if c.Secret == "" || !r.validOptions() || strings.ContainsAny(c.Key+c.Secret, "\x00\r\n") || len(c.Key) > 1024 || len(c.Secret) > 4096 {
		return errors.New("DNS 凭据、TTL 或线路参数无效")
	}
	if c.Provider != "webhook" && (len(c.Headers) > 0 || c.Method != "") {
		return errors.New("请求头和方法仅用于 Webhook")
	}
	if c.Provider != "huaweicloud" && c.ZoneID != "" {
		return errors.New("Zone ID 仅用于华为云")
	}
	if r.LineID != "" && c.Provider != "dnspod" && c.Provider != "webhook" {
		return errors.New("此服务商不支持线路 ID")
	}
	switch c.Provider {
	case "alidns", "huaweicloud", "dnspod":
		if c.Key == "" || (c.Region != "" && !dnsLabel.MatchString(c.Region)) || (c.ZoneID != "" && !cfID.MatchString(c.ZoneID)) {
			return errors.New("请核对 DNS 云账户 Access Key、区域和 Zone ID")
		}
		if c.Provider != "dnspod" && r.Line != "" && !lineIDPattern.MatchString(r.Line) {
			return errors.New("请使用服务商定义的线路代码")
		}
	case "cloudflare":
		if r.Line != "" || (r.TTL != 0 && r.TTL != 1 && r.TTL < 60) {
			return errors.New("Cloudflare 不支持线路，TTL 请填 1 或至少 60 秒")
		}
	case "webhook":
		u, e := url.Parse(c.Secret)
		if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || !slices.Contains([]string{"", "POST", "PUT", "PATCH"}, c.Method) || len(c.Headers) > 16 {
			return errors.New("请填写有效的 HTTPS Webhook、方法和请求头")
		}
		used := map[string]bool{}
		for name, value := range c.Headers {
			key := http.CanonicalHeaderKey(name)
			if !(strings.HasPrefix(key, "X-") || key == "Authorization" && c.Key == "") || !dnsHeader.MatchString(key) || used[key] || len(value) > 2048 || strings.IndexFunc(value, unicode.IsControl) >= 0 || value == "" {
				return errors.New("仅允许不重复的 X- 请求头或单独的 Authorization")
			}
			if strings.HasPrefix(key, "X-Forwarded-") || key == "X-Real-Ip" || key == "X-Http-Method-Override" {
				return errors.New("请勿覆盖代理转发标记")
			}
			used[key] = true
		}
	default:
		return errors.New("未知 DNS 服务商")
	}
	return nil
}

var dnsHeader = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{1,63}$`)
