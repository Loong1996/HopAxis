package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

// Private runtime data never enters a node command or the store listing.
// Use one bounded KV per source and plugin. A fresh revision invalidates
// stale editors, including after reinstalling the exact same release.
type pluginRuntime struct {
	Revision string                      `json:"revision"`
	Version  string                      `json:"version"`
	Values   map[string]json.RawMessage  `json:"values"`
	Types    map[string]string           `json:"types"`
	Records  map[string][]plugins.Record `json:"records"`
}

type pluginDataSummary struct {
	Revision string `json:"revision"`
	Version  string `json:"version"`
	Settings int    `json:"settings"`
	Records  int    `json:"records"`
}

func (d pluginRuntime) summary() *pluginDataSummary {
	if d.Revision == "" {
		return nil
	}
	out := &pluginDataSummary{Revision: d.Revision, Version: d.Version, Settings: len(d.Values)}
	for _, rows := range d.Records {
		out.Records += len(rows)
	}
	return out
}

func (p pluginItem) runtimeKey() string { return "plugin.runtime.v1/" + p.Source + "/" + p.ID }
func (p pluginItem) hasData() bool      { return len(p.Settings)+len(p.Resources) > 0 }
func (p pluginItem) extended() bool {
	return p.hasData() || len(p.Assets) > 0 || len(p.Operations) != 0 || len(p.Pages)+len(p.Guide)+len(p.Requires) > 0 || p.MinController != ""
}

func (p pluginItem) loadRuntime(tx *sql.Tx) (pluginRuntime, error) {
	var d pluginRuntime
	err := persist.Load(tx, p.runtimeKey(), &d)
	if errors.Is(err, sql.ErrNoRows) {
		return d, nil
	}
	return d, err
}

func (d *pluginRuntime) save(tx *sql.Tx, p pluginItem) error {
	d.Revision = identity.Random()
	return persist.Save(tx, p.runtimeKey(), d)
}

// Compute a candidate copy without changing existing values. Only seed new
// collections. In particular, an intentionally emptied list stays empty.
func (p pluginItem) migrate(old pluginRuntime) (pluginRuntime, string) {
	next := pluginRuntime{Version: p.Version, Values: map[string]json.RawMessage{}, Types: map[string]string{}, Records: map[string][]plugins.Record{}}
	for _, s := range p.Settings {
		v, ok := old.Values[s.Key]
		if !ok {
			v = s.Default
		} else if old.Types[s.Key] != s.Type || !s.Accepts(v) {
			return next, "新版本与已保存的设置不兼容：" + s.Key
		}
		next.Values[s.Key], next.Types[s.Key] = v, s.Type
	}
	for k := range old.Values {
		if _, ok := next.Values[k]; !ok {
			return next, "新版本移除了已保存的设置：" + k
		}
	}
	for _, res := range p.Resources {
		rows, ok := old.Records[res.Key]
		if !ok {
			rows = []plugins.Record{}
			for _, data := range p.Data {
				if data.Resource == res.Key {
					rows = data.Records
				}
			}
		}
		if len(rows) > res.Limit {
			return next, "已保存的记录超过新版本上限：" + res.Key
		}
		next.Records[res.Key] = rows
	}
	for k := range old.Records {
		if _, ok := next.Records[k]; !ok {
			return next, "新版本移除了已保存的资源：" + k
		}
	}
	return next, ""
}

type pluginTarget struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	SHA256 string `json:"sha256"`
}

type pluginSettingsRequest struct {
	pluginTarget
	Revision string                     `json:"revision"`
	Values   map[string]json.RawMessage `json:"values"`
}

type pluginResourceRequest struct {
	pluginTarget
	Revision  string  `json:"revision"`
	Resource  string  `json:"resource"`
	Operation string  `json:"operation"`
	Key       string  `json:"key"`
	Value     *string `json:"value,omitempty"`
}

func (r pluginResourceRequest) apply(p pluginItem, d *pluginRuntime) error {
	i := slices.IndexFunc(p.Resources, func(resource plugins.Resource) bool { return resource.Key == r.Resource })
	if i < 0 {
		return problem(422, "未声明此数据资源")
	}
	rows := d.Records[r.Resource]
	idx := slices.IndexFunc(rows, func(row plugins.Record) bool { return row.Key == r.Key })
	row := plugins.Record{Key: r.Key}
	if r.Operation != "delete" {
		if r.Value != nil {
			row.Value = *r.Value
		}
		if !row.Valid() {
			return problem(422, "记录须使用有效标识和 512 字节以内的纯文本")
		}
	}
	switch r.Operation {
	case "create":
		if idx >= 0 || len(rows) >= p.Resources[i].Limit {
			return problem(409, "记录已存在或资源已满")
		}
		rows = append(rows, row)
	case "update", "delete":
		if idx < 0 {
			return problem(404, "记录不存在")
		}
		if r.Operation == "delete" {
			if r.Value != nil {
				return problem(422, "删除记录不能附带内容")
			}
			rows = slices.Delete(rows, idx, idx+1)
		} else {
			rows[idx] = row
		}
	default:
		return problem(422, "不支持此资源操作")
	}
	d.Records[r.Resource] = rows
	return nil
}

func runtimeRequest(r *http.Request, dst any) error {
	return pluginRequest(r, dst, 16<<10)
}
func pluginRequest(r *http.Request, dst any, maxSize int) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, int64(maxSize+1)))
	if err != nil || r.URL.RawQuery != "" || len(b) > maxSize || !plugins.DecodeStrict(b, dst) {
		return problem(400, fmt.Sprintf("请求须为 %d KiB 以内的单个 JSON 对象，字段不能重复或扩展", maxSize>>10))
	}
	return nil
}

func (s *Server) pluginRuntimeRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "POST /plugins/runtime", func(r *http.Request) (any, error) {
		var req pluginTarget
		if err := runtimeRequest(r, &req); err != nil {
			return nil, err
		}
		return s.accessPluginData(req, "", "", nil)
	})
	s.adminRoute(mux, "POST /plugins/settings", func(r *http.Request) (any, error) {
		var req pluginSettingsRequest
		if err := runtimeRequest(r, &req); err != nil {
			return nil, err
		}
		return s.accessPluginData(req.pluginTarget, req.Revision, "settings", func(p pluginItem, d *pluginRuntime) error {
			if err := p.ValidateValues(req.Values); err != nil {
				return problem(422, err.Error())
			}
			d.Values = req.Values
			return nil
		})
	})
	s.adminRoute(mux, "POST /plugins/resources", func(r *http.Request) (any, error) {
		var req pluginResourceRequest
		if err := runtimeRequest(r, &req); err != nil {
			return nil, err
		}
		return s.accessPluginData(req.pluginTarget, req.Revision, "resource_"+req.Operation, req.apply)
	})
}

func (s *Server) accessPluginData(t pluginTarget, revision, action string, apply func(pluginItem, *pluginRuntime) error) (pluginRuntime, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var data pluginRuntime
	err := s.db.Update(func(tx *sql.Tx) error {
		p, e := installedPlugin(tx, t.ID)
		if e != nil {
			return e
		}
		if !p.Enabled || p.Source != t.Source || p.SHA256 != t.SHA256 {
			return problem(409, "请核对已启用插件的来源、标识和安装摘要")
		}
		if err := s.checkPluginRuntime(tx, p); err != nil {
			return err
		}
		if data, e = p.loadRuntime(tx); e != nil {
			return e
		}
		if p.hasData() && (data.Revision == "" || data.Version != p.Version) {
			return problem(409, "插件数据与安装版本不符")
		}
		if apply == nil {
			return nil
		}
		if revision == "" || data.Revision != revision {
			return problem(409, "插件数据已变化，请重新打开后再提交")
		}
		if err := apply(p, &data); err != nil {
			return err
		}
		if err := data.save(tx, p); err != nil {
			return err
		}
		return audit(tx, "admin", "plugin_"+action, p.reference()+fmt.Sprintf(" 设置 %d 项，记录 %d 条", len(data.Values), data.summary().Records))
	})
	if err != nil {
		return pluginRuntime{}, err
	}
	return data, nil
}
