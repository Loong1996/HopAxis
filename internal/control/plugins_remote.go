package control

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

const (
	remotePluginsKey     = "plugin.remote.v1"
	pluginCatalogRefresh = "plugin_remote_refresh"
	pluginCatalogImport  = "plugin_signed_import"
	pluginCatalogPreview = "preview"
)

type remoteHead struct {
	Revision    uint64    `json:"revision"`
	Digest      string    `json:"digest"`
	Checked     time.Time `json:"checked"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	Offline     bool      `json:"offline,omitempty"`
}

type remoteVersion struct {
	Source      string `json:"source"`
	Version     string `json:"version"`
	SHA256      string `json:"sha256"`
	Revision    uint64 `json:"revision,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// Retain both high-water marks through source removal, key rotation and
// restarts. A new catalog may omit entries that have not changed.
type remotePlugins struct {
	Heads    map[string]remoteHead
	Packages map[string]remoteVersion
}

func loadRemotePlugins(db persist.DB) (remotePlugins, error) {
	var state remotePlugins
	err := persist.Load(db, remotePluginsKey, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return remotePlugins{make(map[string]remoteHead), make(map[string]remoteVersion)}, nil
	}
	if err == nil && (state.Heads == nil || state.Packages == nil) {
		err = errors.New("签名目录记录不完整")
	}
	return state, err
}

func (v remoteVersion) matches(item pluginItem) bool {
	return v.Source == item.Source && v.Version == item.Version && v.SHA256 == item.SHA256
}

type pluginCatalog struct {
	*plugins.Remote
	refreshing sync.Mutex
}

type pluginCatalogs struct {
	ordered []*pluginCatalog
	byID    map[string]*pluginCatalog
	err     error
}

func configuredPluginCatalogs() pluginCatalogs {
	sources, err := plugins.ParseSources(os.Getenv("HOPAXIS_PLUGIN_CATALOGS"),
		os.Getenv("HOPAXIS_PLUGIN_CATALOG_URL"), os.Getenv("HOPAXIS_PLUGIN_CATALOG_SOURCE"), os.Getenv("HOPAXIS_PLUGIN_CATALOG_KEY"))
	catalogs := pluginCatalogs{byID: make(map[string]*pluginCatalog), err: err}
	for _, remote := range sources {
		c := &pluginCatalog{Remote: remote}
		catalogs.ordered = append(catalogs.ordered, c)
		catalogs.byID[c.Source()] = c
	}
	return catalogs
}

type pluginCatalogStatus struct {
	Source      string      `json:"source,omitempty"`
	Host        string      `json:"host,omitempty"`
	Fingerprint string      `json:"fingerprint,omitempty"`
	Last        *remoteHead `json:"last,omitempty"`
}

type remotePluginStatus struct {
	// Keep the original fields for single-source clients.
	pluginCatalogStatus
	Enabled  bool                     `json:"enabled"`
	Error    string                   `json:"error,omitempty"`
	Sources  []pluginCatalogStatus    `json:"sources"`
	Packages map[string]remoteVersion `json:"packages"`
}

func (s *Server) pluginRemoteRoutes(mux *http.ServeMux, catalogs pluginCatalogs) {
	s.adminRoute(mux, "GET /plugins/remote", func(*http.Request) (any, error) {
		state, err := loadRemotePlugins(s.db)
		if err != nil {
			return nil, err
		}
		out := remotePluginStatus{Packages: state.Packages, Sources: []pluginCatalogStatus{}}
		if catalogs.err != nil {
			out.Error = catalogs.err.Error()
		}
		for _, remote := range catalogs.ordered {
			v := pluginCatalogStatus{Source: remote.Source(), Host: remote.Host(), Fingerprint: remote.Fingerprint()}
			if h, ok := state.Heads[v.Source]; ok {
				v.Last = &h
			}
			out.Sources = append(out.Sources, v)
		}
		out.Enabled = len(out.Sources) > 0
		if len(out.Sources) == 1 {
			out.pluginCatalogStatus = out.Sources[0]
		}
		return out, nil
	})

	s.adminRoute(mux, "POST /plugins/remote/refresh", func(r *http.Request) (any, error) {
		var req *struct {
			Source string `json:"source"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if req == nil || r.URL.RawQuery != "" {
			return nil, problem(400, "刷新目录只接受来源标识")
		}
		if req.Source == "" && len(catalogs.ordered) == 1 {
			req.Source = catalogs.ordered[0].Source()
		}
		remote := catalogs.byID[req.Source]
		if remote == nil || remote.Host() == "" {
			return nil, problem(409, "请指定本机已配置 HTTPS 地址和公钥的签名来源")
		}
		if !remote.refreshing.TryLock() {
			return nil, problem(409, "正在刷新该签名目录")
		}
		defer remote.refreshing.Unlock()
		// Never hold the server lock during a fetch or signature check.
		c, err := remote.Fetch(r.Context())
		if err != nil {
			return nil, problem(502, err.Error())
		}
		changed, err := s.mergeRemotePlugins(c, remote.Fingerprint())
		if err != nil {
			return nil, err
		}
		return map[string]any{"source": c.Source, "revision": c.Revision, "changed": changed, "unchanged": len(c.Packages) - changed}, nil
	})

	signedFile := func(action string) func(*http.Request) (any, error) {
		return func(r *http.Request) (any, error) {
			var req struct {
				Source string `json:"source"`
				Bundle string `json:"bundle"`
			}
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			if req.Source == "" || req.Bundle == "" || r.URL.RawQuery != "" {
				return nil, problem(400, "请指定来源和单个 JSON 签名包")
			}
			remote := catalogs.byID[req.Source]
			if remote == nil {
				return nil, problem(409, "请先在控制器本机配置该来源的公钥")
			}
			c, err := remote.Verify([]byte(req.Bundle))
			if err != nil {
				return nil, problem(422, err.Error())
			}
			return s.processCatalog(c, remote.Fingerprint(), action)
		}
	}
	s.adminRoute(mux, "POST /plugins/remote/check", signedFile(pluginCatalogPreview))
	s.adminRoute(mux, "POST /plugins/remote/import", signedFile(pluginCatalogImport))
}

type pluginReview struct {
	pluginItem
	Change string `json:"change"`
}

type catalogResult struct {
	Source      string         `json:"source"`
	Revision    uint64         `json:"revision"`
	Digest      string         `json:"digest"`
	Fingerprint string         `json:"fingerprint"`
	Changed     int            `json:"changed"`
	Unchanged   int            `json:"unchanged"`
	Items       []pluginReview `json:"items,omitempty"`
}

func (s *Server) mergeRemotePlugins(c plugins.Catalog, fingerprint string) (int, error) {
	result, err := s.processCatalog(c, fingerprint, pluginCatalogRefresh)
	return result.Changed, err
}

// The signature covers the source, revision and exact manifest bytes. Both
// delivery paths share the same two high-water marks. Check every item before
// writing anything, and repeat the full check when committing a preview.
func (s *Server) processCatalog(c plugins.Catalog, fingerprint, action string) (catalogResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := catalogResult{Source: c.Source, Revision: c.Revision, Digest: c.Digest, Fingerprint: fingerprint}
	err := s.db.Update(func(tx *sql.Tx) error {
		state, err := loadRemotePlugins(tx)
		if err != nil {
			return err
		}
		last := state.Heads[c.Source]
		if c.Revision < last.Revision || c.Revision == last.Revision && c.Digest != last.Digest {
			return problem(409, "拒绝目录修订号回退或同一修订号替换内容")
		}
		added := 0
		for _, p := range c.Packages {
			item, err := pluginEntry(p)
			if err != nil {
				return err
			}
			if item.Source != c.Source {
				return problem(409, "清单来源与签名来源不符")
			}
			if old, ok := state.Packages[item.ID]; ok {
				if old.Source != item.Source {
					return problem(409, "插件 "+item.ID+" 已绑定签名来源 "+old.Source+"，不能由 "+item.Source+" 替换")
				}
				if !old.matches(item) && !plugins.Newer(item.Version, old.Version) {
					return problem(409, "拒绝插件 "+item.ID+" 版本回退或同版本替换内容")
				}
			}
			change, err := checkPluginSource(tx, p, item, true)
			if err != nil {
				return err
			}
			result.Items = append(result.Items, pluginReview{item, change})
			switch change {
			case "add":
				added++
			case "unchanged":
				result.Unchanged++
			}
			state.Packages[item.ID] = remoteVersion{Source: item.Source, Version: item.Version, SHA256: item.SHA256, Revision: c.Revision, Fingerprint: fingerprint}
		}
		if err = checkPluginCapacity(tx, added); err != nil {
			return err
		}
		result.Changed = len(result.Items) - result.Unchanged
		if action == pluginCatalogPreview {
			return nil
		}
		for i, review := range result.Items {
			if review.Change != "unchanged" {
				if err := savePluginSource(tx, c.Packages[i], review.pluginItem); err != nil {
					return err
				}
			}
		}
		result.Items = nil
		state.Heads[c.Source] = remoteHead{Revision: c.Revision, Digest: c.Digest, Checked: time.Now().UTC(), Fingerprint: fingerprint, Offline: action == pluginCatalogImport}
		if err = persist.Save(tx, remotePluginsKey, state); err != nil {
			return err
		}
		return audit(tx, "admin", action, fmt.Sprintf("%s #%d 更新 %d/%d SHA-256 %s 公钥指纹 %s", c.Source, c.Revision, result.Changed, len(c.Packages), c.Digest, fingerprint))
	})
	if err != nil {
		return catalogResult{}, err
	}
	return result, nil
}
