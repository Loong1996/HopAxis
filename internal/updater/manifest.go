package updater

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
)

const sumsName = "SHA256SUMS"

// Only local configuration establishes trust. When multiple checks are
// configured every one must pass, including on cache and origin fallbacks.
type trust struct {
	file string
	pin  string
	key  ed25519.PublicKey
}

func readTrust() (trust, error) {
	t := trust{file: os.Getenv("HOPAXIS_SUMS_FILE"), pin: strings.ToLower(os.Getenv("HOPAXIS_SUMS_SHA256"))}
	if t.pin != "" && !validDigest(t.pin) {
		return t, errors.New("HOPAXIS_SUMS_SHA256 必须是清单的 64 位十六进制摘要")
	}
	if key := os.Getenv("HOPAXIS_RELEASE_KEY"); key != "" {
		pub, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(key))
		if err != nil || len(pub) != ed25519.PublicKeySize {
			return t, errors.New("HOPAXIS_RELEASE_KEY 必须是标准 Base64 编码的 32 字节 Ed25519 公钥")
		}
		t.key = pub
	}
	return t, nil
}

func validDigest(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

type manifest struct {
	raw, signature []byte
	digest         string
}

func (s source) smallFile(ctx context.Context, name string, limit int64) ([]byte, error) {
	r, err := s(ctx, name)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("文件读取失败或过大")
	}
	return data, nil
}

func (t trust) manifest(ctx context.Context, src source, name, asset string) (*manifest, error) {
	raw, err := src.smallFile(ctx, name, 1<<20)
	if err != nil {
		return nil, errors.New("无法读取 SHA256SUMS 或清单超过 1 MiB")
	}
	m := &manifest{raw: raw}
	if t.pin != "" {
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != t.pin {
			return nil, errors.New("清单与 HOPAXIS_SUMS_SHA256 不符")
		}
	}
	if t.key != nil {
		m.signature, err = src.smallFile(ctx, name+".sig", 1024)
		if err != nil {
			return nil, errors.New("无法读取清单签名 SHA256SUMS.sig")
		}
		sig, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(string(m.signature)))
		if err != nil || !ed25519.Verify(t.key, raw, sig) {
			return nil, errors.New("清单 Ed25519 签名校验失败")
		}
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || strings.TrimPrefix(strings.TrimPrefix(fields[1], "*"), "./") != asset {
			continue
		}
		if m.digest != "" {
			return nil, errors.New("校验项重复")
		}
		if len(fields) != 2 || !validDigest(fields[0]) {
			return nil, errors.New("更新包校验值格式错误")
		}
		m.digest = strings.ToLower(fields[0])
	}
	if m.digest == "" {
		return nil, errors.New("无匹配的架构或校验值")
	}
	return m, nil
}
