package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Offline bundles stay inside Package.Manifest. Its original digest (and
// catalog signature, when present) therefore covers the guide and every row.
type offlineBundle struct {
	Format   string          `json:"format"`
	Source   string          `json:"source"`
	Manifest json.RawMessage `json:"manifest"`
	Guide    []string        `json:"guide"`
	Data     []ResourceData  `json:"data"`
}

type Setting struct {
	Key     string          `json:"key"`
	Label   string          `json:"label"`
	Type    string          `json:"type"`
	Default json.RawMessage `json:"default"`
	Min     *int            `json:"min,omitempty"`
	Max     *int            `json:"max,omitempty"`
	Options []string        `json:"options,omitempty"`
}

type Resource struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Limit int    `json:"limit"`
}

type Record struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type ResourceData struct {
	Resource string   `json:"resource"`
	Records  []Record `json:"records"`
}

type Asset struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Text  string `json:"text"`
}

type Page struct {
	Sidebar    bool     `json:"sidebar,omitempty"`
	Assets     []string `json:"assets,omitempty"`
	Operations []string `json:"operations,omitempty"`
	Key        string   `json:"key"`
	Title      string   `json:"title"`
	Widgets    []string `json:"widgets,omitempty"`
	Settings   []string `json:"settings,omitempty"`
	Resources  []string `json:"resources,omitempty"`
}

type Extension struct {
	Point string `json:"point"`
	Page  string `json:"page"`
}

type Dependency struct {
	Source     string `json:"source"`
	ID         string `json:"id"`
	MinVersion string `json:"min_version"`
	MaxVersion string `json:"max_version,omitempty"`
}

func (d Dependency) Accepts(source, v string) bool {
	return source == d.Source && version.MatchString(v) && !Newer(d.MinVersion, v) && (d.MaxVersion == "" || !Newer(v, d.MaxVersion))
}

func (m Manifest) SupportsController(build string) bool {
	v := strings.TrimPrefix(build, "v")
	return m.MinController == "" || version.MatchString(v) && !Newer(m.MinController, v)
}

// Reject duplicates, nulls and case aliases (including Unicode fold aliases)
// before decoding into closed structs. Only setting value maps use slug keys.
var fieldName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)

func uniqueFields(d *json.Decoder, depth int) bool {
	if depth > 10 {
		return false
	}
	t, e := d.Token()
	if e != nil || t == nil {
		return false
	}
	delim, ok := t.(json.Delim)
	if !ok {
		return true
	}
	seen := map[string]bool{}
	for d.More() {
		if delim == '{' {
			k, e := d.Token()
			key, ok := k.(string)
			if e != nil || !ok || !fieldName.MatchString(key) || seen[key] {
				return false
			}
			seen[key] = true
		}
		if !uniqueFields(d, depth+1) {
			return false
		}
	}
	_, e = d.Token()
	return e == nil
}

func DecodeStrict(raw []byte, dst any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	if !utf8.Valid(raw) || !uniqueFields(d, 0) || d.Decode(new(any)) != io.EOF {
		return false
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(dst) == nil
}

func parse(raw []byte, source string) (Manifest, error) {
	var m Manifest
	var b offlineBundle
	var top struct {
		Format json.RawMessage `json:"format"`
	}
	if json.Unmarshal(raw, &top) == nil && top.Format != nil {
		if !DecodeStrict(raw, &b) || b.Format != "hopaxis.plugin.v1" || b.Source != source || len(b.Guide) == 0 || b.Data == nil {
			return m, errors.New("离线包格式、来源、说明或初始数据无效")
		}
		m.Guide, m.Data = b.Guide, b.Data
		raw = b.Manifest
	}
	if len(raw) > 8192 || !DecodeStrict(raw, &m.Declaration) {
		return m, errors.New("清单须为 8 KiB 以内的单个 JSON 对象，字段须完整且不能重复或扩展")
	}
	return m, nil
}

func textOnly(s string, n int) bool {
	return plain(s, n) && !strings.ContainsAny(s, "<>") && !strings.Contains(s, "://")
}

func (r Record) Valid() bool { return slug.MatchString(r.Key) && textOnly(r.Value, 512) }

func (s Setting) Accepts(raw json.RawMessage) bool {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return false
	}
	switch s.Type {
	case "integer":
		var n int
		return s.Min != nil && s.Max != nil && json.Unmarshal(raw, &n) == nil && n >= *s.Min && n <= *s.Max
	case "boolean":
		var b bool
		return json.Unmarshal(raw, &b) == nil
	case "text", "select":
		var v string
		return json.Unmarshal(raw, &v) == nil && textOnly(v, 192) && (s.Type == "text" || slices.Contains(s.Options, v))
	}
	return false
}

func (s Setting) valid() bool {
	if !slug.MatchString(s.Key) || !textOnly(s.Label, 96) || !s.Accepts(s.Default) {
		return false
	}
	if s.Type == "integer" {
		if *s.Min < -1000000 || *s.Max > 1000000 {
			return false
		}
	} else if s.Min != nil || s.Max != nil {
		return false
	}
	if s.Type != "select" {
		return s.Options == nil
	}
	if len(s.Options) < 2 || len(s.Options) > 12 {
		return false
	}
	for i, o := range s.Options {
		if !textOnly(o, 64) || slices.Contains(s.Options[:i], o) {
			return false
		}
	}
	return true
}

func validRefs[T any](keys []string, known map[string]T) bool {
	for i, k := range keys {
		if _, ok := known[k]; !ok || slices.Contains(keys[:i], k) {
			return false
		}
	}
	return true
}

func (m Manifest) validate() error {
	if err := validateWidgets(m.Widgets); err != nil {
		return err
	}
	if len(m.Settings) > 16 || len(m.Resources) > 4 || len(m.Pages) > 6 || len(m.Requires) > 8 || len(m.Guide) > 12 {
		return errors.New("最多声明 16 项设置、4 组资源、6 个页面、8 个依赖和 12 段说明")
	}
	if m.MinController != "" && !version.MatchString(m.MinController) {
		return errors.New("控制器最低版本须为三段数字")
	}
	deps := map[string]bool{}
	for _, d := range m.Requires {
		if !slug.MatchString(d.ID) || !slug.MatchString(d.Source) || d.ID == m.ID || deps[d.ID] ||
			(d.ID == BuiltinID) != (d.Source == BuiltinSource) || !version.MatchString(d.MinVersion) ||
			d.MaxVersion != "" && (!version.MatchString(d.MaxVersion) || Newer(d.MinVersion, d.MaxVersion)) {
			return errors.New("请检查依赖来源、插件标识和版本范围，不得重复或依赖自身")
		}
		deps[d.ID] = true
	}
	for _, line := range m.Guide {
		if !textOnly(line, 512) {
			return errors.New("每段说明只接受 512 字节以内的纯文本")
		}
	}
	settings := map[string]bool{}
	for _, s := range m.Settings {
		if settings[s.Key] || !s.valid() {
			return errors.New("设置标识重复，或字段类型、范围、选项、默认值无效")
		}
		settings[s.Key] = true
	}
	limits := map[string]int{}
	for _, r := range m.Resources {
		if !slug.MatchString(r.Key) || !textOnly(r.Label, 96) || limits[r.Key] != 0 || r.Limit < 1 || r.Limit > 32 {
			return errors.New("资源标识或名称无效，记录上限须为 1 至 32")
		}
		limits[r.Key] = r.Limit
	}
	seeded := map[string]bool{}
	for _, set := range m.Data {
		if seeded[set.Resource] || len(set.Records) == 0 || len(set.Records) > limits[set.Resource] {
			return errors.New("初始数据须对应已声明的资源，且不能重复、为空或超限")
		}
		seen := map[string]bool{}
		for _, r := range set.Records {
			if seen[r.Key] || !r.Valid() {
				return errors.New("初始记录须使用不重复的标识和 512 字节以内的纯文本")
			}
			seen[r.Key] = true
		}
		seeded[set.Resource] = true
	}
	assets := map[string]bool{}
	if len(m.Assets) > 12 {
		return errors.New("纯文本资产最多 12 项")
	}
	for _, a := range m.Assets {
		if !slug.MatchString(a.Key) || assets[a.Key] || !textOnly(a.Title, 96) || len(a.Text) > 2048 || strings.TrimSpace(a.Text) == "" {
			return errors.New("资产标识、标题或内容无效，正文最多 2048 字节")
		}
		for line := range strings.SplitSeq(a.Text, "\n") {
			if line != "" && !textOnly(line, 2048) {
				return errors.New("资产只允许纯文本，不可使用标签、控制字符或链接")
			}
		}
		assets[a.Key] = true
	}
	operations := map[string]bool{}
	for _, o := range m.Operations {
		operations[o.Action] = true
	}
	pages := map[string]bool{}
	for _, p := range m.Pages {
		if !slug.MatchString(p.Key) || pages[p.Key] || !textOnly(p.Title, 96) || len(p.Widgets)+len(p.Settings)+len(p.Resources)+len(p.Assets)+len(p.Operations) == 0 ||
			!validRefs(p.Assets, assets) || !validRefs(p.Operations, operations) ||
			validateWidgets(p.Widgets) != nil || !validRefs(p.Settings, settings) || !validRefs(p.Resources, limits) {
			return errors.New("请检查页面标识、标题、组件、操作、资产、设置或资源引用")
		}
		pages[p.Key] = true
	}
	points := map[string]bool{}
	for _, e := range m.Extensions {
		if !pages[e.Page] || points[e.Point] || !slices.Contains([]string{"store", "plans", "jobs", "events"}, e.Point) {
			return errors.New("扩展点只允许商店、参数方案、任务回执和事件，每个位置只能绑定一个已声明页面")
		}
		points[e.Point] = true
	}
	return nil
}

func (m Manifest) ValidateValues(values map[string]json.RawMessage) error {
	if len(values) != len(m.Settings) || len(values) == 0 {
		return errors.New("请一次提交全部已声明设置")
	}
	for _, s := range m.Settings {
		if !s.Accepts(values[s.Key]) {
			return fmt.Errorf("设置 %s 的类型或取值无效", s.Key)
		}
	}
	return nil
}
