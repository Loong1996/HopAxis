package plugins

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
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

// v2 is data only. A model publisher cannot select the renderer or include
// executable code. The operator independently pins the optional SDK build.
type LiveBundle struct {
	Format  string     `json:"format"`
	License string     `json:"license"`
	Looks   []LiveLook `json:"looks"`
}
type LiveLook struct {
	Character string      `json:"character"`
	Costume   string      `json:"costume"`
	Model     string      `json:"model"`
	Assets    []LiveAsset `json:"assets"`
}
type LiveAsset struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

func (v LiveLook) Cubism() bool { return strings.HasSuffix(v.Model, ".model3.json") }

var liveName = regexp.MustCompile("^[a-zA-Z0-9_./-]{1,192}$")
var badLive = errors.New("请复核本地素材、预置适配器、授权及文件摘要")

func safeAsset(name string) bool {
	return liveName.MatchString(name) && fs.ValidPath(name) && !strings.HasPrefix(name, ".") && !strings.Contains(name, "/.") && (strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".moc3") || strings.HasSuffix(name, ".png"))
}
func liveLabel(s string, limit int) bool {
	return s != "" && s == strings.TrimSpace(s) && len(s) <= limit && !strings.ContainsAny(s, "<>") && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}
func readLiveFile(path, digest string, limit int64) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || len(digest) != 64 {
		return nil, badLive
	}
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() > limit || st.Mode().Perm()&0022 != 0 {
		return nil, badLive
	}
	file, e := os.Open(path)
	if e != nil {
		return nil, badLive
	}
	defer file.Close()
	opened, e := file.Stat()
	if e != nil || !os.SameFile(st, opened) || opened.Mode().Perm()&0022 != 0 {
		return nil, badLive
	}
	raw, e := io.ReadAll(io.LimitReader(file, limit+1))
	if e != nil || int64(len(raw)) > limit || fmt.Sprintf("%x", sha256.Sum256(raw)) != digest {
		return nil, badLive
	}
	return raw, nil
}
func ReadLiveRuntime(path, digest string) ([]byte, error) {
	raw, e := readLiveFile(path, digest, 8<<20)
	if e != nil || !utf8.Valid(raw) || !bytes.HasPrefix(raw, []byte("/* HopAxis Cubism4 Pixi6 display0.4 */\n")) || !bytes.HasSuffix(raw, []byte("\n/* end HopAxis preset */\n")) {
		return nil, badLive
	}
	return raw, nil
}

// Preserve the exact case of model3 keys. Reject duplicates (including
// case aliases) before checking the same references that the SDK will use.
func liveJSON(d *json.Decoder, depth int) bool {
	if depth > 32 {
		return false
	}
	v, e := d.Token()
	if e != nil {
		return false
	}
	delim, ok := v.(json.Delim)
	if !ok {
		return true
	}
	var seen map[string]bool
	if delim == '{' {
		seen = map[string]bool{}
	}
	for d.More() {
		if delim == '{' {
			token, err := d.Token()
			key, ok := token.(string)
			lower := strings.ToLower(key)
			if err != nil || !ok || seen[lower] || lower == "__proto__" || lower == "constructor" || lower == "prototype" {
				return false
			}
			seen[lower] = true
		}
		if !liveJSON(d, depth+1) {
			return false
		}
	}
	_, e = d.Token()
	return e == nil
}

func liveReferences(raw []byte, files map[string][]byte) bool {
	type entry struct {
		File  string
		Sound json.RawMessage
	}
	var refs struct {
		Moc, Physics, Pose, DisplayInfo, UserData string
		Textures                                  []string
		Expressions                               []entry
		Motions                                   map[string][]entry
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil || string(top["Version"]) != "3" {
		return false
	}
	// Unknown file reference kinds are never forwarded to the adapter.
	var keys map[string]json.RawMessage
	if json.Unmarshal(top["FileReferences"], &keys) != nil {
		return false
	}
	for k := range keys {
		switch k {
		case "Moc", "Physics", "Pose", "DisplayInfo", "UserData", "Textures", "Expressions", "Motions":
		default:
			return false
		}
	}
	if json.Unmarshal(top["FileReferences"], &refs) != nil || len(refs.Textures) == 0 || len(refs.Textures) > 16 {
		return false
	}
	used := map[string]bool{}
	use := func(name, ext string) bool {
		used[name] = true
		return strings.HasSuffix(name, ext) && len(files[name]) != 0
	}
	if !use(refs.Moc, ".moc3") {
		return false
	}
	for _, v := range refs.Textures {
		if !use(v, ".png") {
			return false
		}
	}
	for _, v := range []string{refs.Physics, refs.Pose, refs.DisplayInfo, refs.UserData} {
		if v != "" && !use(v, ".json") {
			return false
		}
	}
	check := func(items []entry) bool {
		for _, v := range items {
			if len(v.Sound) != 0 || !use(v.File, ".json") {
				return false
			}
		}
		return true
	}
	if !check(refs.Expressions) {
		return false
	}
	for _, group := range refs.Motions {
		if !check(group) {
			return false
		}
	}
	return len(used) == len(files)
}

func ReadLiveBundle(path, digest string) (*LiveBundle, error) {
	raw, e := readLiveFile(path, digest, maxLivePackage)
	var bundle LiveBundle
	if e != nil || !DecodeStrict(raw, &bundle) || bundle.Format != "hopaxis.live2d.v2" || !liveLabel(bundle.License, 192) || len(bundle.Looks) == 0 || len(bundle.Looks) > 16 {
		return nil, badLive
	}
	seen := map[[2]string]bool{}
	size, count, pixels := 0, 0, 0
	for _, v := range bundle.Looks {
		pair := [2]string{v.Character, v.Costume}
		if seen[pair] || !liveLabel(v.Character, 64) || !liveLabel(v.Costume, 64) || strings.Contains(v.Model, "/") || !safeAsset(v.Model) {
			return nil, badLive
		}
		seen[pair] = true
		files := map[string][]byte{}
		for _, a := range v.Assets {
			count++
			size += len(a.Data)
			if count > 96 || size > 16<<20 || len(a.Data) == 0 || len(a.Data) > 8<<20 || !safeAsset(a.Name) || files[a.Name] != nil {
				return nil, badLive
			}
			switch filepath.Ext(a.Name) {
			case ".json":
				if !utf8.Valid(a.Data) || !json.Valid(a.Data) || !liveJSON(json.NewDecoder(bytes.NewReader(a.Data)), 0) {
					return nil, badLive
				}
			case ".png":
				cfg, e := png.DecodeConfig(bytes.NewReader(a.Data))
				if e != nil || cfg.Width > 4096 || cfg.Height > 4096 {
					return nil, badLive
				}
				pixels += cfg.Width * cfg.Height
				if pixels > 32<<20 {
					return nil, badLive
				}
				if _, e = png.Decode(bytes.NewReader(a.Data)); e != nil {
					return nil, badLive
				}
			case ".moc3":
				if !bytes.HasPrefix(a.Data, []byte("MOC3")) {
					return nil, badLive
				}
			}
			files[a.Name] = a.Data
		}
		model := files[v.Model]
		if model == nil {
			return nil, badLive
		}
		delete(files, v.Model)
		if v.Cubism() {
			if !liveReferences(model, files) {
				return nil, badLive
			}
		} else if !strings.HasSuffix(v.Model, ".png") || len(files) != 0 {
			return nil, badLive
		}
	}
	return &bundle, nil
}

// ValidWebPreset checks the offline tool's four-part layout and the exact
// source of the built-in bridge. This only verifies the packaging. The
// separately approved digest still has to cover the entire SDK payload.
func ValidWebPreset(raw []byte) bool {
	const prefix = "/* HopAxis Cubism4 Pixi6 display0.4 */\n"
	const suffix = "\n/* end HopAxis preset */\n"
	const bridgeSHA256 = "3e947ff275af3fd5c3234c0d31138fda57bd92589c27b2f4bfeab51cce677f2e"
	const divider = "\n;\n"
	if !bytes.HasPrefix(raw, []byte(prefix)) || !bytes.HasSuffix(raw, []byte(suffix)) || len(raw) <= len(prefix)+len(suffix) {
		return false
	}
	body := raw[len(prefix) : len(raw)-len(suffix)]
	i := bytes.LastIndex(body, []byte(divider))
	if i < 0 || fmt.Sprintf("%x", sha256.Sum256(body[i+len(divider):])) != bridgeSHA256 {
		return false
	}
	parts := bytes.SplitN(body[:i], []byte(divider), 3)
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if len(bytes.TrimSpace(p)) == 0 {
			return false
		}
	}
	return true
}
