package market

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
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

const MaxSize = 512 << 10
const format = "hopaxis.market.v1"

type Source struct {
	ID      string   `json:"id"`
	Key     string   `json:"key"`
	Mirrors []string `json:"mirrors,omitempty"`
}

type envelope struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}
type index struct {
	Format   string  `json:"format"`
	Source   string  `json:"source"`
	Revision int64   `json:"revision"`
	Packages []entry `json:"packages"`
}
type entry struct {
	Manifest string `json:"manifest"`
	SHA256   string `json:"sha256"`
}

type Catalog struct {
	Source   string    `json:"source"`
	Revision int64     `json:"revision"`
	Digest   string    `json:"digest"`
	Packages []Package `json:"packages"`
	Raw      string    `json:"-"`
}
type Package struct {
	Manifest
	Source      string `json:"source"`
	SHA256      string `json:"sha256"`
	Fingerprint string `json:"fingerprint"`
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// The signed dialect uses only lowercase field names. Reject aliases,
// duplicate keys, nulls, trailing data and deeply nested payloads.
func strict(data []byte, dst any) bool {
	if !utf8.Valid(data) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(data))
	var walk func(int) bool
	walk = func(depth int) bool {
		if depth > 10 {
			return false
		}
		t, err := d.Token()
		if err != nil || t == nil {
			return false
		}
		switch t {
		case json.Delim('{'):
			keys := map[string]bool{}
			for d.More() {
				k, err := d.Token()
				s, ok := k.(string)
				if err != nil || !ok || keys[s] || s == "" || strings.Trim(s, "abcdefghijklmnopqrstuvwxyz_0123456789") != "" || !walk(depth+1) {
					return false
				}
				keys[s] = true
			}
		case json.Delim('['):
			for d.More() {
				if !walk(depth + 1) {
					return false
				}
			}
		default:
			return true
		}
		_, err = d.Token()
		return err == nil
	}
	if !walk(0) || d.Decode(new(any)) != io.EOF {
		return false
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(dst) == nil
}

func (s Source) public() ed25519.PublicKey {
	key, err := hex.DecodeString(s.Key)
	if err != nil || len(key) != ed25519.PublicKeySize || bytes.Equal(key, make([]byte, ed25519.PublicKeySize)) {
		return nil
	}
	return key
}
func (s Source) Fingerprint() string { return digest(s.public()) }

func Sources(config string) ([]Source, error) {
	if config == "" {
		return nil, nil
	}
	var sources []Source
	if len(config) > 65536 || !strict([]byte(config), &sources) || len(sources) > 8 {
		return nil, errors.New("HOPAXIS_MARKET_SOURCES 须为最多 8 个来源的 JSON 数组")
	}
	seen := map[string]bool{}
	for _, s := range sources {
		if !slug.MatchString(s.ID) || s.public() == nil || seen[s.ID] || len(s.Mirrors) > 4 {
			return nil, errors.New("市场来源标识、Ed25519 公钥或镜像数量无效")
		}
		seen[s.ID] = true
		for _, addr := range s.Mirrors {
			u, e := url.Parse(addr)
			if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(addr, "?#") || len(addr) > 2048 || strings.HasSuffix(u.Host, ":") {
				return nil, errors.New("市场镜像须为本机指定的固定 HTTPS 地址，禁止凭据、查询与片段")
			}
		}
	}
	return sources, nil
}

func (s Source) Verify(raw []byte) (Catalog, error) {
	var env envelope
	var body index
	key := s.public()
	if len(raw) > MaxSize || key == nil || !strict(raw, &env) || !ed25519.Verify(key, env.Payload, env.Signature) {
		return Catalog{}, errors.New("签名无效、文件格式错误或超过 512 KiB，请核对来源公钥")
	}
	if !strict(env.Payload, &body) || body.Format != format || !slug.MatchString(s.ID) || body.Source != s.ID || body.Revision <= 0 || body.Revision > 1<<53-1 || len(body.Packages) < 1 || len(body.Packages) > 32 {
		return Catalog{}, errors.New("目录来源、修订号、格式或包数量无效")
	}
	c := Catalog{Source: s.ID, Revision: body.Revision, Digest: digest(env.Payload), Raw: string(raw)}
	seen := map[string]bool{}
	for i, e := range body.Packages {
		var m Manifest
		data := []byte(e.Manifest)
		if len(data) > 192<<10 || e.SHA256 != digest(data) || !strict(data, &m) ||
			len(data) > 32<<10 && (m.Theme == nil || m.Theme.Bundle == "") {
			return Catalog{}, fmt.Errorf("第 %d 个包的大小、字段或 SHA-256 无效", i+1)
		}
		if err := m.Validate(); err != nil {
			return Catalog{}, fmt.Errorf("第 %d 个包无效，%w", i+1, err)
		}
		if seen[m.ID] {
			return Catalog{}, errors.New("重复的包标识")
		}
		seen[m.ID] = true
		c.Packages = append(c.Packages, Package{m, s.ID, e.SHA256, s.Fingerprint()})
	}
	return c, nil
}

// Sign runs only in the offline publisher tool. Controllers store public keys.
func Sign(source string, rev int64, manifests [][]byte, key ed25519.PrivateKey) ([]byte, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, errors.New("签名密钥无效")
	}
	body := index{Format: format, Source: source, Revision: rev}
	for _, m := range manifests {
		if !utf8.Valid(m) {
			return nil, errors.New("清单必须是 UTF-8")
		}
		body.Packages = append(body.Packages, entry{string(m), digest(m)})
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(envelope{payload, ed25519.Sign(key, payload)})
	if err != nil {
		return nil, err
	}
	s := Source{ID: source, Key: hex.EncodeToString(key.Public().(ed25519.PublicKey))}
	if _, err = s.Verify(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func (s Source) Fetch(ctx context.Context) (Catalog, error) {
	tr := &http.Transport{DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10}
	return s.fetch(ctx, tr)
}

// FetchWithTransport keeps the verified fetch path while letting the
// operator console apply public-address restrictions at dial time.
func (s Source) FetchWithTransport(ctx context.Context, tr http.RoundTripper) (Catalog, error) {
	if tr == nil {
		return Catalog{}, errors.New("目录传输设置缺失")
	}
	return s.fetch(ctx, tr)
}
func (s Source) fetch(ctx context.Context, tr http.RoundTripper) (Catalog, error) {
	client := http.Client{Timeout: 5 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var last error
	for _, addr := range s.Mirrors {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
		if err != nil {
			return Catalog{}, errors.New("镜像地址无效")
		}
		req.Header.Set("Accept", "application/json")
		res, err := client.Do(req)
		if err != nil {
			last = errors.New("镜像连接失败，请检查 HTTPS 证书和地址")
			continue
		}
		if res.StatusCode != http.StatusOK || res.ContentLength > MaxSize {
			res.Body.Close()
			last = fmt.Errorf("镜像返回 HTTP %d 或目录超过 512 KiB", res.StatusCode)
			continue
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, MaxSize+1))
		res.Body.Close()
		if err != nil || len(data) > MaxSize {
			last = errors.New("目录读取失败或超过 512 KiB")
			continue
		}
		if bytes.HasPrefix(data, []byte("PK")) || bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
			data, err = archive.Open(data, "market.json", MaxSize)
			if err != nil {
				last = err
				continue
			}
		}
		c, err := s.Verify(data)
		if err == nil {
			return c, nil
		}
		last = err
	}
	if last == nil {
		last = errors.New("此来源仅支持离线导入")
	}
	return Catalog{}, last
}
