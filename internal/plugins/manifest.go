// Package plugins implements the closed, declarative HopAxis plugin format.
package plugins

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	BuiltinSource = "hopaxis"
	BuiltinID     = "bbr"
	builtinDigest = "233399ae71c11adbed756d2c19d041d66e011da0f4c11135ad5bcb3a584b6756"
	// Keep the old read-only snapshot verifiable until the admin upgrades it.
	readOnlyDigest = "da18255bc0be75a0e919627a1393671843c62413c57475c0808947bdfcd21f5a"
)

//go:embed catalog/bbr.json
var builtin string

type Manifest struct {
	Widgets     []string `json:"widgets,omitempty"`
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Actions     []string `json:"actions"`
}

type Package struct {
	Source   string `json:"source"`
	SHA256   string `json:"sha256"`
	Manifest string `json:"manifest"`
}

func Builtin() Package { return Package{BuiltinSource, builtinDigest, builtin} }

var (
	slug    = regexp.MustCompile(`^[a-z][a-z0-9-]{0,47}$`)
	version = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$`)
)

func Newer(next, prior string) bool {
	if !version.MatchString(next) || !version.MatchString(prior) {
		return false
	}
	old := strings.Split(prior, ".")
	for i, part := range strings.Split(next, ".") {
		a, _ := strconv.Atoi(part)
		b, _ := strconv.Atoi(old[i])
		if a != b {
			return a > b
		}
	}
	return false
}

func plain(s string, limit int) bool {
	return len(s) <= limit && strings.TrimSpace(s) != "" && strings.IndexFunc(s, func(r rune) bool {
		return !unicode.IsPrint(r) || r == utf8.RuneError
	}) < 0
}

// Consume the exact key set once. encoding/json's normal object decoding
// would accept duplicate keys and case-insensitive aliases.
func parse(data []byte) (Manifest, error) {
	var m Manifest
	fields := map[string]any{"id": &m.ID, "name": &m.Name, "description": &m.Description, "version": &m.Version, "actions": &m.Actions, "widgets": &m.Widgets}
	bad := errors.New("清单必须是单个 JSON 对象，字段须完整且不能重复或扩展")
	d := json.NewDecoder(bytes.NewReader(data))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return m, bad
	}
	for d.More() {
		t, e := d.Token()
		key, ok := t.(string)
		if e != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return m, bad
		}
		delete(fields, key)
	}
	delete(fields, "widgets") // Optional for all pre-dashboard packages.
	if t, e := d.Token(); e != nil || t != json.Delim('}') || len(fields) != 0 || d.Decode(new(any)) != io.EOF {
		return m, bad
	}
	return m, nil
}

func (p Package) Verify() (Manifest, error) {
	var zero Manifest
	if !slug.MatchString(p.Source) || len(p.Manifest) > 8192 || !utf8.ValidString(p.Manifest) {
		return zero, errors.New("来源标识无效，或清单超出 8 KiB UTF-8 限制")
	}
	sum := sha256.Sum256([]byte(p.Manifest))
	if p.SHA256 != hex.EncodeToString(sum[:]) {
		return zero, errors.New("清单 SHA-256 与固定摘要不符")
	}
	m, e := parse([]byte(p.Manifest))
	if e != nil {
		return zero, e
	}
	if !slug.MatchString(m.ID) || !version.MatchString(m.Version) || !plain(m.Name, 96) || !plain(m.Description, 512) {
		return zero, errors.New("请检查插件标识、三段版本号、名称和说明")
	}
	legacy := p.Source == BuiltinSource && m.ID == BuiltinID && p.SHA256 == readOnlyDigest
	if (p.Source == BuiltinSource || m.ID == BuiltinID) && p != Builtin() && !legacy {
		return zero, errors.New("内置插件及来源不可替换")
	}
	if m.Actions == nil || (len(m.Actions) == 0 && len(m.Widgets) == 0) {
		return zero, errors.New("清单需要明确的动作列表和至少一个动作或面板组件")
	}
	for i, key := range m.Widgets {
		switch key {
		case "nodes.health", "nodes.throughput", "routes.ix", "routes.disabled", "traffic.entries", "jobs.recent":
		default:
			return zero, errors.New("不支持的面板组件")
		}
		if slices.Contains(m.Widgets[:i], key) {
			return zero, errors.New("不能重复添加同一面板组件")
		}
	}
	for i, a := range m.Actions {
		if IsWrite(a) && p != Builtin() {
			return zero, errors.New("仅内置 BBR 插件可申请写入权限")
		}
		if !allowed(a) || slices.Contains(m.Actions[:i], a) {
			return zero, errors.New("清单包含未知或重复动作")
		}
	}
	return m, nil
}

func allowed(action string) bool {
	switch action {
	case spec.PluginInfo, spec.PluginInspect, spec.PluginPlan, spec.PluginApply, spec.PluginRestore:
		return true
	}
	return false
}

func IsWrite(action string) bool {
	return action == spec.PluginApply || action == spec.PluginRestore
}

func ValidAlgorithm(v string) bool       { return v == "bbr" || v == "cubic" || v == "reno" }
func ValidQdisc(v string) bool           { return v == "fq" || v == "fq_codel" }
func ValidBBR(p spec.BBRParameters) bool { return ValidAlgorithm(p.Algorithm) && ValidQdisc(p.Qdisc) }

func ValidApproval(c spec.PluginCommand) bool {
	return IsWrite(c.Action) && c.Approval != nil && c.Approval.Confirmed && c.Approval.Digest == builtinDigest &&
		ValidBBR(c.Approval.Expected) && c.Target != nil && ValidBBR(*c.Target)
}

// ValidateAction is called on both sides of the management connection.
func ValidateAction(action string, target *spec.BBRParameters) error {
	if !allowed(action) {
		return errors.New("未知插件动作")
	}
	if action == spec.PluginPlan || IsWrite(action) {
		if target == nil || !ValidBBR(*target) {
			return errors.New("请选择 bbr、cubic 或 reno 和 fq 或 fq_codel")
		}
	} else if target != nil {
		return errors.New("只读动作不接受参数")
	}
	return nil
}
