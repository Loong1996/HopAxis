// Package plugins implements the closed, declarative HopAxis plugin format.
package plugins

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	BuiltinSource   = "hopaxis"
	BuiltinID       = "bbr"
	builtinDigest   = "6afef13bed5bd98b33e020fce8722d065a8a03fadfac3a5e6d31558d2e689d63"
	LegacyBBRDigest = "233399ae71c11adbed756d2c19d041d66e011da0f4c11135ad5bcb3a584b6756"
	// Keep the old read-only snapshot verifiable until the admin upgrades it.
	readOnlyDigest = "da18255bc0be75a0e919627a1393671843c62413c57475c0808947bdfcd21f5a"
)

//go:embed catalog/bbr.json
var builtin string

type Manifest struct {
	Declaration
	Guide []string       `json:"guide,omitempty"`
	Data  []ResourceData `json:"data,omitempty"`
}

type Declaration struct {
	Assets        []Asset      `json:"assets,omitempty"`
	Operations    []Operation  `json:"operations,omitempty"`
	Settings      []Setting    `json:"settings,omitempty"`
	Resources     []Resource   `json:"resources,omitempty"`
	Pages         []Page       `json:"pages,omitempty"`
	Extensions    []Extension  `json:"extensions,omitempty"`
	Requires      []Dependency `json:"requires,omitempty"`
	MinController string       `json:"min_controller,omitempty"`
	Widgets       []string     `json:"widgets,omitempty"`
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	Version       string       `json:"version"`
	Description   string       `json:"description"`
	Actions       []string     `json:"actions"`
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

func (p Package) Verify() (Manifest, error) {
	var zero Manifest
	if !slug.MatchString(p.Source) || len(p.Manifest) > 32<<10 || !utf8.ValidString(p.Manifest) {
		return zero, errors.New("来源标识无效，或离线包超出 32 KiB UTF-8 限制")
	}
	sum := sha256.Sum256([]byte(p.Manifest))
	if p.SHA256 != hex.EncodeToString(sum[:]) {
		return zero, errors.New("清单 SHA-256 与固定摘要不符")
	}
	m, e := parse([]byte(p.Manifest), p.Source)
	if e != nil {
		return zero, e
	}
	if !slug.MatchString(m.ID) || !version.MatchString(m.Version) || !plain(m.Name, 96) || !plain(m.Description, 512) {
		return zero, errors.New("请检查插件标识、三段版本号、名称和说明")
	}
	legacy := p.Source == BuiltinSource && m.ID == BuiltinID && (p.SHA256 == readOnlyDigest || p.SHA256 == LegacyBBRDigest)
	if (p.Source == BuiltinSource || m.ID == BuiltinID) && p != Builtin() && !legacy {
		return zero, errors.New("内置插件及来源不可替换")
	}
	if err := m.verifyOperations(p); err != nil {
		return zero, err
	}
	if m.Actions == nil || (len(m.Actions) == 0 && len(m.Operations) == 0 && len(m.Widgets) == 0 && len(m.Pages) == 0 && len(m.Settings) == 0 && len(m.Resources) == 0) {
		return zero, errors.New("须声明动作列表，并提供动作、组件、页面、设置或资源")
	}
	if err := m.validate(); err != nil {
		return zero, err
	}
	for i, a := range m.Actions {
		if IsWrite(a) && p != Builtin() && !(legacy && p.SHA256 == LegacyBBRDigest) {
			return zero, errors.New("仅内置 BBR 插件可申请写入权限")
		}
		if !allowed(a) || slices.Contains(m.Actions[:i], a) {
			return zero, errors.New("清单包含未知或重复动作")
		}
	}
	return m, nil
}

func validateWidgets(widgets []string) error {
	for i, key := range widgets {
		switch key {
		case "nodes.health", "nodes.throughput", "routes.ix", "routes.disabled", "traffic.entries", "jobs.recent":
		default:
			return errors.New("不支持的面板组件")
		}
		if slices.Contains(widgets[:i], key) {
			return errors.New("不能重复添加同一面板组件")
		}
	}
	return nil
}

func allowed(action string) bool {
	switch action {
	case spec.PluginInfo, spec.PluginInspect, spec.PluginPlan, spec.PluginApply, spec.PluginRestore:
		return true
	}
	return false
}

// Some Linux distributions boot with pfifo_fast. Preserve this value for
// restoration only. A plan must still choose fq or fq_codel.
func ValidBBRBaseline(p spec.BBRParameters) bool {
	return ValidBBR(p) || p.Qdisc == "pfifo_fast" && ValidAlgorithm(p.Algorithm) && validTuning(p)
}

func IsWrite(action string) bool {
	return action == spec.PluginApply || action == spec.PluginRestore
}

func ValidAlgorithm(v string) bool { return v == "bbr" || v == "cubic" || v == "reno" }
func ValidQdisc(v string) bool     { return v == "fq" || v == "fq_codel" }
func ValidBBR(p spec.BBRParameters) bool {
	return ValidAlgorithm(p.Algorithm) && ValidQdisc(p.Qdisc) && validTuning(p)
}

func ValidApproval(c spec.PluginCommand) bool {
	return validBBRApproval(c)
}

// ValidateAction is called on both sides of the management connection.
func ValidateAction(action string, target *spec.BBRParameters) error {
	if !allowed(action) {
		return errors.New("未知插件动作")
	}
	if action == spec.PluginPlan || IsWrite(action) {
		if target == nil || !ValidAlgorithm(target.Algorithm) || (!ValidQdisc(target.Qdisc) && !(action == spec.PluginRestore && target.Qdisc == "pfifo_fast")) {
			return errors.New("请选择 bbr、cubic 或 reno 和 fq 或 fq_codel")
		}
		if !validTuning(*target) {
			if AdvancedBBR(target) {
				return errors.New("请核对保活时间、间隔、探测次数、慢启动和其余 TCP 参数的允许范围")
			}
			return errors.New("TCP 缓冲须为递增或相等的三项字节值（4096 至 134217728），MTU 探测限 0 至 2，Fast Open 限 0 至 3")
		}
	} else if target != nil {
		return errors.New("只读动作不接受参数")
	}
	return nil
}
