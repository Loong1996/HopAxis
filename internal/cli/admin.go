package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

// Omit otp for the original password-only protocol, including an upgrade
// handoff where the old controller rejects unrecognized JSON fields.
func adminLogin(password, otpFile string) (map[string]string, error) {
	login := map[string]string{"password": password}
	if otpFile != "" {
		otp, err := readSecret(otpFile)
		if err != nil || otp == "" || len(otp) > 128 || strings.ContainsAny(otp, "\r\n\x00") {
			return nil, errors.New("请检查本次登录的动态码或恢复码文件")
		}
		login["otp"] = otp
	}
	return login, nil
}

func admin(ctx context.Context, fs *flag.FlagSet, args []string) error {
	address := fs.String("controller", env("CONTROLLER", "https://127.0.0.1:9800"), "控制器 HTTPS 地址")
	fp := fs.String("fingerprint", env("FINGERPRINT", ""), "控制器公钥指纹")
	pwd := fs.String("password-file", env("ADMIN_PASSWORD_FILE", ""), "管理员密码文件")
	username := fs.String("username", "admin", "控制台登录名，子管理员按授权读取")
	otpFile := fs.String("otp-file", "", "本次管理员登录的动态码或一次性恢复码文件")
	key := fs.String("key-file", env("KEY_FILE", ""), "API 密钥文件")
	action := fs.String("action", "state", "state | plan | apply | job | backup | enroll | audit | rollback-check")
	id := fs.String("id", "", "作业、预览或节点 ID")
	catalog := fs.String("catalog", "", "完整目录 JSON 文件")
	revision := fs.Int64("revision", -1, "欲修改的目录版本")
	passphrase := fs.String("passphrase-file", "", "备份加密口令文件")
	out := fs.String("out", "", "输出到新的私有文件，备份或登记时必填")
	if err := parse(fs, args); err != nil {
		return err
	}
	u, e := url.Parse(*address)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.TrimSuffix(u.Path, "/") != "" {
		return errors.New("无效的控制器地址")
	}
	cfg, e := identity.Pin(*fp)
	if e != nil {
		return e
	}
	jar, _ := cookiejar.New(nil)
	client := http.Client{Jar: jar, Timeout: 2 * time.Minute, Transport: &http.Transport{TLSClientConfig: cfg}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	var token string
	send := func(path string, body any, w io.Writer) error {
		method := http.MethodGet
		var data []byte
		if body != nil {
			method = http.MethodPost
			b, err := json.Marshal(body)
			if err != nil {
				return err
			}
			data = b
		}
		req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(*address, "/")+"/api/v2/"+path, bytes.NewReader(data))
		if err != nil {
			return err
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			return fmt.Errorf("HTTP %d %s", resp.StatusCode, b)
		}
		_, err = io.Copy(w, resp.Body)
		return err
	}
	switch {
	case *key != "":
		if token, e = readSecret(*key); e != nil {
			return e
		}
	case *pwd != "":
		pass, e := readSecret(*pwd)
		if e != nil {
			return e
		}
		login, e := adminLogin(pass, *otpFile)
		if e != nil {
			return e
		}
		if *username != "" && *username != "admin" {
			login["username"] = *username
		}
		if e = send("login", login, io.Discard); e != nil {
			return e
		}
		defer send("logout", struct{}{}, io.Discard)
	default:
		return errors.New("需要 --password-file 或 --key-file")
	}
	path := *action
	var request any
	if (*action == "apply" || *action == "job" || *action == "enroll") && (*id == "" || strings.Contains(*id, "/") || *id == "." || *id == "..") {
		return errors.New("请提供有效的 --id")
	}
	switch *action {
	case "state", "audit":
	case "rollback-check":
		path = "updates/compatibility"
	case "plan":
		if *revision < 0 {
			return errors.New("必须用 --revision 指定当前目录版本")
		}
		b, e := os.ReadFile(*catalog)
		if e != nil {
			return e
		}
		path = "plans"
		request = map[string]any{"revision": *revision, "catalog": json.RawMessage(b)}
	case "apply":
		path = "plans/" + url.PathEscape(*id) + "/apply"
		request = struct{}{}
	case "job":
		path = "jobs/" + url.PathEscape(*id)
	case "enroll":
		if *out == "" {
			return errors.New("请用 --out 指定一次性登记令牌文件")
		}
		path = "nodes/" + url.PathEscape(*id) + "/enroll"
		request = struct{}{}
	case "backup":
		if *passphrase != "" {
			secret, e := readSecret(*passphrase)
			if e != nil {
				return e
			}
			path = "backup/encrypted"
			request = map[string]string{"passphrase": secret}
		}
		if *out == "" {
			return errors.New("请用 --out 指定备份文件")
		}
	default:
		return errors.New("不支持的 --action")
	}
	if *out == "" {
		return send(path, request, os.Stdout)
	}
	f, e := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	if *action == "enroll" {
		var data bytes.Buffer
		var res struct{ Token string }
		e = send(path, request, &data)
		if e == nil {
			e = json.Unmarshal(data.Bytes(), &res)
		}
		if e == nil {
			_, e = fmt.Fprintln(f, res.Token)
		}
	} else {
		e = send(path, request, f)
	}
	if e == nil {
		e = f.Sync()
	}
	if e == nil {
		e = f.Close()
	}
	if e != nil {
		os.Remove(*out)
	}
	return e
}
