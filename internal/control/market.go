package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/market"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const marketKey = "market/v1"

type marketHead struct {
	Revision int64
	Digest   string
	Bundle   string
}
type marketPin struct {
	Source, Version, SHA256 string
	Palette                 int
}
type marketModule struct {
	Package market.Package `json:"package"`
	Status  string         `json:"status"`
}
type marketState struct {
	Selected map[string]string
	Revision int64
	Heads    map[string]marketHead
	Pins     map[string]marketPin
	Modules  map[string]marketModule
}

func loadMarket(db persist.DB) (marketState, error) {
	var v marketState
	err := persist.Load(db, marketKey, &v)
	if errors.Is(err, sql.ErrNoRows) {
		return marketState{Revision: 1, Heads: map[string]marketHead{}, Pins: map[string]marketPin{}, Modules: map[string]marketModule{}}, nil
	}
	if err == nil && (v.Heads == nil || v.Pins == nil || v.Modules == nil || v.Revision < 1) {
		err = errors.New("扩展目录库存损坏")
	}
	return v, err
}
func (v *marketState) save(tx *sql.Tx, action, object string) error {
	v.Revision++
	if err := persist.Save(tx, marketKey, v); err != nil {
		return err
	}
	return audit(tx, "admin", "market_"+action, object)
}

// Called inside the app transaction under the exclusive app gate. Switching
// to light mode suspends every external module without removing its data.
func marketAppChange(tx *sql.Tx, old, next appConfig, light bool) error {
	if !light {
		removed := false
		for id, status := range old.Status {
			if status == "enabled" && next.Status[id] != "enabled" {
				removed = true
				break
			}
		}
		if !removed {
			return nil
		}
	}
	v, err := loadMarket(tx)
	if err != nil {
		return err
	}
	var stopped []string
	for id, item := range v.Modules {
		if item.Status != "enabled" {
			continue
		}
		if light {
			item.Status = "disabled"
			v.Modules[id] = item
			stopped = append(stopped, id)
			continue
		}
		for _, dep := range item.Package.Requires {
			if old.Status[dep.ID] == "enabled" && next.Status[dep.ID] != "enabled" {
				return problem(409, "请先停用依赖该应用的独立模块 "+id)
			}
		}
	}
	if len(stopped) == 0 {
		return nil
	}
	slices.Sort(stopped)
	return v.save(tx, "light", strings.Join(stopped, ","))
}

type marketService struct {
	webSources  map[string][]string
	server      *Server
	host        string
	sources     []market.Source
	registry    []market.Repository
	example     market.Catalog
	configError string
}

func newMarketService(s *Server) *marketService {
	host := s.options.Version
	if host == "dev" {
		host = "2.1.0"
	}
	example := market.ExampleSource()
	catalog, err := example.Verify([]byte(market.Example))
	if err != nil {
		panic("invalid embedded market example")
	}
	svc := &marketService{server: s, host: host, sources: []market.Source{example}, example: catalog}
	sources, err := market.Sources(os.Getenv("HOPAXIS_MARKET_SOURCES"))
	if err != nil {
		svc.configError = err.Error()
		return svc
	}
	for _, source := range sources {
		if source.ID == example.ID {
			svc.configError = "example 为随附示例保留来源"
			return svc
		}
	}
	svc.sources = append(svc.sources, sources...)
	rows, e := market.Repositories(os.Getenv("HOPAXIS_MARKET_REGISTRY"), "market")
	if e != nil {
		svc.configError = e.Error()
		return svc
	}
	for _, r := range rows {
		if slices.ContainsFunc(svc.sources, func(s market.Source) bool { return s.ID == r.ID }) {
			svc.configError = "本机市场来源重复 " + r.ID
			return svc
		}
	}
	if extra, ok := s.setting("catalogs").parsed.(webCatalog); ok {
		svc.webSources = map[string][]string{}
		for _, r := range extra.market {
			if slices.ContainsFunc(svc.sources, func(v market.Source) bool { return v.ID == r.ID }) || slices.ContainsFunc(rows, func(v market.Repository) bool { return v.ID == r.ID }) {
				svc.configError = "应用来源标识冲突"
				return svc
			}
			rows = append(rows, r)
			svc.webSources[r.ID] = extra.mirrors[r.ID]
		}
	}
	svc.registry = rows
	return svc
}

func (svc *marketService) source(v marketState, id string) (market.Source, bool) {
	for _, s := range svc.active(v) {
		if s.ID == id {
			return s, true
		}
	}
	return market.Source{}, false
}

func (svc *marketService) catalog(v marketState, source market.Source) (market.Catalog, error) {
	if source.ID == svc.example.Source {
		return svc.example, nil
	}
	h, ok := v.Heads[source.ID]
	if !ok {
		return market.Catalog{}, nil
	}
	c, err := source.Verify([]byte(h.Bundle))
	if err != nil || c.Digest != h.Digest || c.Revision != h.Revision {
		return market.Catalog{}, problem(409, "目录已失效，请核对本机公钥后重新导入")
	}
	return c, nil
}

func (svc *marketService) checkCatalog(v marketState, c market.Catalog) error {
	if c.Source == svc.example.Source {
		if c.Digest != svc.example.Digest {
			return problem(409, "只能使用随附的示例目录")
		}
		return nil
	}
	h := v.Heads[c.Source]
	if c.Revision < h.Revision || c.Revision == h.Revision && c.Digest != h.Digest {
		return problem(409, "拒绝目录版本回退或同修订号替换")
	}
	for _, p := range c.Packages {
		if slices.ContainsFunc(svc.example.Packages, func(e market.Package) bool { return p.ID == e.ID }) {
			return problem(409, "包标识已由示例使用，请更名")
		}
		if p.Theme != nil {
			if _, _, err := themeFromMarket(p); err != nil {
				return err
			}
		}
		for _, d := range p.Requires {
			if !strings.HasPrefix(d.ID, "mod-") && !slices.ContainsFunc(appDefinitions, func(a appDefinition) bool { return a.ID == d.ID }) {
				return problem(422, "未知的内置应用依赖 "+d.ID)
			}
		}
		pin, ok := v.Pins[p.ID]
		if !ok {
			continue
		}
		if pin.Source != p.Source {
			return problem(409, "包标识已绑定其他签名来源 "+p.ID)
		}
		if pin.SHA256 != p.SHA256 && (market.Compare(p.Version, pin.Version) <= 0 || p.Theme != nil && p.Theme.Revision <= pin.Palette) {
			return problem(409, "拒绝包版本回退或同版本替换 "+p.ID)
		}
	}
	return nil
}

func (svc *marketService) merge(v *marketState, c market.Catalog) error {
	if err := svc.checkCatalog(*v, c); err != nil {
		return err
	}
	if c.Source == svc.example.Source {
		return nil
	}
	v.Heads[c.Source] = marketHead{c.Revision, c.Digest, c.Raw}
	for _, p := range c.Packages {
		pin := marketPin{Source: p.Source, Version: p.Version, SHA256: p.SHA256}
		if p.Theme != nil {
			pin.Palette = p.Theme.Revision
		}
		v.Pins[p.ID] = pin
	}
	if len(v.Pins) > 512 || len(v.Heads) > 32 {
		return problem(409, "已达到目录历史容量上限")
	}
	raw, err := json.Marshal(v.Heads)
	if err != nil {
		return err
	}
	if len(raw) > 4<<20 {
		return problem(409, "签名目录总大小超过 4 MiB")
	}
	return nil
}

func (svc *marketService) available(v marketState, id string) (market.Package, error) {
	source := svc.example.Source
	if pin, ok := v.Pins[id]; ok {
		source = pin.Source
	}
	s, ok := svc.source(v, source)
	if !ok {
		return market.Package{}, problem(409, "请先恢复该来源的公钥配置")
	}
	c, err := svc.catalog(v, s)
	if err != nil {
		return market.Package{}, err
	}
	for _, p := range c.Packages {
		if p.ID == id {
			return p, nil
		}
	}
	return market.Package{}, problem(404, "当前目录没有此包")
}

// Reverse checks on deactivation and a full walk at use time cover both
// graph changes and upgrades of the controller or its local trust list.
func (svc *marketService) blocked(v marketState, p market.Package) string {
	visiting := map[string]bool{}
	checked := map[string]bool{}
	var visit func(market.Package) string
	visit = func(q market.Package) string {
		if visiting[q.ID] {
			return "循环依赖 " + q.ID
		}
		if checked[q.ID] {
			return ""
		}
		if !q.Compatible(svc.host) {
			return "控制器版本不符合要求 " + q.ID
		}
		source, ok := svc.source(v, q.Source)
		if !ok || source.Fingerprint() != q.Fingerprint {
			return "缺少原签名来源公钥 " + q.Source
		}
		if q.Kind == "theme" && !svc.server.appEnabled("themes") {
			return "请先启用主题外观"
		}
		visiting[q.ID] = true
		for _, d := range q.Requires {
			if !strings.HasPrefix(d.ID, "mod-") {
				if !svc.server.appEnabled(d.ID) {
					return "请先启用内置应用 " + d.ID
				}
				continue
			}
			dep := v.Modules[d.ID]
			if dep.Status != "enabled" || market.Compare(dep.Package.Version, d.Min) < 0 {
				return fmt.Sprintf("请先启用 %s ≥ %s", d.ID, d.Min)
			}
			if why := visit(dep.Package); why != "" {
				return why
			}
		}
		delete(visiting, q.ID)
		checked[q.ID] = true
		return ""
	}
	return visit(p)
}

type marketCommand struct {
	Revision int64    `json:"revision"`
	ID       string   `json:"id"`
	Action   string   `json:"action"`
	SHA256   string   `json:"sha256"`
	Grants   []string `json:"grants,omitempty"`
	Confirm  string   `json:"confirm,omitempty"`
}

func (svc *marketService) change(tx *sql.Tx, v *marketState, cmd marketCommand) error {
	item, exists := v.Modules[cmd.ID]
	switch cmd.Action {
	case "install", "upgrade":
		p, err := svc.available(*v, cmd.ID)
		if err != nil {
			return err
		}
		if p.Kind != "module" {
			return problem(422, "请通过主题外观安装配色")
		}
		if p.SHA256 != cmd.SHA256 {
			return problem(409, "请核对最新的包摘要")
		}
		if !slices.Equal(p.Permissions, cmd.Grants) {
			return problem(403, "请逐项确认模块所需权限")
		}
		if cmd.Action == "install" {
			if exists && item.Status != "retained" {
				return problem(409, "模块已安装")
			}
			if !exists && len(v.Modules) >= 32 {
				return problem(409, "已达到 32 个模块上限，请清理保留数据")
			}
			item.Status = "disabled"
		} else if !exists || item.Status == "retained" || market.Compare(p.Version, item.Package.Version) <= 0 {
			return problem(409, "升级版本必须高于已安装版本")
		}
		if why := svc.blocked(*v, p); why != "" {
			return problem(409, why)
		}
		if exists {
			data, err := loadMarketRecords(tx, p.ID)
			if err != nil {
				return err
			}
			if !p.Accepts(item.Package.Manifest, data.Rows) {
				return problem(409, "新版表单或状态与已有记录不兼容，请保留当前版本")
			}
		}
		item.Package = p
	default:
		if !exists || item.Package.SHA256 != cmd.SHA256 {
			return problem(409, "模块不存在或已变更")
		}
		switch cmd.Action {
		case "enable":
			if item.Status != "disabled" {
				return problem(409, "只能启用已停用模块")
			}
			if why := svc.blocked(*v, item.Package); why != "" {
				return problem(409, why)
			}
			item.Status = "enabled"
		case "disable":
			if item.Status != "enabled" {
				return problem(409, "模块尚未启用")
			}
			for id, other := range v.Modules {
				if other.Status == "enabled" && slices.ContainsFunc(other.Package.Requires, func(d market.Dependency) bool { return d.ID == cmd.ID }) {
					return problem(409, "请先停用依赖模块 "+id)
				}
			}
			item.Status = "disabled"
		case "uninstall":
			if item.Status != "disabled" {
				return problem(409, "请先停用模块")
			}
			item.Status = "retained"
		case "purge":
			if item.Status == "enabled" || cmd.Confirm != cmd.ID {
				return problem(409, "请先停用并输入模块标识确认清理")
			}
			if err := persist.Save(tx, marketRecordsKey(cmd.ID), market.Records{}); err != nil {
				return err
			}
			delete(v.Modules, cmd.ID)
		default:
			return problem(400, "未知模块操作")
		}
	}
	if cmd.Action != "purge" {
		v.Modules[cmd.ID] = item
	}
	p := item.Package
	return v.save(tx, cmd.Action, p.Source+"/"+p.ID+"@"+p.Version+" "+p.SHA256)
}
