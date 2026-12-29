// Package market implements signed, declarative business modules and palettes.
// Manifests are data only. They cannot register code, URLs, SQL or templates.
package market

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/mod/semver"
)

type Manifest struct {
	Kind        string       `json:"kind"`
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Version     string       `json:"version"`
	MinHost     string       `json:"min_host"`
	BeforeHost  string       `json:"before_host"`
	Requires    []Dependency `json:"requires,omitempty"`
	Permissions []string     `json:"permissions,omitempty"`
	Fields      []Field      `json:"fields,omitempty"`
	States      []State      `json:"states,omitempty"`
	Cards       []Card       `json:"cards,omitempty"`
	Theme       *Palette     `json:"theme,omitempty"`
}

type Dependency struct {
	ID  string `json:"id"`
	Min string `json:"min,omitempty"`
}

type Field struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Type     string   `json:"type"`
	Required bool     `json:"required,omitempty"`
	Options  []string `json:"options,omitempty"`
}

type State struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Next  []string `json:"next,omitempty"`
}

type Card struct {
	Label string `json:"label"`
	State string `json:"state,omitempty"`
	Sum   string `json:"sum,omitempty"`
}

type Palette struct {
	Revision int    `json:"revision"`
	Light    string `json:"light"`
	Dark     string `json:"dark"`
	Bundle   string `json:"bundle,omitempty"`
}

var (
	slug   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	color  = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	rights = []string{"records.read", "records.create", "records.update", "records.transition", "records.delete"}
)

func release(v string) bool {
	return len(v) <= 32 && semver.IsValid("v"+v) && semver.Canonical("v"+v) == "v"+v && semver.Prerelease("v"+v) == ""
}
func Compare(a, b string) int { return semver.Compare("v"+a, "v"+b) }

func (m Manifest) Compatible(host string) bool {
	host = strings.TrimPrefix(host, "v")
	return release(host) && Compare(host, m.MinHost) >= 0 && Compare(host, m.BeforeHost) < 0
}

func readable(s string, limit int) bool {
	return s != "" && strings.TrimSpace(s) == s && utf8.RuneCountInString(s) <= limit && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '<' || r == '>'
	})
}

func (m Manifest) Validate() error {
	if !readable(m.Name, 48) || !readable(m.Description, 200) || !release(m.Version) || !release(m.MinHost) || !release(m.BeforeHost) || Compare(m.MinHost, m.BeforeHost) >= 0 {
		return errors.New("包名称、说明、版本或控制器版本范围无效")
	}
	if m.Kind == "theme" {
		if !strings.HasPrefix(m.ID, "custom-") || !slug.MatchString(strings.TrimPrefix(m.ID, "custom-")) || m.Theme == nil ||
			!color.MatchString(m.Theme.Light) || !color.MatchString(m.Theme.Dark) || m.Theme.Revision < 1 || m.Theme.Revision > 999999 ||
			len(m.Requires)+len(m.Fields)+len(m.Cards)+len(m.States)+len(m.Permissions) != 0 {
			return errors.New("主题只能声明自定义配色和修订号")
		}
		if m.Theme.Bundle != "" {
			return validateBundle(m.Theme.Bundle)
		}
		return nil
	}
	if m.Kind != "module" || !strings.HasPrefix(m.ID, "mod-") || !slug.MatchString(m.ID[4:]) || m.Theme != nil {
		return errors.New("模块标识须以 mod- 开头，且不能携带主题")
	}
	if len(m.Requires) > 12 || len(m.Fields) < 1 || len(m.Fields) > 16 || len(m.States) < 1 || len(m.States) > 12 || len(m.Cards) < 1 || len(m.Cards) > 6 {
		return errors.New("模块依赖、字段、状态或卡片数量无效")
	}
	seen := map[string]bool{m.ID: true}
	for _, d := range m.Requires {
		id, isModule := strings.CutPrefix(d.ID, "mod-")
		if !slug.MatchString(id) || seen[d.ID] || (isModule && !release(d.Min)) || (!isModule && d.Min != "") {
			return errors.New("模块依赖重复、自引用或版本无效")
		}
		seen[d.ID] = true
	}
	for i, p := range m.Permissions {
		if !slices.Contains(rights, p) || slices.Contains(m.Permissions[:i], p) {
			return errors.New("未知或重复的模块权限")
		}
	}
	if !slices.Contains(m.Permissions, "records.read") || !slices.Contains(m.Permissions, "records.create") ||
		(len(m.States) > 1 && !slices.Contains(m.Permissions, "records.transition")) {
		return errors.New("请声明业务记录的读写及所需状态流转权限")
	}
	fields := map[string]string{}
	for _, f := range m.Fields {
		if !slug.MatchString(f.ID) || fields[f.ID] != "" || !readable(f.Label, 40) || !slices.Contains([]string{"text", "note", "date", "integer", "select"}, f.Type) ||
			len(f.Options) > 24 || (f.Type == "select") != (len(f.Options) > 0) {
			return errors.New("字段标识、类型或选项无效")
		}
		for i, v := range f.Options {
			if !readable(v, 48) || slices.Contains(f.Options[:i], v) {
				return errors.New("选项格式无效或重复")
			}
		}
		fields[f.ID] = f.Type
	}
	states := map[string]State{}
	for _, st := range m.States {
		if !slug.MatchString(st.ID) || states[st.ID].ID != "" || !readable(st.Label, 40) {
			return errors.New("状态标识或名称无效")
		}
		states[st.ID] = st
	}
	for _, st := range m.States {
		for i, id := range st.Next {
			if states[id].ID == "" || id == st.ID || slices.Contains(st.Next[:i], id) {
				return errors.New("无效的状态流转")
			}
		}
	}
	reachable := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		if reachable[id] {
			return
		}
		reachable[id] = true
		for _, next := range states[id].Next {
			visit(next)
		}
	}
	visit(m.States[0].ID)
	if len(reachable) != len(states) {
		return errors.New("存在无法从初始状态到达的状态")
	}
	for _, c := range m.Cards {
		if !readable(c.Label, 40) || (c.State != "" && !reachable[c.State]) || (c.Sum != "" && fields[c.Sum] != "integer") {
			return errors.New("卡片只支持按状态计数或整数求和")
		}
	}
	return nil
}
