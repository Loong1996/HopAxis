package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Web configuration is scoped to a controller instance. No process-wide
// environment writes, arbitrary file reads, shell execution or writable
// environment names cross this API. Module registrations declare the exact
// inputs that their own parsers accept.
const consoleSettingsKey = "console/settings-v1"

type settingRow map[string]string
type settingField struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Type     string   `json:"type,omitempty"`
	Help     string   `json:"help,omitempty"`
	Options  []string `json:"options,omitempty"`
	Required bool     `json:"required,omitempty"`
}

func field(key, label, kind, help string) settingField {
	k, required := strings.CutSuffix(kind, "!")
	f := settingField{Key: key, Label: label, Type: k, Help: help, Required: required}
	if strings.HasPrefix(k, "select:") {
		f.Type = "select"
		f.Options = strings.Split(strings.TrimPrefix(k, "select:"), "|")
	}
	return f
}
func (f settingField) private() bool {
	return f.Type == "secret" || f.Type == "key" || f.Type == "private-file"
}

type settingsSpec struct {
	ID     string         `json:"id"`
	Group  string         `json:"group"`
	Name   string         `json:"name"`
	Info   string         `json:"info"`
	Fields []settingField `json:"fields"`
	Limit  int            `json:"limit"`
	// A saved secret may never silently move to a new account or destination.
	SecretBinding []string `json:"secret_binding,omitempty"`
	Local         []string `json:"-"`
	lock          func(*Server) *sync.Mutex
	activate      func(*Server, settingValue)
	source        func(*Server) bool
	parse         func([]settingRow) (any, error)
	check         func(*Server, *sql.Tx, []settingRow, []settingRow) error
}
type storedSection struct {
	Revision int64        `json:"revision"`
	Rows     []settingRow `json:"rows,omitempty"`
}
type settingsBook struct {
	Revision int64             `json:"revision"`
	Sections map[string]string `json:"sections"`
}
type settingValue struct {
	storedSection
	parsed any
}
type settingValues struct {
	revision int64
	groups   map[string]settingValue
}
type controllerSettings struct {
	values atomic.Pointer[settingValues]
	gate   sync.RWMutex
}

var settingsRegistry = map[string]settingsSpec{}

func registerSettings(def settingsSpec) {
	if def.ID == "" || def.Name == "" || def.parse == nil || len(def.Fields) == 0 || settingsRegistry[def.ID].ID != "" {
		panic("invalid settings group: " + def.ID)
	}
	if def.Limit == 0 {
		def.Limit = 1
	}
	used := map[string]bool{}
	for _, f := range def.Fields {
		if f.Key == "" || used[f.Key] || f.Label == "" {
			panic("invalid settings field: " + def.ID)
		}
		used[f.Key] = true
	}
	settingsRegistry[def.ID] = def
}
func (s *Server) setting(id string) settingValue {
	if snap := s.console.values.Load(); snap != nil {
		return snap.groups[id]
	}
	return settingValue{}
}
func (s *Server) settingText(id, key string) string {
	if rows := s.setting(id).Rows; len(rows) > 0 {
		return rows[0][key]
	}
	return ""
}
func (s *Server) loadConsoleSettings() error {
	book := settingsBook{}
	if err := tgLoad(s.db, consoleSettingsKey, &book); err != nil {
		return err
	}
	loaded := &settingValues{revision: book.Revision, groups: map[string]settingValue{}}
	for id, blob := range book.Sections {
		def, known := settingsRegistry[id]
		if !known {
			continue
		}
		raw, err := identity.OpenMaterial(s.auth.Root.Key, consoleSettingsKey+"/"+id, blob)
		var item settingValue
		if err != nil || json.Unmarshal([]byte(raw), &item.storedSection) != nil || item.Revision < 1 || item.Revision > book.Revision || len(item.Rows) > def.Limit {
			return errors.New("无法读取已保存的功能配置，请核对控制器身份与备份")
		}
		if len(item.Rows) > 0 {
			item.parsed, err = def.parse(item.Rows)
			if err != nil {
				return errors.New("请检查已保存的" + def.Name + "设置")
			}
		}
		loaded.groups[id] = item
	}
	s.console.values.Store(loaded)
	return nil
}

type settingInfo struct {
	settingsSpec
	Revision    int64 `json:"revision"`
	Configured  int   `json:"configured"`
	LocalSource bool  `json:"local"`
}
type settingForm struct {
	settingInfo
	Rows []settingRow      `json:"rows"`
	Kept []map[string]bool `json:"kept"`
}

func (s *Server) settingInfo(def settingsSpec, v settingValue) settingInfo {
	local := def.source != nil && def.source(s)
	for _, k := range def.Local {
		local = local || os.Getenv("HOPAXIS_"+k) != ""
	}
	return settingInfo{def, v.Revision, len(v.Rows), local}
}
func (s *Server) settingForm(def settingsSpec, item settingValue) settingForm {
	out := settingForm{settingInfo: s.settingInfo(def, item), Rows: []settingRow{}, Kept: []map[string]bool{}}
	for _, row := range item.Rows {
		public := settingRow{}
		kept := map[string]bool{}
		for _, f := range def.Fields {
			if f.private() {
				if row[f.Key] != "" {
					kept[f.Key] = true
				}
				continue
			}
			public[f.Key] = row[f.Key]
		}
		out.Rows = append(out.Rows, public)
		out.Kept = append(out.Kept, kept)
	}
	return out
}

type settingsPatch struct {
	lifecycleApproval
	Revision *int64 `json:"revision"`
	Reset    bool   `json:"reset"`
	Rows     []struct {
		// Previous is one-based. Zero identifies a new row.
		Previous int        `json:"previous"`
		Values   settingRow `json:"values"`
		Keep     []string   `json:"keep"`
	} `json:"rows"`
}

func (c settingsPatch) merge(def settingsSpec, old settingValue) ([]settingRow, error) {
	if c.Revision == nil || *c.Revision != old.Revision {
		return nil, problem(409, "设置已更新，请重新打开后核对")
	}
	if c.Reset {
		if len(c.Rows) != 0 || len(old.Rows) == 0 {
			return nil, problem(422, "请核对要移除的配置")
		}
		return nil, nil
	}
	if len(c.Rows) < 1 || len(c.Rows) > def.Limit {
		return nil, problem(422, "请核对配置数量")
	}
	fields := make(map[string]settingField)
	for _, f := range def.Fields {
		fields[f.Key] = f
	}
	out := make([]settingRow, 0, len(c.Rows))
	used := map[int]bool{}
	for _, p := range c.Rows {
		if p.Previous < 0 || p.Previous > len(old.Rows) || p.Previous != 0 && used[p.Previous] {
			return nil, problem(422, "原配置无效或重复")
		}
		used[p.Previous] = true
		row := settingRow{}
		for k, v := range p.Values {
			f, ok := fields[k]
			if !ok || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
				return nil, problem(422, "存在未知或无效的字段")
			}
			limit := 2048
			switch f.Type {
			case "textarea", "key":
				limit = 64 << 10
			case "file", "private-file":
				limit = 2 << 20
			case "check":
				if v != "" && v != "1" {
					return nil, problem(422, "开关值无效")
				}
			case "select":
				if v != "" && !slices.Contains(f.Options, v) {
					return nil, problem(422, "选项不可用")
				}
			}
			if len(v) > limit {
				return nil, problem(422, f.Label+"超出允许的长度")
			}
			if !f.private() {
				v = strings.TrimSpace(v)
			}
			if v != "" {
				row[k] = v
			}
		}
		for _, key := range p.Keep {
			if p.Previous == 0 || !fields[key].private() || row[key] != "" {
				return nil, problem(422, "请核对要保留的凭据")
			}
			before := old.Rows[p.Previous-1]
			if before[key] == "" {
				return nil, problem(422, "原凭据不存在")
			}
			row[key] = before[key]
		}
		if len(p.Keep) > 0 {
			before := old.Rows[p.Previous-1]
			for _, bind := range def.SecretBinding {
				if row[bind] != before[bind] {
					return nil, problem(422, "目标或身份已更改，请重新输入凭据")
				}
			}
		}
		for _, f := range def.Fields {
			if f.Required && row[f.Key] == "" {
				return nil, problem(422, "请填写"+f.Label)
			}
		}
		out = append(out, row)
	}
	return out, nil
}
func (s *Server) changeConsoleSettings(r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅主管理员可修改功能设置")
	}
	def, ok := settingsRegistry[r.PathValue("id")]
	if !ok {
		return nil, problem(404, "未找到该设置")
	}
	var cmd settingsPatch
	if err := decode(r, &cmd); err != nil {
		return nil, err
	}
	var changed *settingValues
	s.console.gate.Lock()
	defer s.console.gate.Unlock()
	var guard *sync.Mutex
	defer func() {
		if guard != nil {
			guard.Unlock()
		}
	}()
	old := s.setting(def.ID)
	rows, e := cmd.merge(def, old)
	if e != nil {
		return nil, e
	}
	value := settingValue{storedSection: storedSection{Rows: rows}}
	if len(rows) > 0 {
		if value.parsed, e = def.parse(rows); e != nil {
			return nil, e
		}
	}
	e = s.approveOperation(r, def.ID != "panel-access" && def.ID != "bot-portal", cmd.lifecycleApproval, func(tx *sql.Tx) error {
		// Do not wait on a worker while holding the settings transaction.
		if def.lock != nil {
			mu := def.lock(s)
			if !mu.TryLock() {
				return problem(409, "有相关操作正在进行，请等待完成后再保存")
			}
			guard = mu
		}
		active := s.console.values.Load()
		book := settingsBook{Sections: map[string]string{}}
		if err := tgLoad(tx, consoleSettingsKey, &book); err != nil {
			return err
		}
		if active == nil || active.revision != book.Revision {
			return problem(409, "设置已经变化，请重新载入")
		}
		if def.check != nil {
			if err := def.check(s, tx, old.Rows, rows); err != nil {
				return err
			}
		}
		book.Revision++
		value.Revision = book.Revision
		raw, err := json.Marshal(value.storedSection)
		if err != nil || len(raw) > 3<<20 {
			return problem(422, "设置数据过大")
		}
		blob, err := identity.SealMaterial(s.auth.Root.Key, consoleSettingsKey+"/"+def.ID, string(raw))
		if err != nil {
			return err
		}
		book.Sections[def.ID] = blob
		if err = persist.Save(tx, consoleSettingsKey, book); err != nil {
			return err
		}
		action := "settings.save"
		if cmd.Reset {
			action = "settings.reset"
		}
		if err = audit(tx, "admin", action, def.ID); err != nil {
			return err
		}
		changed = &settingValues{revision: book.Revision, groups: maps.Clone(active.groups)}
		changed.groups[def.ID] = value
		return nil
	}, func() {
		s.console.values.Store(changed)
		if def.activate != nil {
			def.activate(s, value)
		}
	})
	if e != nil {
		return nil, e
	}
	return s.settingForm(def, value), nil
}
func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /console-settings", func(r *http.Request) (any, error) {
			if !s.primaryAdmin(r) {
				return nil, problem(403, "仅主管理员可查看功能设置")
			}
			items := []settingInfo{}
			for _, id := range slices.Sorted(maps.Keys(settingsRegistry)) {
				items = append(items, s.settingInfo(settingsRegistry[id], s.setting(id)))
			}
			return map[string]any{"items": items}, nil
		})
		s.adminRoute(m, "GET /console-settings/{id}", func(r *http.Request) (any, error) {
			if !s.primaryAdmin(r) {
				return nil, problem(403, "仅主管理员可查看功能设置")
			}
			def, ok := settingsRegistry[r.PathValue("id")]
			if !ok {
				return nil, problem(404, "未找到该设置")
			}
			return s.settingForm(def, s.setting(def.ID)), nil
		})
		s.adminRoute(m, "POST /console-settings/{id}", s.changeConsoleSettings)
	}})
}
