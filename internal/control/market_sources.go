package control

import (
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/market"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

type sourceSelection struct {
	Revision int64    `json:"revision"`
	Pins     []string `json:"pins"`
	Action   string   `json:"action"`
}

func candidates(rows []market.Repository, selected map[string]string) []market.Candidate {
	options := []market.Candidate{}
	for _, r := range rows {
		options = append(options, r.Candidate(selected))
	}
	return options
}

func (q sourceSelection) change(rows []market.Repository, old map[string]string, max int) (map[string]string, string, error) {
	if len(q.Pins) < 1 || len(q.Pins) > len(rows) || (q.Action != "add" && q.Action != "remove") {
		return nil, "", problem(422, "请勾选要添加或移除的可信来源")
	}
	next := map[string]string{}
	for _, r := range rows {
		if r.Candidate(old).Active {
			next[r.ID] = old[r.ID]
		}
	}
	var changed []string
	for i, pin := range q.Pins {
		idx := slices.IndexFunc(rows, func(r market.Repository) bool { return r.Candidate(old).Pin == pin })
		if idx < 0 || slices.Contains(q.Pins[:i], pin) {
			return nil, "", problem(409, "来源重复或本机授权已变化，请刷新")
		}
		r := rows[idx]
		if (q.Action == "remove") != r.Candidate(old).Active {
			return nil, "", problem(409, "来源状态已变更，请刷新")
		}
		if q.Action == "remove" {
			delete(next, r.ID)
		} else {
			next[r.ID] = pin
		}
		changed = append(changed, r.ID+"@"+pin)
	}
	if len(next) > max {
		return nil, "", problem(409, "已达可信来源上限，请先移除不用的来源")
	}
	return next, strings.Join(changed, ","), nil
}

func (svc *marketService) active(v marketState) []market.Source {
	sources := slices.Clone(svc.sources)
	for _, r := range svc.registry {
		if r.Candidate(v.Selected).Active {
			src := r.Source()
			src.Mirrors = append(src.Mirrors, svc.webSources[r.ID]...)
			sources = append(sources, src)
		}
	}
	return sources
}
func (svc *marketService) selectSources(r *http.Request) (any, error) {
	var req sourceSelection
	if err := runtimeRequest(r, &req); err != nil {
		return nil, err
	}
	if svc.configError != "" {
		return nil, problem(409, svc.configError)
	}
	return nil, svc.transaction(req.Revision, func(tx *sql.Tx, v *marketState) error {
		next, note, err := req.change(svc.registry, v.Selected, 9-len(svc.sources))
		if err != nil {
			return err
		}
		if req.Action == "remove" {
			for _, m := range v.Modules {
				if m.Status == "enabled" && v.Selected[m.Package.Source] != "" && next[m.Package.Source] == "" {
					return problem(409, "请先停用来源下的模块 "+m.Package.ID)
				}
			}
		}
		v.Selected = next
		return v.save(tx, "sources_"+req.Action, note)
	})
}

func (cs *pluginCatalogs) registrySources(db ...persist.DB) {
	rows, e := market.Repositories(os.Getenv("HOPAXIS_MARKET_REGISTRY"), "plugins")
	if e != nil {
		cs.err = e
		return
	}
	localCount := len(rows)
	if len(db) > 0 {
		var web []market.Repository
		if e := tgLoad(db[0], pluginRegistryKey, &web); e != nil {
			cs.err = e
			return
		}
		rows = append(rows, web...)
	}
	for i, r := range rows {
		if cs.byID[r.ID] != nil {
			cs.err = fmt.Errorf("本机插件来源标识重复 %s", r.ID)
			return
		}
		remote, e := plugins.NewVerifier(r.ID, r.Key)
		if e != nil {
			cs.err = e
			return
		}
		if r.URL != "" {
			remote, e = plugins.NewRemote(r.URL, r.ID, r.Key)
			if e != nil {
				cs.err = e
				return
			}
		}
		if i >= localCount {
			remote = remote.WithTransport(publicDownload())
		}
		cs.byID[r.ID] = &pluginCatalog{Remote: remote, pin: r.Candidate(nil).Pin}
	}
	cs.registry = rows
}
func (cs pluginCatalogs) active(state remotePlugins) []*pluginCatalog {
	items := slices.Clone(cs.ordered)
	if cs.err == nil {
		for _, r := range cs.registry {
			if r.Candidate(state.Selected).Active {
				items = append(items, cs.byID[r.ID])
			}
		}
	}
	return items
}
func (cs pluginCatalogs) lookup(state remotePlugins, id string) *pluginCatalog {
	c := cs.byID[id]
	if c == nil || cs.err != nil || c.pin != "" && state.Selected[id] != c.pin {
		return nil
	}
	return c
}
func (s *Server) selectPluginSources(cs pluginCatalogs, r *http.Request) (any, error) {
	var req sourceSelection
	if err := runtimeRequest(r, &req); err != nil {
		return nil, err
	}
	if cs.err != nil {
		return nil, problem(409, cs.err.Error())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return nil, s.db.Update(func(tx *sql.Tx) error {
		v, e := loadRemotePlugins(tx)
		if e != nil {
			return e
		}
		if v.Revision != req.Revision {
			return problem(409, "来源状态已变更，请刷新")
		}
		next, note, e := req.change(cs.registry, v.Selected, plugins.MaxSources-len(cs.ordered))
		if e != nil {
			return e
		}
		// Never reactivate stale grants by removing and re-adding a source.
		_, installed, e := pluginInventory(tx)
		if e != nil {
			return e
		}
		for _, p := range installed {
			if p.Enabled && v.Selected[p.Source] != next[p.Source] {
				return problem(409, "请先停用来源下的插件 "+p.ID)
			}
		}
		v.Selected = next
		v.Revision++
		if e = persist.Save(tx, remotePluginsKey, v); e != nil {
			return e
		}
		return audit(tx, "admin", "plugin_sources_"+req.Action, note)
	})
}
