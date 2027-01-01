package control

import (
	"database/sql"
	"fmt"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

func pluginPublisherRemote(db persist.DB, p pluginItem) (*pluginCatalog, error) {
	state, e := loadRemotePlugins(db)
	if e != nil {
		return nil, e
	}
	remote := configuredPluginCatalogs(db).lookup(state, p.Source)
	if remote == nil || remote.Host() == "" || state.Packages[p.ID].Fingerprint != remote.Fingerprint() {
		return nil, problem(409, "只允许检查本插件已验签并固定的 HTTPS 来源")
	}
	return remote, nil
}

type pluginSnapshot struct {
	pluginBinding
	Key              string `json:"key"`
	ResourceRevision string `json:"resource_revision"`
	Confirm          bool   `json:"confirm"`
}

// This operation has no user-controlled content, collection or destination.
// Only an enrolled node's last reported counters can enter a new record.
func (s *Server) syncPluginSnapshot(r *http.Request) (any, error) {
	var q pluginSnapshot
	if e := runtimeRequest(r, &q); e != nil {
		return nil, e
	}
	if q.Action != plugins.SyncStatus || !q.Confirm || q.ResourceRevision == "" {
		return nil, problem(422, "请确认同步已授权节点的上报摘要")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var row plugins.Record
	e := s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		p, e := s.requirePluginBinding(tx, q.pluginBinding, cur)
		if e != nil {
			return e
		}
		st, e := status(tx, q.Node)
		if e != nil {
			return e
		}
		if !st.Online || st.Diverged || st.LastSeen == nil {
			return problem(409, "请选择在线且已同步的节点")
		}
		d, e := p.loadRuntime(tx)
		if e != nil {
			return e
		}
		if d.Revision != q.ResourceRevision || d.Version != p.Version {
			return problem(409, "插件资源已变化，请重新读取")
		}
		row = plugins.Record{Key: q.Key, Value: fmt.Sprintf("%s · %s · 修订 %d · 收 %d B/s · 发 %d B/s", q.Node, st.LastSeen.UTC().Format(time.RFC3339), st.Revision, st.RXRate, st.TXRate)}
		edit := pluginResourceRequest{Resource: "snapshots", Operation: "create", Key: row.Key, Value: &row.Value}
		if e = edit.apply(p, &d); e != nil {
			return e
		}
		if e = d.save(tx, p); e != nil {
			return e
		}
		return audit(tx, "admin", "plugin_sync", p.reference()+" "+q.description())
	})
	return row, e
}
func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "POST /plugins/operations/snapshot", s.syncPluginSnapshot)
	}})
}
