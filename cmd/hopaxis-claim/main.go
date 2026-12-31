// A small, independently verified first stage. It runs before downloading
// a Node or Docker image. No credential is accepted via argv or environment.
package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
)

var version = "dev"

func main() {
	if len(os.Args) == 3 && os.Args[1] == "finish" {
		forgetKey(os.Args[2])
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println(version)
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		// Stable exit codes consumed by the verified join script.
		if code := map[string]int{"outer-tls": 20, "ws-403": 21, "ws-404": 22, "ws-502": 23,
			"ws-upgrade": 24, "inner-pin": 25, "inner-validity": 26, "claim-expired": 27,
			"claim-denied": 28, "claim-conflict": 29, "version": 30}[nodechannel.Diagnostic(err)]; code != 0 {
			os.Exit(code)
		}
		os.Exit(1)
	}
}

func run() error {
	var req nodechannel.Claim
	req.Version = version
	req.Arch = runtime.GOARCH
	if req.Arch == "arm" {
		req.Arch = "armv7"
	}
	set := flag.NewFlagSet("hopaxis-claim", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&req.ID, "id", "", "")
	set.StringVar(&req.Controller, "controller", "", "")
	set.StringVar(&req.Mode, "mode", "", "")
	set.StringVar(&req.ExpectedKey, "expected-key", "", "")
	set.StringVar(&req.Fingerprint, "fingerprint", "", "")
	set.StringVar(&req.Deploy, "deploy", "", "")
	set.StringVar(&req.Digest, "digest", "", "")
	set.StringVar(&req.Scope, "scope", "", "")
	set.StringVar(&req.Grants, "grants", "", "")
	set.BoolVar(&req.Drivers, "drivers", false, "")
	set.BoolVar(&req.Recovery, "recovery", false, "")
	if err := set.Parse(os.Args[1:]); err != nil || set.NArg() != 0 || !nodechannel.Valid(req.Mode) || len(req.Scope) != 64 || len(req.Digest) != 64 || len(req.ID) == 0 || len(req.ID) > 64 {
		return errors.New("认领参数无效，请重新复制完整命令")
	}
	manager, e := url.Parse(req.Controller)
	if e != nil || manager.Scheme != "https" || manager.Hostname() == "" || manager.User != nil || req.Controller != "https://"+manager.Host {
		return errors.New("需要节点可达的 HTTPS 管理地址")
	}
	for _, pipe := range []*os.File{os.Stdin, os.Stdout} {
		st, e := pipe.Stat()
		if e != nil || st.Mode()&os.ModeNamedPipe == 0 {
			return errors.New("认领程序只接受安装器的私有管道")
		}
	}
	secret, e := io.ReadAll(io.LimitReader(os.Stdin, 128))
	defer clear(secret)
	if e != nil || len(secret) != 53 || secret[52] != '\n' {
		return errors.New("一次粘贴授权不完整，请重新复制")
	}
	req.Ticket = string(secret[:52])
	previous := previousKey(req.Scope)
	csr, key, e := identity.CSR(nodechannel.ClaimPrefix+req.ID, previous)
	if e != nil {
		return errors.New("未能生成本机续办密钥")
	}
	if previous == "" && !rememberKey(req.Scope, key) {
		fmt.Fprintln(os.Stderr, "当前内核无法保存短期续办密钥。本次安装若中断，请在面板重新生成。")
	}
	req.CSR = csr
	pin, e := identity.Pin(req.Fingerprint)
	if e != nil {
		return e
	}
	tr := &http.Transport{TLSClientConfig: pin, ForceAttemptHTTP2: true, MaxConnsPerHost: 1, MaxResponseHeaderBytes: 16 << 10}
	defer tr.CloseIdleConnections()
	var root atomic.Pointer[x509.Certificate]
	if e = nodechannel.ConfigureBootstrap(tr, req.Controller, req.Mode, nil, root.Store); e != nil {
		return e
	}
	c := http.Client{Transport: tr, Timeout: 11 * time.Second, CheckRedirect: nodechannel.RefuseRedirect}
	body, e := json.Marshal(req)
	if e != nil {
		return errors.New("认领资料编码失败")
	}
	defer clear(body)
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	var cert string
	for i := 0; i < 3; i++ {
		if i > 0 {
			time.Sleep(time.Second * time.Duration(i))
		}
		var retry bool
		cert, retry, e = claim(ctx, &c, req.Controller, body)
		if e == nil || !retry {
			break
		}
	}
	if e != nil {
		return e
	}
	lease := nodechannel.Lease{Binding: req.Binding, Scope: req.Scope, Pair: identity.Pair{Cert: cert, Key: key}}
	if req.Deploy != "native" {
		lease.CA = nodechannel.PublicRoot(root.Load())
	}
	encoded, e := lease.Encode()
	if e != nil {
		return e
	}
	if _, e = nodechannel.DecodeLease(encoded); e != nil {
		return e
	}
	if _, e = fmt.Fprintln(os.Stdout, encoded); e != nil {
		return errors.New("无法向安装器交付本机续办资料")
	}
	return nil
}

func claim(ctx context.Context, c *http.Client, origin string, body []byte) (string, bool, error) {
	r, err := http.NewRequestWithContext(ctx, "POST", origin+"/api/v2/node/claim", bytes.NewReader(body))
	if err != nil {
		return "", false, errors.New("管理地址无效")
	}
	r.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(r)
	if err != nil {
		// The URL is the fixed endpoint. Never print returned HTML, request
		// contents, response bodies, bearer values or the pasted command.
		message := "管理通道连接失败，请检查网络、端口和服务器时钟"
		var e *url.Error
		if errors.As(err, &e) {
			for _, reason := range []string{"外层 HTTPS", "控制器公钥", "控制器证书", "WebSocket", "内层控制器", "管理通道协议"} {
				if strings.Contains(e.Err.Error(), reason) {
					message = e.Err.Error()
					if len(message) > 480 {
						message = "管理通道验证失败，请核对站点证书与控制器身份"
					}
					return "", false, &nodechannel.Failure{Stage: nodechannel.Diagnostic(err), Err: errors.New(message)}
				}
			}
		}
		return "", true, errors.New(message)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
		var v struct {
			Cert string `json:"cert"`
		}
		if err = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&v); err != nil || v.Cert == "" {
			return "", true, errors.New("认领响应不完整")
		}
		return v.Cert, false, nil
	case 409:
		return "", false, &nodechannel.Failure{Stage: "claim-conflict", Err: errors.New("认领冲突，可能已由其他主机认领或面板配置已变化，请核实后重新生成")}
	case 410:
		return "", false, &nodechannel.Failure{Stage: "claim-expired", Err: errors.New("一次粘贴授权已过期，请回到面板重新生成")}
	case 403:
		return "", false, &nodechannel.Failure{Stage: "claim-denied", Err: errors.New("一次粘贴授权被拒绝，请核对撤销状态、节点、版本和本机权限")}
	case 404:
		return "", false, &nodechannel.Failure{Stage: "version", Err: errors.New("面板缺少 /api/v2/node/claim，请检查控制器版本和反代规则")}
	}
	return "", resp.StatusCode >= 500, fmt.Errorf("认领请求返回 HTTP %d，请核对控制器及反代状态", resp.StatusCode)
}
