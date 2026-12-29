package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/mod/semver"
)

const origin = "https://github.com/Loong1996/HopAxis/releases/download"

type source func(context.Context, string) (io.ReadCloser, error)

func localSource(dir string) source {
	return func(_ context.Context, name string) (io.ReadCloser, error) {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, os.ErrNotExist
		}
		return os.Open(path)
	}
}

func remoteSource(tr http.RoundTripper, base, version string, official bool) source {
	client := http.Client{Transport: tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		// Mirrors may redirect only within the configured HTTPS authority.
		// The official origin redirects downloads to GitHub's asset hosts.
		u := r.URL
		allowed := strings.EqualFold(u.Host, via[0].URL.Host)
		if official {
			allowed = strings.HasSuffix(strings.ToLower(u.Hostname()), ".githubusercontent.com") && (u.Port() == "" || u.Port() == "443")
		}
		if len(via) > 4 || u.Scheme != "https" || u.User != nil || !allowed {
			return errors.New("拒绝不安全的发布地址重定向")
		}
		return nil
	}}
	return func(ctx context.Context, name string) (io.ReadCloser, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+version+"/"+url.PathEscape(name), nil)
		if err != nil {
			return nil, err
		}
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if res.StatusCode != http.StatusOK {
			res.Body.Close()
			return nil, errors.New("发布文件不可用")
		}
		return res.Body, nil
	}
}

func mirrorBases(only bool) ([]string, error) {
	var bases []string
	if raw := os.Getenv("HOPAXIS_MIRRORS"); raw != "" {
		for item := range strings.SplitSeq(raw, ",") {
			base := strings.TrimSpace(item)
			u, err := url.Parse(base)
			// Use ASCII hostnames (including punycode) so IDNA mapping cannot
			// turn an apparent custom host into a prohibited origin.
			if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
				strings.IndexFunc(u.Hostname(), func(r rune) bool { return r > 127 }) >= 0 ||
				strings.ContainsAny(base, "?#\\") || strings.Contains("/"+u.Path+"/", "/../") || strings.HasSuffix(u.Host, ":") {
				return nil, errors.New("HOPAXIS_MIRRORS 只接受逗号分隔的 HTTPS 根地址，不能含凭据、查询或片段")
			}
			if u.Port() != "" {
				if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
					return nil, errors.New("HOPAXIS_MIRRORS 端口无效")
				}
			}
			host := "." + strings.TrimRight(strings.ToLower(u.Hostname()), ".")
			if only && (strings.HasSuffix(host, ".github.com") || strings.HasSuffix(host, ".githubusercontent.com") || strings.HasSuffix(host, ".ghcr.io")) {
				return nil, errors.New("禁回源时不能把 GitHub 配作镜像")
			}
			bases = append(bases, strings.TrimRight(base, "/"))
		}
	}
	if only && len(bases) == 0 {
		return nil, errors.New("禁回源时须设置 HOPAXIS_MIRRORS")
	}
	return bases, nil
}

func updateTransport(proxy string) (*http.Transport, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if proxy == "direct" {
		tr.Proxy = nil
	} else if u, err := spec.ProxyAddress(proxy); err != nil {
		return nil, err
	} else if u != nil {
		tr.Proxy = http.ProxyURL(u)
	}
	return tr, nil
}

func fetch(ctx context.Context, dir, local, v, asset, proxy string) error {
	if !spec.ValidVersion(v) || !semver.IsValid(v) {
		return errors.New("无效版本")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if local != "" {
		// --package-dir is an independent local trust root, never a fallback.
		src := localSource(filepath.Join(local, v))
		m, err := (trust{}).manifest(ctx, src, sumsName, asset)
		if err != nil {
			return err
		}
		return src.stage(ctx, dir, v, asset, m.digest)
	}
	tr, err := updateTransport(proxy)
	if err != nil {
		return err
	}
	defer tr.CloseIdleConnections()
	return fetchOnline(ctx, dir, v, asset, tr)
}

func fetchOnline(ctx context.Context, dir, v, asset string, tr http.RoundTripper) error {
	mode := os.Getenv("HOPAXIS_MIRROR_ONLY")
	if mode != "" && mode != "0" && mode != "1" {
		return errors.New("HOPAXIS_MIRROR_ONLY 仅允许 0 或 1")
	}
	bases, err := mirrorBases(mode == "1")
	if err != nil {
		return err
	}
	t, err := readTrust()
	if err != nil {
		return err
	}
	var sources []source
	for _, base := range bases {
		sources = append(sources, remoteSource(tr, base, v, false))
	}
	var official source
	if mode != "1" {
		official = remoteSource(tr, origin, v, true)
		sources = append(sources, official)
	}

	// Without a pin or public key a mirror or cache can supply only bytes
	// checked against an independently acquired local or official manifest.
	var fixed *manifest
	switch {
	case t.file != "":
		fixed, err = t.manifest(ctx, localSource(filepath.Dir(t.file)), filepath.Base(t.file), asset)
	case t.pin == "" && t.key == nil:
		if official == nil {
			return errors.New("禁回源须设置 HOPAXIS_SUMS_SHA256、HOPAXIS_SUMS_FILE 或 HOPAXIS_RELEASE_KEY")
		}
		fixed, err = t.manifest(ctx, official, sumsName, asset)
	}
	if err != nil {
		return err
	}

	cacheManifest := fixed == nil
	cache := openCache(dir, v)
	if cache != nil {
		defer cache.Close()
		sources = append([]source{cachedSource(cache)}, sources...)
	}
	for i, src := range sources {
		if ctx.Err() != nil {
			return errors.New("升级下载已取消或超时")
		}
		// A stalled mirror must leave time for the rest of the list.
		attempt := ctx
		cancel := func() {}
		if deadline, ok := ctx.Deadline(); ok && i+1 < len(sources) {
			attempt, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(sources)-i))
		}
		m := fixed
		if m == nil {
			m, err = t.manifest(attempt, src, sumsName, asset)
			// A pin identifies the same byte sequence across all sources.
			// A signature alone can also be valid for an older release, so
			// reacquire that manifest if staging fails.
			if t.pin != "" && err == nil {
				fixed = m
			}
		}
		if m != nil {
			err = src.stage(attempt, dir, v, asset, m.digest)
		}
		cancel()
		if err == nil {
			if cache != nil && i != 0 {
				saveCache(cache, artifactPath(dir, v, asset), asset, m, cacheManifest)
			}
			return nil
		}
	}
	return fmt.Errorf("更新源均失败，最后一次错误为 %w", err)
}

func (s source) stage(ctx context.Context, dir, v, asset, want string) error {
	body, err := s(ctx, asset)
	if err != nil {
		return errors.New("下载程序失败")
	}
	defer body.Close()
	tmp, err := os.CreateTemp(dir, ".release-*")
	if err != nil {
		return errors.New("暂存目录不可写")
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(body, 128<<20))
	if err == nil {
		err = tmp.Sync()
	}
	closed := tmp.Close()
	if err != nil || closed != nil || n == 0 || n >= 128<<20 || hex.EncodeToString(h.Sum(nil)) != want {
		return errors.New("更新包 SHA-256 校验失败")
	}
	// Docker release archives are opaque data here. The host validates the
	// manifest and image labels independently before replacing its service.
	if strings.HasPrefix(asset, "hopaxis-docker-") {
		return os.Rename(tmp.Name(), artifactPath(dir, v, asset))
	}
	if err := os.Chmod(tmp.Name(), 0700); err != nil {
		return errors.New("无法设置可执行权限")
	}
	cmd := exec.CommandContext(ctx, tmp.Name(), "version")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	output, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(output)) != v {
		return errors.New("程序版本与目标不匹配")
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, "hopaxis-"+v)); err != nil {
		return errors.New("程序暂存失败")
	}
	return nil
}
