// Package distribution builds a static, versioned HopAxis mirror from
// operator-approved release files. A mirror never receives the signing key.
package distribution

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var versionName = regexp.MustCompile(`^(dev|v2\.[0-9]+\.[0-9]+)$`)
var assetName = regexp.MustCompile(`^(hopaxis-linux-(amd64|arm64|armv7)|hopaxis-docker-linux-(amd64|arm64|armv7)\.tar\.gz|hopaxis-(offline|dev)-linux\.tar\.gz|hopaxis-dev-source\.tar\.gz|hopaxis-(controller|node)\.service|hopaxis-sdk\.zip|hopaxis-manage\.sh|join-node\.sh|setup-updates\.sh|install\.sh|fetch-drivers\.sh|load-image\.sh|compose\.yaml|HopAxis-(unsigned|debug)\.(apk|ipa)|HopAxis-android\.apk|(?:luci-app-hopaxis|hopaxis-node)_[A-Za-z0-9_+.~-]+\.ipk|TRY\.md|VALIDATION\.md)$`)

func Run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		fmt.Fprintln(out, `hopaxis mirror keygen --key /private/release.key
hopaxis mirror prepare --from dist --to /srv/releases --version v2.X.Y --sha256 <SHA256SUMS 摘要> [--key /private/release.key]
hopaxis mirror serve --root /srv/releases [--listen 127.0.0.1:19811] [--tls-cert cert.pem --tls-key key.pem]`)
		return nil
	}
	fs := flag.NewFlagSet("mirror "+args[0], flag.ContinueOnError)
	key := fs.String("key", "", "本机 Ed25519 私钥文件，放在镜像目录外")
	from := fs.String("from", "dist", "可信的完整发布目录")
	to := fs.String("to", "", "镜像根目录")
	version := fs.String("version", "", "发布版本，如 v2.0.0")
	pin := fs.String("sha256", "", "独立确认的清单 SHA-256")
	root := fs.String("root", "", "只读镜像根目录")
	listen := fs.String("listen", "127.0.0.1:19811", "监听地址")
	cert := fs.String("tls-cert", "", "HTTPS 证书链")
	private := fs.String("tls-key", "", "HTTPS 证书私钥")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("镜像命令不接受多余的位置参数")
	}
	switch args[0] {
	case "keygen":
		if *key == "" {
			return errors.New("请用 --key 指定签名私钥文件")
		}
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		f, err := os.OpenFile(*key, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(f, base64.StdEncoding.EncodeToString(priv.Seed()))
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "HOPAXIS_RELEASE_KEY="+base64.StdEncoding.EncodeToString(pub))
		return nil
	case "prepare":
		return prepare(*from, *to, *version, *pin, *key, out)
	case "serve":
		if *root == "" {
			return errors.New("缺少 --root")
		}
		return serve(ctx, *root, *listen, *cert, *private)
	default:
		return errors.New("镜像命令仅支持 keygen、prepare、serve")
	}
}

func signingKey(path, to string) (ed25519.PrivateKey, error) {
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 128 {
		return nil, errors.New("签名密钥必须为私有普通文件，仅允许属主读写")
	}
	dir, e := realPath(to)
	if e != nil {
		return nil, e
	}
	src, e := realPath(path)
	if e != nil {
		return nil, e
	}
	if rel, e := filepath.Rel(dir, src); e != nil || filepath.IsLocal(rel) {
		return nil, errors.New("私钥不能位于镜像目录中")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	seed, e := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(string(b)))
	if e != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("签名私钥格式错误")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}
func realPath(p string) (string, error) {
	a, e := filepath.Abs(p)
	if e != nil {
		return "", e
	}
	return filepath.EvalSymlinks(a)
}

func prepare(from, to, version, pin, key string, out io.Writer) error {
	if !versionName.MatchString(version) || to == "" || len(pin) != 64 {
		return errors.New("请指定版本、镜像根目录及可信清单的 64 位 SHA-256")
	}
	dir, err := os.OpenRoot(from)
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := dir.Open("SHA256SUMS")
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	f.Close()
	sum := fmt.Sprintf("%x", sha256.Sum256(raw))
	if err != nil || len(raw) > 1<<20 || !strings.EqualFold(sum, pin) {
		return errors.New("清单摘要不匹配或超过 1 MiB")
	}
	if err = os.MkdirAll(to, 0755); err != nil {
		return err
	}
	dest := filepath.Join(to, version)
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		return fmt.Errorf("目标版本已存在或不可写 %s", dest)
	}
	stage, err := os.MkdirTemp(to, ".hopaxis-stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	seen := map[string]bool{}
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return errors.New("不支持的清单行")
		}
		name := strings.TrimPrefix(fields[1], "*")
		if !assetName.MatchString(name) || seen[name] || len(fields[0]) != 64 {
			return fmt.Errorf("非法或重复的制品名 %q", name)
		}
		seen[name] = true
		if err = copyVerified(dir, stage, name, fields[0]); err != nil {
			return err
		}
	}
	if err = scanner.Err(); err != nil {
		return err
	}
	if len(seen) == 0 {
		return errors.New("空清单")
	}
	if err = os.WriteFile(filepath.Join(stage, "SHA256SUMS"), raw, 0644); err != nil {
		return err
	}
	if key != "" {
		priv, e := signingKey(key, to)
		if e != nil {
			return e
		}
		signature := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, raw))
		if e = os.WriteFile(filepath.Join(stage, "SHA256SUMS.sig"), []byte(signature+"\n"), 0644); e != nil {
			return e
		}
		fmt.Fprintln(out, "HOPAXIS_RELEASE_KEY="+base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)))
	}
	if err = os.Chmod(stage, 0755); err != nil {
		return err
	}
	if err = os.Rename(stage, dest); err != nil {
		return err
	}
	fmt.Fprintf(out, "已核验 %d 个文件并生成 %s\nHOPAXIS_SUMS_SHA256=%s\n", len(seen), dest, sum)
	return nil
}
func copyVerified(root *os.Root, stage, name, expected string) error {
	st, e := root.Lstat(name)
	if e != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return fmt.Errorf("缺失或无法复制 %s", name)
	}
	f, e := root.Open(name)
	if e != nil {
		return e
	}
	defer f.Close()
	dest, e := os.OpenFile(filepath.Join(stage, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if e != nil {
		return e
	}
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(dest, h), f)
	ce := dest.Close()
	if e != nil || ce != nil || n != st.Size() || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), expected) {
		return fmt.Errorf("校验失败 %s", name)
	}
	return nil
}

// Only serve known release names. No directory indexes, upload handlers,
// proxying or access to unrelated files in the distribution root.
func Handler(root *os.Root) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "只读镜像", 405)
			return
		}
		v, name, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if !ok || !versionName.MatchString(v) || !(assetName.MatchString(name) || name == "SHA256SUMS" || name == "SHA256SUMS.sig") {
			http.NotFound(w, r)
			return
		}
		path := v + "/" + name
		dir, err := root.Lstat(v)
		if err != nil || !dir.IsDir() {
			http.NotFound(w, r)
			return
		}
		fi, err := root.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		f, err := root.Open(path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("Cache-Control", "public, max-age=3600")
		http.ServeContent(w, r, name, fi.ModTime(), f)
	})
}

func serve(ctx context.Context, path, addr, cert, key string) error {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if (cert == "") != (key == "") || cert == "" && !net.ParseIP(h).IsLoopback() {
		return errors.New("非回环地址须配置 HTTPS 证书和私钥")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	srv := &http.Server{Addr: addr, Handler: Handler(root), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, WriteTimeout: 10 * time.Minute, MaxHeaderBytes: 16384}
	stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
	defer stop()
	if cert != "" {
		err = srv.ListenAndServeTLS(cert, key)
	} else {
		err = srv.ListenAndServe()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
