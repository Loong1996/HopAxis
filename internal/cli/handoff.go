package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/control"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func handoff(ctx context.Context, fs *flag.FlagSet, args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" || args[0] == "-h" {
		fmt.Println("hopaxis handoff receive  从在线 SQLite、MySQL 或 PostgreSQL 控制器领取同引擎最终快照并停用旧写入端\nhopaxis handoff restore  将外部主库交接或更新快照恢复到新空库\nhopaxis handoff relay    在已退役的原地址向固定的新控制器透传 TLS 连接")
		fmt.Println("外部主库接收和恢复请指定 HOPAXIS_DB_DRIVER=mysql 或 postgres，并让 HOPAXIS_DB_DSN_FILE 指向同引擎新空库。")
		return nil
	}
	dir := fs.String("data", env("DATA", ""), "receive 和 restore 使用新的空目录，relay 使用已退役的原控制器目录")
	switch args[0] {
	case "restore":
		return restoreHandoff(ctx, fs, args[1:], dir)
	case "receive":
		tlsFiles := handoffTLSFlags(fs)
		origin := fs.String("controller", env("CONTROLLER", ""), "原控制器 HTTPS 地址")
		pin := fs.String("fingerprint", env("FINGERPRINT", ""), "经可信渠道核对的原控制器公钥指纹")
		otpFile := fs.String("otp-file", "", "原管理员本次登录的动态码或一次性恢复码文件")
		pwd := fs.String("password-file", env("ADMIN_PASSWORD_FILE", ""), "原控制器管理员密码文件")
		pass := fs.String("passphrase-file", "", "独立交接加密口令文件")
		rev := fs.Int64("revision", -1, "已核实的源目录版本")
		retire := fs.Bool("retire-source", false, "确认旧控制器停止服务，接管成功前后均不得重新启用旧写入端")
		if e := parse(fs, args[1:]); e != nil {
			return e
		}
		if *dir == "" || !*retire || *rev < 0 || *pwd == "" || *pass == "" {
			return errors.New("请指定 --data、--controller、--fingerprint、--revision、--password-file、--passphrase-file，并明确 --retire-source")
		}
		password, e := readSecret(*pwd)
		if e != nil {
			return e
		}
		secret, e := readSecret(*pass)
		if e != nil {
			return e
		}
		// Invalid UTF-8 would be replaced during JSON encoding and make
		// the final backup impossible to open with the original file.
		if len(secret) < 16 || len(secret) > 1024 || !utf8.ValidString(secret) || password == secret || password == "" {
			return errors.New("交接口令必须与管理员密码不同，使用 16 到 1024 字节的 UTF-8 文本")
		}
		credentials, e := adminLogin(password, *otpFile)
		if e != nil {
			return e
		}
		return receiveHandoff(ctx, *dir, strings.TrimSuffix(*origin, "/"), *pin, credentials, secret, *rev, tlsFiles)
	case "relay":
		listen := fs.String("listen", "127.0.0.1:9810", "原监听地址，须为 IP:端口")
		target := fs.String("target", "", "固定接管主机 IP:端口")
		if e := parse(fs, args[1:]); e != nil {
			return e
		}
		if *dir == "" || *target == "" {
			return errors.New("请指定原控制器的 --data 和固定的 --target IP:端口")
		}
		return relayHandoff(ctx, *dir, *listen, *target)
	default:
		return errors.New("仅支持 handoff receive、restore 或 relay")
	}
}

func handoffClient(pin string) (*http.Client, error) {
	cfg, e := identity.Pin(pin)
	if e != nil {
		return nil, e
	}
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 10 * time.Minute, Transport: &http.Transport{TLSClientConfig: cfg, TLSHandshakeTimeout: 10 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

func receiveHandoff(ctx context.Context, dir, origin, pin string, credentials map[string]string, secret string, rev int64, tlsFiles *handoffTLS) error {
	u, e := url.Parse(origin)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" {
		return errors.New("无效的源控制器 HTTPS 地址")
	}
	pin = strings.ToLower(strings.ReplaceAll(pin, ":", ""))
	client, e := handoffClient(pin)
	if e != nil {
		return e
	}
	defer client.CloseIdleConnections()
	unlock, e := lockHandoffDir(dir)
	if e != nil {
		return e
	}
	defer unlock()
	driver := ""
	if persist.ExternalController(dir) {
		driver, e = persist.ExternalTargetDriver()
		if e != nil {
			return e
		}
	}
	temp, e := os.MkdirTemp(dir, ".handoff-*")
	if e != nil {
		return e
	}
	defer os.RemoveAll(temp)
	post := func(path string, body any) (*http.Response, error) {
		b, e := json.Marshal(body)
		if e != nil {
			return nil, e
		}
		req, e := http.NewRequestWithContext(ctx, "POST", origin+"/api/v2/"+path, bytes.NewReader(b))
		if e != nil {
			return nil, e
		}
		req.Header.Set("Content-Type", "application/json")
		resp, e := client.Do(req)
		if e != nil {
			return nil, e
		}
		if resp.StatusCode != 200 {
			defer resp.Body.Close()
			var failure struct {
				Error string `json:"error"`
			}
			_ = json.NewDecoder(io.LimitReader(resp.Body, 2048)).Decode(&failure)
			return nil, fmt.Errorf("%s HTTP %d %q", path, resp.StatusCode, failure.Error)
		}
		return resp, nil
	}
	login, e := post("login", credentials)
	if e != nil {
		return e
	}
	login.Body.Close()
	defer func() {
		if resp, err := post("logout", struct{}{}); err == nil {
			resp.Body.Close()
		}
	}()
	out, e := os.OpenFile(filepath.Join(temp, "controller.db.age"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer out.Close()
	req := control.HandoffRequest{Revision: &rev, Fingerprint: pin, Passphrase: secret, Retire: true}
	var target *persist.ExternalTarget
	if driver != "" {
		req.Driver = driver
		req.Schema = persist.ExternalArchiveSchema()
		if e = tlsFiles.preflight(ctx, client, origin, req); e != nil {
			return e
		}
		target, e = control.PrepareExternalTarget(ctx)
		if e != nil {
			return e
		}
		defer target.Close()
	}
	resp, e := post("handoff", req)
	recovery := "请先检查源目录 handed-off 的最终回执和加密备份。交接已经封存时禁止重启旧控制器"
	if target != nil {
		recovery += "。目标库已预建表，请用另一空库重试。若尚未恢复且源已隔离，可用 handoff restore 领取封存快照"
	}
	if e != nil {
		return fmt.Errorf("%w。%s", e, recovery)
	}
	defer resp.Body.Close()
	expected := resp.Header.Get("X-HopAxis-SHA256")
	if resp.ContentLength <= 0 || len(expected) != 64 || resp.Header.Get("X-HopAxis-Revision") != fmt.Sprint(rev) || resp.Header.Get("Content-Type") != "application/octet-stream" || resp.Header.Get("X-HopAxis-Driver") != driver {
		return fmt.Errorf("无效的交接响应。%s", recovery)
	}
	sum := sha256.New()
	actual, e := io.Copy(io.MultiWriter(sum, out), resp.Body)
	if e == nil {
		e = out.Sync()
	}
	closed := out.Close()
	if e != nil || closed != nil || actual != resp.ContentLength || hex.EncodeToString(sum.Sum(nil)) != expected {
		return fmt.Errorf("最终快照长度或摘要不符。%s", recovery)
	}
	if target != nil {
		f, e := os.Open(out.Name())
		if e != nil {
			return fmt.Errorf("%w。%s", e, recovery)
		}
		defer f.Close()
		if _, e = control.RestoreExternalBackup(ctx, target, f, secret, dir, pin, tlsFiles.cert, tlsFiles.key, rev); e != nil {
			return fmt.Errorf("%w。%s", e, recovery)
		}
		fmt.Printf("已核验 %s 主库，目录版本 %d，SHA-256 %s。请保持目标主库配置启动控制器，核对指纹 %s。\n", driver, rev, expected, pin)
		return nil
	}
	restored := filepath.Join(temp, "restored")
	if e = control.RestoreProtected(out.Name(), restored, secret); e != nil {
		return fmt.Errorf("%w。%s", e, recovery)
	}
	if e = os.Link(filepath.Join(restored, "controller.db"), filepath.Join(dir, "controller.db")); e != nil {
		return fmt.Errorf("%w。%s", e, recovery)
	}
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	if e = f.Sync(); e != nil {
		return e
	}
	fmt.Printf("已领取最终快照 SHA-256 %s。请在新主机启动控制器，核对指纹 %s。\n", expected, pin)
	return nil
}
