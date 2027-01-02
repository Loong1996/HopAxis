package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/market/archive"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

const pluginSchema = `
CREATE TABLE IF NOT EXISTS plugin_sources(id TEXT PRIMARY KEY, body BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS plugin_installed(id TEXT PRIMARY KEY, body BLOB NOT NULL, enabled INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS plugin_jobs(
 id TEXT PRIMARY KEY,node TEXT NOT NULL,plugin TEXT NOT NULL,digest TEXT NOT NULL,
 status TEXT NOT NULL,created INTEGER NOT NULL,expires INTEGER NOT NULL,command BLOB NOT NULL,receipt BLOB);
CREATE UNIQUE INDEX IF NOT EXISTS plugin_pending ON plugin_jobs(node) WHERE status='pending';
CREATE TABLE IF NOT EXISTS plugin_plans(
 plugin TEXT REFERENCES plugin_installed(id) ON DELETE CASCADE,
 node TEXT REFERENCES nodes(id) ON DELETE CASCADE,body BLOB NOT NULL,PRIMARY KEY(plugin,node));
CREATE TRIGGER IF NOT EXISTS plugin_revoke AFTER DELETE ON nodes BEGIN
 UPDATE plugin_jobs SET status='revoked' WHERE node=OLD.id AND status='pending';
END;`

func init() {
	register(module{Settings: "catalogs", Schema: pluginSchema, Routes: (*Server).pluginRoutes})
}

func (s *Server) pluginRoutes(mux *http.ServeMux) {
	catalogs := configuredPluginCatalogs(s.db)
	s.pluginRemoteRoutes(mux, catalogs)
	s.pluginRuntimeRoutes(mux)
	s.adminRoute(mux, "GET /plugins", func(*http.Request) (any, error) { return s.pluginStore() })
	s.adminRoute(mux, "POST /plugins/sources", func(r *http.Request) (any, error) {
		var upload struct {
			plugins.Package
			Archive string `json:"archive"`
		}
		if err := pluginRequest(r, &upload, 256<<10); err != nil {
			return nil, err
		}
		p := upload.Package
		if upload.Archive != "" {
			raw, e := archive.Upload(p.Manifest, upload.Archive, "plugin.json", 32<<10)
			if e != nil {
				return nil, problem(422, e.Error())
			}
			p.Manifest = string(raw)
		}
		if catalogs.err != nil {
			return nil, problem(409, "请先修复签名来源配置，再导入离线清单")
		}
		if catalogs.byID[p.Source] != nil {
			return nil, problem(409, "该来源已配置公钥，请导入签名包或刷新签名目录")
		}
		return nil, s.importPlugin(p)
	})
	s.adminRoute(mux, "POST /plugins/manage", func(r *http.Request) (any, error) {
		var req pluginChange
		if err := runtimeRequest(r, &req); err != nil {
			return nil, err
		}
		if req.Purge || req.Operation == "purge" || req.Operation == "clear" || req.Operation == "remove" {
			if err := s.requireRecent(r); err != nil {
				return nil, err
			}
		}
		return nil, s.changePlugin(req)
	})
	s.adminRoute(mux, "GET /plugins/bbr/{task}", func(r *http.Request) (any, error) {
		return s.bbrTaskState(r.PathValue("task"))
	})
	s.adminRoute(mux, "POST /plugins/prepare", func(r *http.Request) (any, error) {
		var req bbrRequest
		if err := runtimeRequest(r, &req); err != nil {
			return nil, err
		}
		return s.prepareBBR(req, pluginSession(r))
	})
	s.adminRoute(mux, "POST /plugins/actions", func(r *http.Request) (any, error) {
		var req pluginAction
		if err := runtimeRequest(r, &req); err != nil {
			return nil, err
		}
		req.session = pluginSession(r)
		return s.queuePlugin(req)
	})
}

type pluginItem struct {
	plugins.Manifest
	Source      string             `json:"source"`
	SHA256      string             `json:"sha256"`
	Installed   *pluginItem        `json:"installed,omitempty"`
	Enabled     bool               `json:"enabled"`
	Blocked     string             `json:"blocked,omitempty"`
	Sidebar     []string           `json:"sidebar,omitempty"`
	DataSummary *pluginDataSummary `json:"data_summary,omitempty"`
}

func pluginEntry(p plugins.Package) (pluginItem, error) {
	m, err := p.Verify()
	if err != nil {
		return pluginItem{}, problem(422, err.Error())
	}
	return pluginItem{Manifest: m, Source: p.Source, SHA256: p.SHA256}, nil
}

func pluginSource(tx *sql.Tx, id string) (plugins.Package, error) {
	if id == plugins.BuiltinID {
		return plugins.Builtin(), nil
	}
	return read[plugins.Package](tx, "SELECT body FROM plugin_sources WHERE id=?", id)
}

func installedPlugin(tx *sql.Tx, id string) (pluginItem, error) {
	var raw []byte
	var enabled bool
	if err := tx.QueryRow("SELECT body,enabled FROM plugin_installed WHERE id=?", id).Scan(&raw, &enabled); err != nil {
		return pluginItem{}, err
	}
	var p plugins.Package
	if err := json.Unmarshal(raw, &p); err != nil {
		return pluginItem{}, err
	}
	item, err := pluginEntry(p)
	if err != nil {
		return pluginItem{}, err
	}
	if item.ID != id {
		return pluginItem{}, problem(409, "插件标识与安装记录不符")
	}
	item.Enabled = enabled
	return item, nil
}

func (s *Server) importPlugin(p plugins.Package) error {
	item, err := pluginEntry(p)
	if err != nil {
		return err
	}
	if item.Source == plugins.BuiltinSource {
		return problem(409, "内置来源不可导入")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		state, err := loadRemotePlugins(tx)
		if err != nil {
			return err
		}
		_, signed := state.Packages[item.ID]
		if _, known := state.Heads[item.Source]; signed || known {
			return problem(409, "该插件或来源已绑定签名目录，请导入签名包或刷新目录")
		}
		change, err := checkPluginSource(tx, p, item, false)
		if err != nil {
			return err
		}
		if change == "add" {
			if err = checkPluginCapacity(tx, 1); err != nil {
				return err
			}
		}
		return savePluginSource(tx, p, item)
	})
}

// Check against the current store without writing. Signed catalogs may
// repeat unchanged items, including the first signed copy of a local file.
func checkPluginSource(tx *sql.Tx, p plugins.Package, item pluginItem, signed bool) (string, error) {
	if p.Source == plugins.LocalSource && !plugins.LocalPackage(p) {
		return "", problem(409, "随附应用来源只接受与控制器内置原文和摘要完全一致的清单")
	}
	prior, e := pluginSource(tx, item.ID)
	switch {
	case e == nil:
		if signed && prior == p {
			return "unchanged", nil
		}
		old, e := pluginEntry(prior)
		if e != nil {
			return "", e
		}
		if old.ID != item.ID || old.Source != item.Source || !plugins.Newer(item.Version, old.Version) {
			return "", problem(409, "插件 "+item.ID+" 只可从原来源导入更高版本")
		}
		return "update", nil
	case errors.Is(e, sql.ErrNoRows):
		return "add", checkRemovedPlugin(tx, item)
	default:
		return "", e
	}
}

func checkPluginCapacity(tx *sql.Tx, added int) error {
	if added == 0 {
		return nil
	}
	var count int
	if err := tx.QueryRow("SELECT count(*) FROM plugin_sources").Scan(&count); err != nil {
		return err
	}
	if count+added > 100 {
		return problem(409, "最多保留 100 个外部插件，请先移除不用的来源")
	}
	return nil
}

func savePluginSource(tx *sql.Tx, p plugins.Package, item pluginItem) error {
	raw, e := json.Marshal(p)
	if e != nil {
		return e
	}
	if _, e = tx.Exec("INSERT INTO plugin_sources(id,body) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body", item.ID, raw); e != nil {
		return e
	}
	return audit(tx, "admin", "plugin_import", item.reference())
}

func (p pluginItem) reference() string {
	return p.Source + "/" + p.ID + "@" + p.Version + " " + p.SHA256
}

type pluginChange struct {
	ID        string `json:"id"`
	Source    string `json:"source,omitempty"`
	SHA256    string `json:"sha256"`
	Operation string `json:"operation"`
	Node      string `json:"node,omitempty"`
	Purge     bool   `json:"purge,omitempty"`
	Revision  string `json:"revision,omitempty"`
}

func (s *Server) changePlugin(req pluginChange) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		op := req.Operation
		if (op == "clear") != (req.Node != "") {
			return problem(422, "清除方案须单独指定节点")
		}
		current, e := installedPlugin(tx, req.ID)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		installed := e == nil
		item := current
		var source plugins.Package
		if slices.Contains([]string{"install", "upgrade", "remove", "purge"}, op) {
			source, e = pluginSource(tx, req.ID)
			if e != nil {
				return e
			}
			item, e = pluginEntry(source)
			if e != nil {
				return e
			}
		} else if !installed {
			return problem(409, "插件尚未安装")
		}
		if req.SHA256 != item.SHA256 || item.ID != req.ID || req.Source != "" && req.Source != item.Source {
			return problem(409, "清单已变化，请刷新并重新核对")
		}
		note, err := s.applyPluginLifecycle(tx, req, item, installed)
		if err != nil {
			return err
		}
		switch op {
		case "install", "upgrade":
			if installed != (op == "upgrade") || installed && (item.Source != current.Source || !plugins.Newer(item.Version, current.Version)) {
				return problem(409, "请核对当前安装状态和待升级版本")
			}
			if item.Source != plugins.BuiltinSource {
				state, err := loadRemotePlugins(tx)
				if err != nil {
					return err
				}
				if mark, signed := state.Packages[item.ID]; signed {
					if !mark.matches(item) {
						return problem(409, "商店清单与已验签的来源或版本不符，请刷新签名目录")
					}
					if state.Installed == nil {
						state.Installed = map[string]remoteVersion{}
					}
					state.Installed[item.ID] = mark
					if err = persist.Save(tx, remotePluginsKey, state); err != nil {
						return err
					}
				}
			}
			raw, err := json.Marshal(source)
			if err != nil {
				return err
			}
			if installed {
				// Upgrade starts with no plans from the previous manifest.
				if _, err = tx.Exec("DELETE FROM plugin_installed WHERE id=?", item.ID); err != nil {
					return err
				}
			}
			_, e = tx.Exec("INSERT INTO plugin_installed(id,body,enabled) VALUES(?,?,?)", item.ID, raw, !installed || current.Enabled)
		case "enable", "disable":
			if current.Enabled == (op == "enable") {
				return problem(409, "插件状态已经变化，请刷新")
			}
			_, e = tx.Exec("UPDATE plugin_installed SET enabled=? WHERE id=?", op == "enable", item.ID)
		case "uninstall":
			_, e = tx.Exec("DELETE FROM plugin_installed WHERE id=?", item.ID)
		case "purge":
			// Data-only cleanup was performed by applyPluginLifecycle.
		case "remove":
			if installed || item.Source == plugins.BuiltinSource {
				return problem(409, "仅能移除未安装的外部清单")
			}
			_, e = tx.Exec("DELETE FROM plugin_sources WHERE id=?", item.ID)
		case "clear":
			result, err := tx.Exec("DELETE FROM plugin_plans WHERE plugin=? AND node=?", item.ID, req.Node)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return problem(404, "未找到对应节点的参数方案")
			}
		default:
			return problem(422, "不支持此插件操作")
		}
		if e != nil {
			return e
		}
		if op == "disable" || op == "uninstall" || op == "upgrade" || op == "clear" {
			if item.ID == plugins.BuiltinID {
				if e = clearBBRChecks(tx, req.Node); e != nil {
					return e
				}
			}
			if _, e = tx.Exec("UPDATE plugin_jobs SET status='cancelled' WHERE plugin=? AND status='pending' AND (?='' OR node=?)", item.ID, req.Node, req.Node); e != nil {
				return e
			}
		}
		if op == "install" || op == "upgrade" || op == "uninstall" || op == "disable" || op == "enable" {
			if err := resetPluginTrust(tx, item); err != nil {
				return err
			}
		}
		object := item.reference() + note
		if req.Node != "" {
			object += " " + req.Node
		}
		return audit(tx, "admin", "plugin_"+op, object)
	})
}
