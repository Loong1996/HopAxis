package distribution

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const Official = "https://github.com/Loong1996/HopAxis/releases/download"

var rootURL = regexp.MustCompile(`^https://([a-zA-Z0-9_.-]+|\[[A-Fa-f0-9:]+\])(:[0-9]{1,5})?(/[a-zA-Z0-9_.~-]+)*$`)

func MirrorURL(value string) (string, error) {
	value = strings.TrimRight(strings.TrimSpace(value), "/")
	if len(value) > 512 || !rootURL.MatchString(value) {
		return "", errors.New("请提供 HTTPS 镜像根地址，去掉用户信息、查询、片段和转义字符")
	}
	u, err := url.Parse(value)
	if err != nil || u.Hostname() == "" || strings.Contains("/"+u.Path+"/", "/../") || strings.Contains("/"+u.Path+"/", "/./") {
		return "", errors.New("镜像地址或路径无效")
	}
	if strings.Contains(u.Host, "[") && net.ParseIP(u.Hostname()) == nil {
		return "", errors.New("镜像 IPv6 地址无效")
	}
	if port := u.Port(); port != "" {
		if p, err := strconv.ParseUint(port, 10, 16); err != nil || p == 0 {
			return "", errors.New("镜像端口无效")
		}
	}
	host := "." + strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	for _, suffix := range []string{".github.com", ".githubusercontent.com", ".githubassets.com", ".ghcr.io", ".docker.io", ".docker.com"} {
		if strings.HasSuffix(host, suffix) {
			return "", errors.New("严格镜像不能指向 GitHub、GHCR 或 Docker Hub")
		}
	}
	u.Host = strings.ToLower(u.Host)
	return u.String(), nil
}

func AllowedMirrors(raw string) ([]string, error) {
	roots := []string{}
	for _, item := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == '\r' }) {
		base, err := MirrorURL(item)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(roots, base) {
			roots = append(roots, base)
		}
	}
	if len(roots) > 8 {
		return nil, errors.New("最多配置 8 个 HTTPS 镜像根地址")
	}
	return roots, nil
}

type Progress struct {
	URL    string `json:"url,omitempty"`
	File   string `json:"file,omitempty"`
	Bytes  int64  `json:"bytes"`
	Total  int64  `json:"total,omitempty"`
	Error  string `json:"error,omitempty"`
	Reused bool   `json:"reused,omitempty"`
}

type Fetcher struct {
	transports map[string]http.RoundTripper
	roots      []string
	version    string
	digest     string
	tr         *http.Transport
	report     func(Progress)
}

// Only host-configured exact roots can cause network I/O. No environment
// proxy, cookies, redirects, user-selected host or system credential helpers.
func NewFetcher(allowed, selected []string, official bool, version, digest string, report func(Progress)) (*Fetcher, error) {
	if !validKey(version, digest) || (version == "dev" && official) {
		return nil, errors.New("需要独立核对的固定版本和清单 SHA-256，开发版禁止官方直连")
	}
	roots := []string{}
	for _, value := range selected {
		base, err := MirrorURL(value)
		if err != nil || !slices.Contains(allowed, base) || slices.Contains(roots, base) {
			return nil, errors.New("镜像根地址不在本机授权范围内或重复")
		}
		roots = append(roots, base)
	}
	if official {
		roots = append(roots, Official)
	}
	if len(roots) == 0 {
		return nil, errors.New("请先配置至少一个经本机授权的镜像")
	}
	tr, err := nodeTransport()
	if err != nil {
		return nil, err
	}
	if report == nil {
		report = func(Progress) {}
	}
	return &Fetcher{roots: roots, version: version, digest: digest, tr: tr, report: report}, nil
}

func nodeTransport() (*http.Transport, error) {
	tr := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 8 * time.Second, ResponseHeaderTimeout: 15 * time.Second,
		MaxResponseHeaderBytes: 64 << 10, MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second,
		DisableCompression: true,
	}
	if filename := os.Getenv("HOPAXIS_NODE_PACKAGE_CA_FILE"); filename != "" {
		info, err := os.Lstat(filename)
		if err != nil || !filepath.IsAbs(filename) || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return nil, errors.New("控制器本机 HOPAXIS_NODE_PACKAGE_CA_FILE 须为不超过 1 MiB 的普通 PEM 绝对路径")
		}
		pem, err := os.ReadFile(filename)
		pool, poolErr := x509.SystemCertPool()
		if err != nil || poolErr != nil || !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("控制器无法加载受信 CA，请核对 HOPAXIS_NODE_PACKAGE_CA_FILE")
		}
		tr.TLSClientConfig.RootCAs = pool
	}
	return tr, nil
}

// OfficialDigest retrieves the repository's pin, never an arbitrary mirror's
// claim about its own content. Only a confirmed GitHub job may call this.
func OfficialDigest(ctx context.Context, version string) (string, error) {
	tr, err := nodeTransport()
	if err != nil {
		return "", err
	}
	defer tr.CloseIdleConnections()
	return officialDigest(ctx, version, tr)
}

func officialDigest(ctx context.Context, version string, tr http.RoundTripper) (string, error) {
	if mode := os.Getenv("HOPAXIS_MIRROR_ONLY"); mode != "" && mode != "0" || version == "dev" || !ValidVersion(version) {
		return "", errors.New("该版本或本机设置不允许从 GitHub 获取发布摘要")
	}
	const pins = "https://raw.githubusercontent.com/Loong1996/HopAxis/main/scripts/release-pins/"
	client := &http.Client{Transport: tr, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pins+version+".sha256", nil)
	if err != nil {
		return "", errors.New("无法创建发布摘要请求")
	}
	res, err := client.Do(req)
	if err != nil {
		return "", safeNetworkError(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", errors.New("无法获取同版发布摘要，请稍后重试或在分发设置中手动核对")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 129))
	pin := strings.TrimSuffix(string(body), "\n")
	if err != nil || len(body) > 128 || !ValidDigest(pin) || strings.ToLower(pin) != pin {
		return "", errors.New("官方发布摘要格式无效，未下载安装文件")
	}
	return pin, nil
}

// PreferAccelerator is enabled only by an explicit operation on a host
// which already permits official releases. It can serve pinned public
// release bodies, never the independent pin, a private mirror or a query.
func (f *Fetcher) PreferAccelerator() {
	if !slices.Contains(f.roots, Official) || !ValidDigest(f.digest) {
		return
	}
	const fast = "https://gh-proxy.com/" + Official
	if !slices.Contains(f.roots, fast) {
		i := slices.Index(f.roots, Official)
		f.roots = slices.Insert(f.roots, i, fast)
	}
}

// UseMirrorTransport applies only to one exact, selected non-official root.
// Configure before starting transfers. Redirects still follow request policy.
func (f *Fetcher) UseMirrorTransport(root string, tr http.RoundTripper) {
	if root == Official || tr == nil || !slices.Contains(f.roots, root) {
		return
	}
	if f.transports == nil {
		f.transports = make(map[string]http.RoundTripper)
	}
	f.transports[root] = tr
}

func (f *Fetcher) Close() {
	f.tr.CloseIdleConnections()
	for _, tr := range f.transports {
		if c, ok := tr.(interface{ CloseIdleConnections() }); ok {
			c.CloseIdleConnections()
		}
	}
}

func safeNetworkError(err error) error {
	var certificate *tls.CertificateVerificationError
	var ca x509.UnknownAuthorityError
	var operation *net.OpError
	var timeout net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.As(err, &certificate), errors.As(err, &ca):
		return errors.New("TLS 证书不受信或主机名不符，请在控制器安装可信 CA")
	case errors.As(err, &timeout) && timeout.Timeout():
		return errors.New("连接或下载超时，请检查镜像网络")
	case errors.As(err, &operation):
		return errors.New("镜像解析或连接失败，请检查地址与防火墙")
	default:
		return errors.New("下载失败，请检查 HTTPS、重定向策略和网络连接")
	}
}

func (f *Fetcher) request(ctx context.Context, base, name string, offset int64) (*http.Response, error) {
	if !slices.Contains(f.roots, base) || NodeLimit(name) == 0 {
		return nil, errors.New("下载范围未经授权")
	}
	tr := f.transports[base]
	if tr == nil {
		tr = f.tr
	}
	client := &http.Client{Transport: tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		// Only an explicitly enabled official release can use GitHub's
		// signed asset redirects. Never log their query strings.
		if base == Official && len(via) <= 3 && r.URL.Scheme == "https" && r.URL.User == nil &&
			(r.URL.Port() == "" || r.URL.Port() == "443") && slices.Contains([]string{"release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com"}, strings.ToLower(r.URL.Hostname())) {
			r.Header.Del("Referer")
			return nil
		}
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+f.version+"/"+name, nil)
	if err != nil {
		return nil, errors.New("无效的镜像请求")
	}
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, safeNetworkError(err)
	}
	fail := func(msg string) (*http.Response, error) {
		res.Body.Close()
		return nil, errors.New(msg)
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return fail("镜像返回重定向，请使用 HTTPS 文件直链")
	}
	if res.StatusCode != http.StatusOK && !(offset > 0 && res.StatusCode == http.StatusPartialContent) {
		return fail(fmt.Sprintf("文件下载失败，HTTP %d", res.StatusCode))
	}
	if encoding := res.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		return fail("镜像不可对已校验的文件重新编码")
	}
	if res.StatusCode == http.StatusPartialContent {
		var start, end, total int64
		c := res.Header.Get("Content-Range")
		if n, _ := fmt.Sscanf(c, "bytes %d-%d/%d", &start, &end, &total); n != 3 || start != offset || end < start || end >= NodeLimit(name) || total != end+1 || res.ContentLength != total-offset || c != fmt.Sprintf("bytes %d-%d/%d", start, end, total) {
			return fail("镜像返回的续传范围无效")
		}
	} else if res.ContentLength > NodeLimit(name) {
		return fail("文件超过允许大小")
	}
	return res, nil
}

type progressWriter struct {
	progress Progress
	report   func(Progress)
	last     time.Time
}

func (w *progressWriter) Write(b []byte) (int, error) {
	w.progress.Bytes += int64(len(b))
	if time.Since(w.last) >= 250*time.Millisecond {
		w.report(w.progress)
		w.last = time.Now()
	}
	return len(b), nil
}

func (f *Fetcher) small(ctx context.Context, base, name, expected string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	f.report(Progress{URL: base, File: name})
	res, err := f.request(ctx, base, name, 0)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, NodeLimit(name)+1))
	if err != nil {
		return nil, safeNetworkError(err)
	}
	if _, err := VerifySmall(name, b, expected); err != nil {
		return nil, err
	}
	f.report(Progress{URL: base, File: name, Bytes: int64(len(b)), Total: int64(len(b))})
	return b, nil
}

func (f *Fetcher) failure(base, name string, err error) {
	f.report(Progress{URL: base, File: name, Error: err.Error()})
}

func (f *Fetcher) acquireManifest(ctx context.Context, s *Stage) (Snapshot, error) {
	if m, err := s.Manifest(); err == nil {
		f.report(Progress{File: ManifestName, Reused: true})
		return m, nil
	}
	var last error
	for _, root := range f.roots {
		raw, err := f.small(ctx, root, ManifestName, f.digest)
		if err == nil {
			return s.WriteManifest(raw)
		}
		last = err
		f.failure(root, ManifestName, err)
		if ctx.Err() != nil {
			return Snapshot{}, ctx.Err()
		}
	}
	return Snapshot{}, fmt.Errorf("所有源的清单均不可用，%w", last)
}

func (f *Fetcher) part(ctx context.Context, base, name, expected string, dst *os.File, reset bool) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	st, err := dst.Stat()
	if err != nil {
		return err
	}
	offset := st.Size()
	if reset || offset >= NodeLimit(name) {
		offset = 0
	}
	f.report(Progress{File: name, URL: base, Bytes: offset})
	res, err := f.request(ctx, base, name, offset)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		offset = 0
	}
	if err := dst.Truncate(offset); err != nil {
		return err
	}
	if _, err := dst.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	progress := &progressWriter{report: f.report, progress: Progress{URL: base, File: name, Bytes: offset}}
	if res.ContentLength >= 0 {
		progress.progress.Total = res.ContentLength + offset
	}
	n, err := io.Copy(io.MultiWriter(dst, progress), io.LimitReader(res.Body, NodeLimit(name)-offset+1))
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			return err
		}
		return safeNetworkError(err)
	}
	if n+offset > NodeLimit(name) {
		_ = dst.Truncate(0)
		return errors.New("文件超过允许大小")
	}
	if _, err := verifyNodeFile(dst, name, expected); err != nil {
		_ = dst.Truncate(0)
		return err
	}
	f.report(progress.progress)
	return dst.Sync()
}

// Prefetch resumes only isolated staging files. A server ignoring Range must
// supply a fresh 200 body. A bad prefix can never be committed based on ETag.
func (f *Fetcher) Prefetch(ctx context.Context, s *Stage, sel Selection) error {
	if f.version != s.version || f.digest != s.digest {
		return os.ErrInvalid
	}
	meta, err := f.acquireManifest(ctx, s)
	if err != nil {
		return err
	}
	names, err := meta.Required(sel)
	if err != nil {
		return err
	}
	return f.materialize(ctx, s, meta, names)
}

// Repair only a single architecture-specific upgrade asset. Do not download
// unrelated tools or treat a partial release as a full installation kit.
func (f *Fetcher) Upgrade(ctx context.Context, s *Stage, name string) error {
	if f.version != s.version || f.digest != s.digest || !UpgradeFile(name) {
		return os.ErrInvalid
	}
	meta, err := f.acquireManifest(ctx, s)
	if err != nil || name == ManifestName {
		return err
	}
	if !ValidDigest(meta.Files[name]) {
		return os.ErrNotExist
	}
	return f.materialize(ctx, s, meta, []string{name})
}
func (f *Fetcher) materialize(ctx context.Context, s *Stage, meta Snapshot, names []string) error {
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.Has(name, meta.Files[name]) {
			f.report(Progress{File: name, Reused: true})
			continue
		}
		dst, err := s.Part(name, false)
		if err != nil {
			return err
		}
		var last error
		for _, base := range f.roots {
			start, _ := dst.Stat()
			last = f.part(ctx, base, name, meta.Files[name], dst, false)
			if last != nil && ctx.Err() == nil {
				f.failure(base, name, last)
				current, _ := dst.Stat()
				// Retry an interrupted transfer with Range, or discard a
				// stale prefix when a resume was rejected or corrupted.
				if (start != nil && start.Size() > 0) || (current != nil && current.Size() > 0) {
					last = f.part(ctx, base, name, meta.Files[name], dst, start != nil && start.Size() > 0)
					if last != nil {
						f.failure(base, name, last)
					}
				}
			}
			if last == nil || ctx.Err() != nil {
				break
			}
		}
		if err := dst.Close(); err != nil {
			return err
		}
		if last != nil {
			return fmt.Errorf("%s 下载失败，%w", name, last)
		}
	}
	return ctx.Err()
}

// Probe streams all selected bytes into a hash, including binaries and image
// archives. HEAD alone is not proof that an enterprise CDN has a release.
func (f *Fetcher) Probe(ctx context.Context, base string, sel Selection) (NodeRelease, error) {
	raw, err := f.small(ctx, base, ManifestName, f.digest)
	if err != nil {
		return NodeRelease{}, err
	}
	meta, err := ParseManifest(f.version, f.digest, raw)
	if err != nil {
		return NodeRelease{}, err
	}
	names, err := meta.Required(sel)
	if err != nil {
		return NodeRelease{}, err
	}
	verified := Snapshot{Version: f.version, Digest: f.digest, Files: map[string]string{}, MirrorScripts: []string{}}
	var versions map[string]string
	var size int64
	for _, name := range names {
		if NodeLimit(name) <= MaxManifest {
			raw, err := f.small(ctx, base, name, meta.Files[name])
			if err != nil {
				return NodeRelease{}, fmt.Errorf("%s，%w", name, err)
			}
			size += int64(len(raw))
			if name == DriverVersionsName {
				versions, _ = verifySmall(name, raw)
			}
			if name == "install.sh" || name == "load-image.sh" {
				verified.MirrorScripts = append(verified.MirrorScripts, name)
			}
		} else {
			n, err := f.probeLarge(ctx, base, name, meta.Files[name])
			if err != nil {
				return NodeRelease{}, fmt.Errorf("%s，%w", name, err)
			}
			size += n
		}
		verified.Files[name] = meta.Files[name]
	}
	r := Describe(verified, versions)
	r.Bytes = size
	return r, nil
}

func (f *Fetcher) probeLarge(ctx context.Context, base, name, expected string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	f.report(Progress{URL: base, File: name})
	res, err := f.request(ctx, base, name, 0)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	h := sha256.New()
	report := &progressWriter{report: f.report, progress: Progress{URL: base, File: name, Total: res.ContentLength}}
	body := io.LimitReader(res.Body, NodeLimit(name)+1)
	prefix, err := io.ReadAll(io.LimitReader(body, 20))
	if err != nil {
		return 0, safeNetworkError(err)
	}
	if err := checkArchitecture(bytes.NewReader(prefix), name); err != nil {
		return 0, err
	}
	n, err := io.Copy(io.MultiWriter(h, report), io.MultiReader(bytes.NewReader(prefix), body))
	if err != nil {
		return 0, safeNetworkError(err)
	}
	if n == 0 || n > NodeLimit(name) || hex.EncodeToString(h.Sum(nil)) != expected {
		return 0, errors.New("文件大小或 SHA-256 不符")
	}
	f.report(report.progress)
	return n, nil
}

// OfficialManifest reads only the bounded, independently pinned manifest.
// No administrator-provided URL is fetched while issuing a join command.
func OfficialManifest(ctx context.Context, version, pin string) (Snapshot, error) {
	f, err := NewFetcher(nil, nil, true, version, pin, nil)
	if err != nil {
		return Snapshot{}, err
	}
	defer f.Close()
	raw, err := f.small(ctx, Official, ManifestName, pin)
	if err != nil {
		return Snapshot{}, err
	}
	return ParseManifest(version, pin, raw)
}
