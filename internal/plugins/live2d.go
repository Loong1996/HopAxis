package plugins

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxLivePackage = 24 << 20

// A separately licensed administrator-supplied bundle is NOT a plugin
// manifest. Only the sandbox renderer receives it, never a host script.
type LiveBundle struct {
	Format  string      `json:"format"`
	License string      `json:"license"`
	Runtime []byte      `json:"runtime"`
	Model   string      `json:"model"`
	Assets  []LiveAsset `json:"assets"`
}

type LiveAsset struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

var liveName = regexp.MustCompile("^[a-zA-Z0-9_./-]{1,192}$")

func safeAsset(name string) bool {
	return liveName.MatchString(name) && fs.ValidPath(name) && !strings.HasPrefix(name, ".") && !strings.Contains(name, "/.") && (strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".moc3") || strings.HasSuffix(name, ".png"))
}
func ReadLiveBundle(path, digest string) (*LiveBundle, error) {
	bad := errors.New("请在控制器上配置已获授权的 Live2D 包并复核文件和摘要")
	if !filepath.IsAbs(path) || len(digest) != 64 {
		return nil, bad
	}
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() > maxLivePackage || st.Mode().Perm()&0022 != 0 {
		return nil, bad
	}
	file, e := os.Open(path)
	if e != nil {
		return nil, bad
	}
	defer file.Close()
	body, e := io.ReadAll(io.LimitReader(file, maxLivePackage+1))
	if e != nil || len(body) > maxLivePackage || fmt.Sprintf("%x", sha256.Sum256(body)) != digest {
		return nil, bad
	}
	var bundle LiveBundle
	if !DecodeStrict(body, &bundle) || bundle.Format != "hopaxis.live2d.v1" || len(bundle.Runtime) < 1 || len(bundle.Runtime) > 8<<20 || !utf8.Valid(bundle.Runtime) ||
		strings.TrimSpace(bundle.License) == "" || len(bundle.License) > 192 || strings.IndexFunc(bundle.License, unicode.IsControl) >= 0 ||
		!safeAsset(bundle.Model) || !strings.HasSuffix(bundle.Model, ".model3.json") || strings.Contains(bundle.Model, "/") || len(bundle.Assets) > 96 {
		return nil, bad
	}
	assets := map[string][]byte{}
	for _, a := range bundle.Assets {
		if _, exists := assets[a.Name]; exists {
			return nil, bad
		}
		assets[a.Name] = a.Data
	}
	var model struct {
		Version        int
		FileReferences struct {
			Moc      string
			Textures []string
		}
	}
	if json.Unmarshal(assets[bundle.Model], &model) != nil || model.Version != 3 || !strings.HasSuffix(model.FileReferences.Moc, ".moc3") ||
		len(assets[model.FileReferences.Moc]) == 0 || len(model.FileReferences.Textures) == 0 || len(model.FileReferences.Textures) > 16 {
		return nil, bad
	}
	for _, name := range model.FileReferences.Textures {
		if !strings.HasSuffix(name, ".png") || len(assets[name]) == 0 {
			return nil, bad
		}
	}
	total := len(bundle.Runtime)
	for name, raw := range assets {
		if !safeAsset(name) || len(raw) == 0 || len(raw) > 8<<20 {
			return nil, bad
		}
		if strings.HasSuffix(name, ".json") && !json.Valid(raw) {
			return nil, bad
		}
		total += len(raw)
	}
	if total > 16<<20 {
		return nil, bad
	}
	return &bundle, nil
}
