package plugins

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/market/archive"
)

const maxRemoteSize = 2 << 20

// Remote is constructed only from the controller's local configuration.
// Neither the HTTP request nor a signed catalog can choose another endpoint.
type Remote struct {
	endpoint *url.URL
	key      ed25519.PublicKey
	source   string
	client   *http.Client
}

func NewRemote(endpoint, source, publicKey string) (*Remote, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(endpoint, "?#") || strings.HasSuffix(u.Host, ":") || len(endpoint) > 2048 {
		return nil, errors.New("请在控制器本机配置固定的 HTTPS 目录地址，不能含凭据、查询参数或片段")
	}
	r, err := NewVerifier(source, publicKey)
	if err != nil {
		return nil, err
	}
	r.endpoint = u
	r.client = &http.Client{
		Timeout:       10 * time.Second,
		Transport:     &http.Transport{DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return r, nil
}

// NewVerifier validates a local offline pin without granting network access.
func NewVerifier(source, publicKey string) (*Remote, error) {
	if !slug.MatchString(source) || source == BuiltinSource {
		return nil, errors.New("请在控制器本机配置有效的非内置目录来源标识")
	}
	key, err := hex.DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize || bytes.Equal(key, make([]byte, ed25519.PublicKeySize)) {
		return nil, errors.New("目录 Ed25519 公钥须为 64 位十六进制字符串")
	}
	return &Remote{source: source, key: key}, nil
}

// WithTransport returns a copy with the same verifier and redirect policy.
func (r *Remote) WithTransport(tr http.RoundTripper) *Remote {
	if r.client == nil || tr == nil {
		return r
	}
	next := *r
	client := *r.client
	client.Transport = tr
	next.client = &client
	return &next
}
func (r *Remote) Source() string      { return r.source }
func (r *Remote) Fingerprint() string { return fmt.Sprintf("%x", sha256.Sum256(r.key)) }
func (r *Remote) EndpointPin() string {
	if r.endpoint == nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(r.endpoint.String())))
}
func (r *Remote) Host() string {
	if r.endpoint == nil {
		return ""
	}
	return r.endpoint.Host
}

type Catalog struct {
	Source   string
	Revision uint64
	Digest   string
	Packages []Package
	Raw      string `json:"-"`
}

func (r *Remote) Fetch(ctx context.Context) (Catalog, error) {
	if r.endpoint == nil {
		return Catalog{}, errors.New("该来源仅支持导入离线签名包")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.endpoint.String(), nil)
	if err != nil {
		return Catalog{}, errors.New("目录地址无效")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return Catalog{}, errors.New("无法获取目录，请检查 HTTPS 证书、地址或连接超时")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Catalog{}, fmt.Errorf("目录返回 HTTP %d，不跟随重定向", resp.StatusCode)
	}
	if resp.ContentLength > maxRemoteSize {
		return Catalog{}, errors.New("目录超过 2 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRemoteSize+1))
	if err != nil || len(data) > maxRemoteSize {
		return Catalog{}, errors.New("目录读取失败或超过 2 MiB")
	}
	if bytes.HasPrefix(data, []byte("PK")) || bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		data, err = archive.Open(data, "plugins.json", maxRemoteSize)
		if err != nil {
			return Catalog{}, err
		}
	}
	return r.Verify(data)
}

// Require each field exactly once, including exact case. Use raw bytes for the
// signed payload so verification never depends on JSON reserialization.
func remoteObject(data []byte, fields map[string]any) bool {
	if !utf8.Valid(data) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if t, e := d.Token(); e != nil || t != json.Delim('{') {
		return false
	}
	for d.More() {
		t, e := d.Token()
		key, ok := t.(string)
		if e != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return false
		}
		delete(fields, key)
	}
	t, e := d.Token()
	return e == nil && t == json.Delim('}') && len(fields) == 0 && d.Decode(new(any)) == io.EOF
}

func (r *Remote) Verify(data []byte) (Catalog, error) {
	var body, signature string
	if len(data) > maxRemoteSize || !remoteObject(data, map[string]any{"payload": &body, "signature": &signature}) {
		return Catalog{}, errors.New("目录须包含 Base64 编码的内容与签名")
	}
	payload, err := base64.StdEncoding.Strict().DecodeString(body)
	sig, sigErr := base64.StdEncoding.Strict().DecodeString(signature)
	if err != nil || sigErr != nil || !ed25519.Verify(r.key, payload, sig) {
		return Catalog{}, errors.New("目录签名无效，请核对发布方与本机固定公钥")
	}
	var c Catalog
	var format string
	var entries []json.RawMessage
	if !remoteObject(payload, map[string]any{"format": &format, "source": &c.Source, "revision": &c.Revision, "packages": &entries}) ||
		format != "hopaxis.plugins.v1" || c.Source != r.source || c.Revision == 0 || c.Revision > 1<<53-1 || len(entries) == 0 || len(entries) > 100 {
		return Catalog{}, errors.New("目录格式、来源、修订号或清单数量无效")
	}
	c.Raw = string(data)
	c.Digest = fmt.Sprintf("%x", sha256.Sum256(payload))
	seen := make(map[string]bool)
	for i, entry := range entries {
		p := Package{Source: c.Source}
		if !remoteObject(entry, map[string]any{"manifest": &p.Manifest, "sha256": &p.SHA256}) {
			return Catalog{}, fmt.Errorf("目录第 %d 项须只含清单原文与摘要", i+1)
		}
		m, err := p.Verify()
		if err != nil {
			return Catalog{}, fmt.Errorf("目录第 %d 项无效：%w", i+1, err)
		}
		if seen[m.ID] {
			return Catalog{}, errors.New("目录包含重复插件标识")
		}
		seen[m.ID] = true
		c.Packages = append(c.Packages, p)
	}
	return c, nil
}
