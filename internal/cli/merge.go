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
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/control"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/migration"
)

func mergeInputFile(path string, private bool) (*os.File, error) {
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || private && info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("需要可读的普通文件，敏感资料须为 0600 或更严格权限")
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	current, e := f.Stat()
	if e != nil || !os.SameFile(info, current) || !current.Mode().IsRegular() || private && current.Mode().Perm()&0077 != 0 {
		f.Close()
		return nil, errors.New("迁移资料文件已变化")
	}
	return f, nil
}
func mergeSecret(path string) (string, error) {
	f, e := mergeInputFile(path, true)
	if e != nil {
		return "", e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 1027))
	defer clear(raw)
	if e != nil || len(raw) > 1026 {
		return "", errors.New("私有口令文件无效")
	}
	return strings.TrimRight(string(raw), "\r\n"), nil
}

// Check the file type locally before sending login material or any source
// bytes. A SQLite backup can contain both controller keys and customer data.
func mergeLocalFormat(src io.ReadSeeker, size int64, req control.MergeRequest) error {
	if _, e := src.Seek(0, io.SeekStart); e != nil {
		return e
	}
	header, e := io.ReadAll(io.LimitReader(src, 4096))
	if e != nil {
		return e
	}
	defer clear(header)
	switch req.Format {
	case "catalog":
		if req.Plain || req.Passphrase != "" || req.Fingerprint != "" || req.Source == "" || size > 32<<20 || !bytes.HasPrefix(bytes.TrimSpace(header), []byte("{")) {
			return errors.New("目录需提供稳定的 --source 和不超过 32 MiB 的普通 JSON，不可混用备份选项")
		}
	case "backup":
		switch {
		case bytes.HasPrefix(header, []byte("SQLite format 3\x00")):
			if !req.Plain || req.Passphrase != "" {
				return errors.New("明文 SQLite 需明确指定 --allow-plaintext 且不提供解密口令，未上传")
			}
		case bytes.HasPrefix(header, []byte("age-encryption.org/v1")):
			if req.Plain || len(req.Passphrase) < 16 || len(req.Passphrase) > 1024 {
				return errors.New("加密备份需指定独立备份口令文件，不可同时选择明文")
			}
		default:
			return errors.New("来源不是受支持的控制器备份，未上传")
		}
	default:
		return errors.New("仅支持 backup 或 catalog")
	}
	return nil
}

type mergeClient struct {
	client *http.Client
	target string
}

func (c mergeClient) request(ctx context.Context, path, mime string, body io.Reader, out any) error {
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, c.target+"/api/v2/"+path, body)
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", mime)
	req.Header.Set("Accept", "application/json")
	response, e := c.client.Do(req)
	if e != nil {
		return e
	}
	defer response.Body.Close()
	if response.StatusCode != 200 && response.StatusCode != 204 {
		var issue struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(response.Body, 2048)).Decode(&issue)
		return fmt.Errorf("目标控制器返回 HTTP %d，%s", response.StatusCode, issue.Error)
	}
	if out == nil {
		_, e = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
		return e
	}
	return json.NewDecoder(io.LimitReader(response.Body, 32<<20)).Decode(out)
}
func (c mergeClient) submit(ctx context.Context, action string, input control.MergeRequest, src io.ReadSeeker) (control.MergeReport, error) {
	var result control.MergeReport
	if _, e := src.Seek(0, io.SeekStart); e != nil {
		return result, e
	}
	raw, e := json.Marshal(input)
	if e != nil {
		return result, e
	}
	defer clear(raw)
	var envelope bytes.Buffer
	writer := multipart.NewWriter(&envelope)
	if e = writer.WriteField("manifest", string(raw)); e != nil {
		return result, e
	}
	if _, e = writer.CreateFormFile("source", "snapshot"); e != nil {
		return result, e
	}
	split := envelope.Len()
	if e = writer.Close(); e != nil {
		return result, e
	}
	parts := envelope.Bytes()
	defer clear(parts)
	payload := io.MultiReader(bytes.NewReader(parts[:split]), src, bytes.NewReader(parts[split:]))
	e = c.request(ctx, "merge/"+action, writer.FormDataContentType(), payload, &result)
	return result, e
}
func merge(ctx context.Context, fs *flag.FlagSet, args []string) error {
	addr := fs.String("controller", env("CONTROLLER", "https://127.0.0.1:9810"), "目标控制器 HTTPS 地址")
	pin := fs.String("fingerprint", env("FINGERPRINT", ""), "独立核对的目标控制器公钥指纹")
	pwd := fs.String("password-file", env("ADMIN_PASSWORD_FILE", ""), "目标主管理员的私有密码文件")
	otp := fs.String("otp-file", "", "本次登录动态码或恢复码文件")
	kind := fs.String("format", "backup", "backup 或 catalog")
	from := fs.String("from", "", "离线 SQLite 快照、加密归档或目录 JSON 文件，源只读")
	legacy := fs.String("legacy-data", "", "可选的 realmctl v0.12.0 数据目录副本，先在本机只读转换")
	node := fs.String("node", "", "旧目录转换的节点 ID")
	address := fs.String("address", "", "旧目录转换的对外地址")
	label := fs.String("source", "", "目录来源标识。相同来源的后续快照必须保持一致")
	sourcePin := fs.String("source-fingerprint", "", "独立核对的来源控制器公钥指纹")
	sha := fs.String("sha256", "", "期望的来源文件 SHA256，按原始文件计算")
	pass := fs.String("passphrase-file", "", "加密来源的私有口令文件")
	plain := fs.Bool("allow-plaintext", false, "明确允许向已验证的目标上传明文 SQLite 快照，须提供摘要或来源指纹")
	choices := fs.String("decisions", "", "冲突裁决 JSON 数组文件")
	page := fs.Int("mapping-page", 1, "预览映射页码，每页 500 项。确认时使用第 1 页和完整摘要")
	confirm := fs.String("confirm", "", "仅在新预览与指定摘要完全相同时执行，留空只预览")
	output := fs.String("out", "", "新建权限 0600 的预览或回执文件，默认输出 JSON 至标准输出")
	if e := parse(fs, args); e != nil {
		return e
	}
	target, e := url.Parse(*addr)
	if e != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil || target.RawQuery != "" || target.Fragment != "" || strings.TrimSuffix(target.Path, "/") != "" {
		return errors.New("无效的目标 HTTPS 控制器地址")
	}
	if *pwd == "" || *pin == "" || (*from == "") == (*legacy == "") {
		return errors.New("需要 --controller、--fingerprint、--password-file，并且只选择 --from 或 --legacy-data")
	}
	tls, e := identity.Pin(*pin)
	if e != nil {
		return e
	}
	if *page < 1 || *page > 1 && *confirm != "" {
		return errors.New("映射页码从 1 开始，仅第 1 页可确认")
	}
	request := control.MergeRequest{Format: *kind, Source: *label, Fingerprint: *sourcePin, SHA256: *sha, Plain: *plain, MappingPage: *page}
	var source io.ReadSeeker
	if *legacy != "" {
		if *node == "" || *label == "" {
			return errors.New("旧版数据转换需要 --source 与 --node")
		}
		var catalog bytes.Buffer
		if e = migration.Run([]string{"--data", *legacy, "--node", *node, "--address", *address}, &catalog, os.Stderr); e != nil {
			return e
		}
		source = bytes.NewReader(catalog.Bytes())
		request.Format = "catalog"
	} else {
		if request.Format == "backup" && *sha == "" && *sourcePin == "" {
			return errors.New("控制器备份需要独立核对 --source-fingerprint 或 --sha256")
		}
		if request.Format == "catalog" && request.Source == "" {
			return errors.New("迁移目录需要稳定的 --source 标识")
		}
		file, e := mergeInputFile(*from, request.Plain)
		if e != nil {
			return e
		}
		defer file.Close()
		source = file
	}
	hash := sha256.New()
	n, e := io.Copy(hash, io.LimitReader(source, (1<<30)+1))
	if e != nil || n == 0 || n > 1<<30 {
		return errors.New("合并来源为空、不可读或超过 1 GiB")
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if *sha != "" && !identity.Matches(*sha, digest) {
		return errors.New("来源文件摘要与确认值不一致")
	}
	request.SHA256 = digest
	if *pass != "" {
		request.Passphrase, e = mergeSecret(*pass)
		if e != nil {
			return e
		}
	}
	if e = mergeLocalFormat(source, n, request); e != nil {
		return e
	}
	if *choices != "" {
		file, e := mergeInputFile(*choices, false)
		if e != nil {
			return e
		}
		defer file.Close()
		reader := &io.LimitedReader{R: file, N: (1 << 20) + 1}
		dec := json.NewDecoder(reader)
		dec.DisallowUnknownFields()
		if e = dec.Decode(&request.Decisions); e != nil || dec.Decode(new(any)) != io.EOF || reader.N <= 0 {
			return errors.New("请提供不超过 1 MiB 的冲突裁决 JSON 数组")
		}
	}
	var w io.Writer = os.Stdout
	var outFile *os.File
	complete := false
	if *output != "" {
		f, e := os.OpenFile(*output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		defer func() {
			if !complete {
				f.Close()
				os.Remove(*output)
			}
		}()
		w, outFile = f, f
	}
	password, e := mergeSecret(*pwd)
	if e != nil {
		return e
	}
	login := map[string]string{"password": password}
	if *otp != "" {
		code, e := mergeSecret(*otp)
		if e != nil || code == "" || len(code) > 128 || strings.ContainsAny(code, "\r\n\x00") {
			return errors.New("请检查私有动态码或恢复码文件")
		}
		login["otp"] = code
	}
	payload, _ := json.Marshal(login)
	defer clear(payload)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Timeout: 11 * time.Minute, Jar: jar, Transport: &http.Transport{TLSClientConfig: tls}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	remote := mergeClient{client: client, target: strings.TrimSuffix(*addr, "/")}
	if e = remote.request(ctx, "login", "application/json", bytes.NewReader(payload), nil); e != nil {
		return e
	}
	defer remote.request(ctx, "logout", "application/json", strings.NewReader("{}"), nil)
	result, e := remote.submit(ctx, "preview", request, source)
	if e != nil {
		return e
	}
	if *confirm != "" {
		if result.Status != "review" || result.Preview == "" || !identity.Matches(result.Digest, *confirm) {
			return errors.New("影响摘要不一致或仍有未裁决冲突，未执行合并。请重新预览")
		}
		request.Preview = result.Preview
		request.Confirm = *confirm
		result, e = remote.submit(ctx, "apply", request, source)
		if e != nil {
			return e
		}
	}
	// The separate command used to apply performs a fresh authenticated
	// preview. No bearer session or confirmation token is written to disk.
	result.Preview = ""
	result.Expires = 0
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if e = enc.Encode(result); e != nil {
		return e
	}
	if outFile != nil {
		if e = outFile.Sync(); e != nil {
			return e
		}
		if e = outFile.Close(); e != nil {
			return e
		}
		complete = true
	}
	return nil
}
