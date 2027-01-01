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
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/mod/semver"
)

const origin = "https://github.com/Loong1996/HopAxis/releases/download"

type sizedBody struct {
	io.ReadCloser
	length int64
}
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
		return &sizedBody{res.Body, res.ContentLength}, nil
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
	if p, _ := ctx.Value(preparedKey{}).(*Prepared); p != nil {
		return p.stage(ctx, dir, v, asset)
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
		delivery(ctx).event(asset, "local", "check", "", 0, 0)
		if err := src.stage(ctx, dir, v, asset, m.digest); err != nil {
			return err
		}
		delivery(ctx).event(asset, "local", "ready", "", 0, 0)
		return nil
	}
	tr, err := updateTransport(proxy)
	if err != nil {
		return err
	}
	defer tr.CloseIdleConnections()
	return fetchOnline(ctx, dir, v, asset, tr)
}

func fetchOnline(ctx context.Context, dir, v, asset string, tr http.RoundTripper) error {
	if !spec.ValidVersion(v) || !semver.IsValid(v) {
		return errors.New("无效版本")
	}
	mode := os.Getenv("HOPAXIS_MIRROR_ONLY")
	if mode != "" && mode != "0" && mode != "1" {
		return errors.New("HOPAXIS_MIRROR_ONLY 仅允许 0 或 1")
	}
	d := delivery(ctx)
	strict := mode == "1" || d.NoOrigin
	bases, err := mirrorBases(mode == "1" || d.NoOrigin && os.Getenv("HOPAXIS_MIRRORS") != "")
	if err != nil {
		return err
	}
	t, err := readTrust()
	if err != nil {
		return err
	}
	base := d.DataDir
	if base == "" {
		base = dir
	}
	cache := openCache(base, v)
	if cache != nil {
		defer cache.Close()
	}
	type choice struct {
		label string
		src   source
	}
	var sources []choice
	var official source
	if !strict {
		official = remoteSource(tr, origin, v, true)
	}
	var fixed *manifest
	defaultTrust := t.file == "" && t.pin == "" && t.key == nil
	panelName, proof, previous := "panel", "", ""
	panel := d.panelSource(&proof, &panelName)
	usePanel := d.Panel != nil && mode != "1"
	if defaultTrust {
		if mode == "1" {
			return errors.New("禁回源须设置 HOPAXIS_SUMS_SHA256、HOPAXIS_SUMS_FILE 或 HOPAXIS_RELEASE_KEY")
		}
		if d.ID != "" {
			t.pin = d.anchor(v)
		}
		// Resolve trust before accepting anything from a writable cache. A
		// non-default mirror may never vouch for its own unpinned manifest.
		if t.pin == "" && usePanel {
			d.event(asset, "panel", "check", "", 0, 0)
			check, cancel := context.WithTimeout(ctx, 20*time.Second)
			m, e := t.manifest(check, panel, sumsName, asset)
			cancel()
			if e == nil && verifyPin(proof, d.Fingerprint, v, rawPin(m), d.ID) {
				fixed = m
			} else {
				usePanel = false
				previous = "panel"
			}
		}
		if fixed == nil && t.pin == "" {
			if official == nil {
				return errors.New("禁止回源，面板没有可独立核验的清单")
			}
			d.event(asset, "github", "check", previous, 0, 0)
			fixed, err = t.manifest(ctx, official, sumsName, asset)
		}
	} else if t.file != "" {
		fixed, err = t.manifest(ctx, localSource(filepath.Dir(t.file)), filepath.Base(t.file), asset)
	}
	if err != nil {
		return err
	}
	if cache != nil {
		sources = append(sources, choice{"cache", cachedSource(cache)})
	}
	for _, url := range bases {
		sources = append(sources, choice{"mirror", remoteSource(tr, url, v, false)})
	}
	if usePanel {
		sources = append(sources, choice{"panel", panel})
	}
	if official != nil {
		sources = append(sources, choice{"github", official})
	}
	for i, c := range sources {
		if ctx.Err() != nil {
			return errors.New("升级下载已取消或超时")
		}
		attempt := ctx
		cancel := func() {}
		if deadline, ok := ctx.Deadline(); ok && i+1 < len(sources) {
			attempt, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(sources)-i))
		}
		label := c.label
		d.event(asset, label, "check", previous, 0, 0)
		m := fixed
		if m == nil {
			m, err = t.manifest(attempt, c.src, sumsName, asset)
			if t.pin != "" && err == nil {
				fixed = m
			}
		}
		if m != nil {
			src := source(func(cx context.Context, name string) (io.ReadCloser, error) {
				body, e := c.src(cx, name)
				if c.label == "panel" {
					label = panelName
				}
				if e != nil {
					return nil, e
				}
				var size int64
				switch a := body.(type) {
				case PanelFile:
					size = a.Size
				case *os.File:
					if st, err := a.Stat(); err == nil {
						size = st.Size()
					}
				case *sizedBody:
					size = a.length
				}
				d.event(asset, label, "fetch", previous, 0, size)
				return &progressReader{ReadCloser: body, total: size, emit: func(n, limit int64) { d.event(asset, label, "fetch", previous, n, limit) }}, nil
			})
			err = src.stage(attempt, dir, v, asset, m.digest)
		}
		cancel()
		if err == nil {
			d.event(asset, label, "verify", previous, 0, 0)
			if cache != nil && c.label != "cache" {
				path := artifactPath(dir, v, asset)
				// An optional private cache must never use the rollback reserve.
				if !strings.HasPrefix(asset, "hopaxis-linux-") || d.DataDir == "" || preparedRoom(base, path, true) {
					saveCache(cache, path, asset, m, t.file == "")
				}
			}
			if defaultTrust {
				d.remember(v, rawPin(m))
			}
			d.event(asset, label, "ready", previous, 0, 0)
			return nil
		}
		var local localFailure
		if errors.As(err, &local) {
			d.event(asset, label, "failed", previous, 0, 0)
			return local
		}
		if label != "cache" || previous == "" {
			previous = label
		}
	}
	if err == nil {
		return errors.New("没有获准访问的更新源")
	}
	return fmt.Errorf("更新源均失败，最后一次错误为 %w", err)
}

func (s source) stage(ctx context.Context, dir, v, asset, want string) error {
	body, err := s(ctx, asset)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("下载程序超时")
		}
		return errors.New("下载程序失败")
	}
	defer body.Close()
	tmp, err := os.CreateTemp(dir, ".release-*")
	if err != nil {
		return localIO(err)
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(body, 128<<20))
	var synced error
	if err == nil {
		synced = tmp.Sync()
	}
	closed := tmp.Close()
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) && pe.Op == "write" {
			return localIO(err)
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return errors.New("下载程序超时")
		}
		return errors.New("读取更新包失败，请检查下载连接")
	}
	if e := errors.Join(synced, closed); e != nil {
		return localIO(e)
	}
	if n == 0 || n >= 128<<20 || hex.EncodeToString(h.Sum(nil)) != want {
		return errors.New("更新包 SHA-256 校验失败")
	}
	// Docker release archives are opaque data here. The host validates the
	// manifest and image labels independently before replacing its service.
	if strings.HasPrefix(asset, "hopaxis-docker-") {
		if err := os.Rename(tmp.Name(), artifactPath(dir, v, asset)); err != nil {
			return localIO(err)
		}
		return nil
	}
	if err := os.Chmod(tmp.Name(), 0700); err != nil {
		return localFailure("无法设置候选程序执行权限")
	}
	if err := verifyProgram(ctx, tmp.Name(), v); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, "hopaxis-"+v)); err != nil {
		return localIO(err)
	}
	return nil
}
