package control

import (
	"database/sql"
	"errors"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

// Build from installation snapshots, never from uninstalled catalog updates.
type pluginIndex map[string]pluginItem

func pluginInventory(tx *sql.Tx) ([]pluginItem, pluginIndex, error) {
	sources, err := list[plugins.Package](tx, "SELECT body FROM plugin_sources ORDER BY id")
	if err != nil {
		return nil, nil, err
	}
	var items []pluginItem
	index := pluginIndex{}
	for _, pkg := range append([]plugins.Package{plugins.Builtin()}, sources...) {
		item, e := pluginEntry(pkg)
		if e != nil {
			return nil, nil, e
		}
		current, e := installedPlugin(tx, item.ID)
		if e == nil {
			item.Installed = &current
			item.Enabled = current.Enabled
			index[item.ID] = current
		} else if !errors.Is(e, sql.ErrNoRows) {
			return nil, nil, e
		}
		items = append(items, item)
	}
	return items, index, nil
}

func (index pluginIndex) check(p pluginItem, build string) string {
	visiting, done := map[string]bool{}, map[string]bool{}
	var visit func(pluginItem) string
	visit = func(item pluginItem) string {
		if visiting[item.ID] {
			return "存在循环依赖：" + item.ID
		}
		if done[item.ID] {
			return ""
		}
		if !item.SupportsController(build) {
			return item.ID + " 要求控制器版本至少为 " + item.MinController
		}
		visiting[item.ID] = true
		for _, req := range item.Requires {
			dep, ok := index[req.ID]
			if !ok || !dep.Enabled || !req.Accepts(dep.Source, dep.Version) {
				versions := " ≥ " + req.MinVersion
				if req.MaxVersion != "" {
					versions += " 且 ≤ " + req.MaxVersion
				}
				return "请先安装并启用 " + req.Source + "/" + req.ID + versions
			}
			if msg := visit(dep); msg != "" {
				return msg
			}
		}
		delete(visiting, item.ID)
		done[item.ID] = true
		return ""
	}
	return visit(p)
}

// Keep disabled installations upgradeable and prevent an active chain from
// being broken by a change to one of its dependencies.
func (index pluginIndex) reverse(p pluginItem, op string) string {
	for _, other := range index {
		for _, d := range other.Requires {
			if d.ID != p.ID {
				continue
			}
			if op == "disable" && other.Enabled {
				return "请先停用依赖此插件的 " + other.ID
			}
			if op == "uninstall" {
				return "请先卸载依赖此插件的 " + other.ID
			}
			if op == "upgrade" && !d.Accepts(p.Source, p.Version) {
				return "升级后不满足 " + other.ID + " 的版本依赖"
			}
		}
	}
	return ""
}

func (s *Server) checkPluginRuntime(tx *sql.Tx, p pluginItem) error {
	var index pluginIndex
	if len(p.Requires) > 0 {
		_, installed, err := pluginInventory(tx)
		if err != nil {
			return err
		}
		index = installed
	}
	if e := p.checkSelection(tx); e != nil {
		return e
	}
	if msg := index.check(p, s.options.Version); msg != "" {
		return problem(409, msg)
	}
	return nil
}

func (s *Server) describePlugins(tx *sql.Tx) ([]pluginItem, error) {
	items, index, err := pluginInventory(tx)
	if err != nil {
		return nil, err
	}
	sidebar, e := loadSidebar(tx)
	if e != nil {
		return nil, e
	}
	signed, e := loadRemotePlugins(tx)
	if e != nil {
		return nil, e
	}
	cfg := configuredPluginCatalogs(tx)
	blocked := func(p pluginItem) string {
		if p.Source != plugins.BuiltinSource && p.Source != plugins.LocalSource {
			if e := p.selected(cfg, signed); e != nil {
				return e.Error()
			}
		}
		return index.check(p, s.options.Version)
	}
	for i := range items {
		p := &items[i]
		d, err := p.loadRuntime(tx)
		if err != nil {
			return nil, err
		}
		p.DataSummary = d.summary()
		if p.Installed != nil {
			p.Installed.Blocked = blocked(*p.Installed)
			if p.Enabled && p.Installed.Blocked == "" {
				p.Installed.Sidebar = sidebar.selected(*p.Installed)
			}
		}
		p.Blocked = blocked(*p)
		if p.Blocked == "" && p.Installed != nil {
			p.Blocked = index.reverse(*p, "upgrade")
		}
		if p.Blocked == "" {
			_, p.Blocked = p.migrate(d)
		}
	}
	return items, nil
}

// Apply dependency checks, migration, retention and pinning in the same
// transaction as installation changes and audit. Return the audit suffix.
func (s *Server) applyPluginLifecycle(tx *sql.Tx, req pluginChange, p pluginItem, installed bool) (string, error) {
	op := req.Operation
	if req.Source == "" && p.extended() {
		return "", problem(409, "请提供与插件绑定的来源")
	}
	if req.Purge && op != "uninstall" || req.Revision != "" && !req.Purge && op != "purge" {
		return "", problem(422, "仅卸载或单独清理时可指定清理参数")
	}
	if op == "clear" {
		return "", nil
	}
	if op == "install" || op == "upgrade" || op == "enable" || op == "disable" || op == "uninstall" {
		_, index, e := pluginInventory(tx)
		if e != nil {
			return "", e
		}
		if msg := index.reverse(p, op); msg != "" {
			return "", problem(409, msg)
		}
		if op == "install" || op == "upgrade" || op == "enable" {
			if e := p.checkSelection(tx); e != nil {
				return "", e
			}
			if msg := index.check(p, s.options.Version); msg != "" {
				return "", problem(409, msg)
			}
		}
	}
	d, e := p.loadRuntime(tx)
	if e != nil {
		return "", e
	}
	switch op {
	case "install", "upgrade":
		next, msg := p.migrate(d)
		if msg != "" {
			return "", problem(409, msg)
		}
		if p.hasData() {
			if e := next.save(tx, p); e != nil {
				return "", e
			}
			if d.Revision != "" {
				return " 保留设置和资源", nil
			}
			return " 初始化设置和资源", nil
		}
	case "uninstall", "purge":
		if op == "uninstall" && !req.Purge {
			if d.Revision != "" {
				return " 保留设置和资源", nil
			}
			return "", nil
		}
		if op == "purge" && installed || req.Source == "" || d.Revision == "" || req.Revision != d.Revision {
			return "", problem(409, "请核对安装状态、来源和待清理数据的修订号")
		}
		// Persist only an empty object. The source/version pin is independent.
		return " 清理设置和资源 v" + d.Version, persist.Save(tx, p.runtimeKey(), struct{}{})
	case "remove":
		if d.Revision != "" {
			return "", problem(409, "请先清理保留的插件数据")
		}
		return "", persist.Save(tx, pluginPinKey(p.ID), remoteVersion{Source: p.Source, Version: p.Version, SHA256: p.SHA256})
	}
	return "", nil
}

func pluginPinKey(id string) string { return "plugin.removed.v1/" + id }

func checkRemovedPlugin(tx *sql.Tx, p pluginItem) error {
	var mark remoteVersion
	if err := persist.Load(tx, pluginPinKey(p.ID), &mark); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	if mark.Source != p.Source || !mark.matches(p) && !plugins.Newer(p.Version, mark.Version) {
		return problem(409, "移除过的插件只可恢复原来源的相同内容或更高版本")
	}
	return nil
}
