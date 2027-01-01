package control

import (
	"database/sql"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const streamIndex = "stream/v1/index"

type streamInfo struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Protocol string   `json:"protocol"`
	Entries  []string `json:"entries"`
	Exits    []string `json:"exits"`
	SNI      string   `json:"sni,omitempty"`
	Expires  int64    `json:"expires,omitempty"`
	SHA      string   `json:"sha256,omitempty"`
	Version  uint64   `json:"version"`
	Previous string   `json:"previous,omitempty"`
}
type streamRegistry struct {
	Version uint64                `json:"version"`
	Items   map[string]streamInfo `json:"items"`
}
type streamProtected struct {
	Identities map[string]string
	Cert       string
	Secret     string
	Probe      string
}
type streamWrite struct {
	Action      string   `json:"action"`
	ID          string   `json:"id"`
	Version     uint64   `json:"version"`
	Name        string   `json:"name"`
	Entries     []string `json:"entries"`
	Exits       []string `json:"exits"`
	Protocol    string   `json:"protocol"`
	SNI         string   `json:"sni"`
	Certificate string   `json:"certificate"`
	Key         string   `json:"key"`
	Confirm     bool     `json:"confirm"`
}

func streamKey(ref string) string { return "stream/v1/profile/" + ref }
func loadStreams(db persist.DB) (streamRegistry, error) {
	m := streamRegistry{Items: map[string]streamInfo{}}
	e := tgLoad(db, streamIndex, &m)
	return m, e
}
func streamPeerID(db persist.DB, id string) (string, error) {
	var raw string
	if err := db.QueryRow("SELECT cert FROM nodes WHERE id=?", id).Scan(&raw); err != nil {
		return "", problem(409, "请先登记专用节点")
	}
	c, err := parse(raw)
	if err != nil {
		return "", problem(409, "节点尚未签发身份")
	}
	return identity.Fingerprint(c), nil
}
func streamNodeIDs(r streamInfo) []string { return append(slices.Clone(r.Entries), r.Exits...) }
func (s *Server) streamChange(tx *sql.Tx, c streamWrite) (streamInfo, error) {
	var r streamInfo
	v, e := loadStreams(tx)
	if e != nil {
		return r, e
	}
	if !c.Confirm || c.Version != v.Version {
		return r, problem(409, "Stream 资源已变化，请重新查看并确认")
	}
	if c.ID != "" && v.Items[c.ID].ID == "" {
		return r, problem(404, "指定的隧道版本不存在")
	}
	cur, e := current(tx)
	if e != nil {
		return r, e
	}
	d, e := active(tx)
	if e != nil {
		return r, e
	}
	if d.Job.ID != "" {
		return r, problem(409, "请等待线路作业结束")
	}
	v.Version++
	switch c.Action {
	case "remove":
		if c.ID == "" {
			return r, problem(422, "请选择要清除的隧道版本")
		}
		for _, t := range cur.Catalog.Templates {
			if t.StreamProfile == c.ID {
				return r, problem(409, "请先移除模板引用或切换到另一个版本")
			}
		}
		for _, l := range cur.Plan.Listeners {
			if l.Stream != nil && l.Stream.Ref == c.ID {
				return r, problem(409, "该版本仍有监听")
			}
		}
		r = v.Items[c.ID]
		delete(v.Items, c.ID)
		if _, err := tx.Exec("DELETE FROM kv WHERE k=?", streamKey(c.ID)); err != nil {
			return r, err
		}
	case "save":
		if len(v.Items) >= 128 || len(c.Name) > 128 || strings.TrimSpace(c.Name) == "" || strings.ContainsAny(c.Name, "\n\r\t") || !slices.Contains([]string{"tcp", "both", "udp"}, c.Protocol) || c.Protocol == "udp" && c.SNI != "" {
			return r, problem(422, "请核对隧道名称、协议和版本数量，纯 UDP 不能配置 TLS")
		}
		if len(c.Entries) < 1 || len(c.Entries) > 64 || len(c.Exits) < 1 || len(c.Exits) > 8 {
			return r, problem(422, "请授权 1–64 个入口和 1–8 个出口")
		}
		if err := featureCheck(tx, "stream", append(slices.Clone(c.Entries), c.Exits...)...); err != nil {
			return r, err
		}
		r = streamInfo{ID: "stream-" + identity.Random(), Name: c.Name, Version: v.Version, Protocol: c.Protocol, Entries: c.Entries, Exits: c.Exits, SNI: strings.ToLower(strings.TrimSpace(c.SNI)), Previous: c.ID}
		m := spec.StreamMaterial{ServerName: r.SNI, PrivateKey: c.Key, Certificate: c.Certificate}
		cert, e := spec.ValidateStreamPair(m, true, time.Now())
		if e != nil {
			return r, problem(422, e.Error())
		}
		p := streamProtected{Identities: map[string]string{}, Probe: identity.Random() + identity.Random()}
		if cert != nil {
			if cert.NotAfter.Before(time.Now().Add(5 * time.Minute)) {
				return r, problem(422, "请先更新即将到期的证书")
			}
			r.Expires = cert.NotAfter.Unix()
			r.SHA = identity.Hash(string(cert.Raw))
			p.Cert = c.Certificate
			p.Secret, e = identity.SealMaterial(s.auth.Root.Key, streamKey(r.ID), c.Key)
			if e != nil {
				return r, e
			}
		}
		for _, id := range streamNodeIDs(r) {
			if _, ok := getNode(cur.Catalog, id); !ok || p.Identities[id] != "" {
				return r, problem(422, "授权节点缺失、重复或兼任两端")
			}
			st, err := status(tx, id)
			if err != nil {
				return r, err
			}
			if !slices.Contains(st.Drivers, spec.StreamFeature) {
				return r, problem(409, "节点 "+id+" 未启用托管 Nginx Stream 或缺少依赖")
			}
			fp, err := streamPeerID(tx, id)
			if err != nil {
				return r, err
			}
			p.Identities[id] = fp
		}
		if e = persist.Save(tx, streamKey(r.ID), p); e != nil {
			return r, e
		}
		v.Items[r.ID] = r
	default:
		return r, problem(422, "不支持的 Stream 操作")
	}
	if e = persist.Save(tx, streamIndex, v); e != nil {
		return r, e
	}
	return r, audit(tx, "admin", "stream_"+c.Action, r.ID)
}

// A browser API key can reuse an existing approved template, but cannot
// authorize new private-key recipients or mutate their management identities.
func guardStreamProfiles(db persist.DB, actor string, old, next spec.Catalog) error {
	if !slices.ContainsFunc(next.Templates, func(t spec.Template) bool { return t.StreamProfile != "" }) {
		return nil
	}
	v, e := loadStreams(db)
	if e != nil {
		return e
	}
	prior := map[string]spec.Template{}
	for _, t := range old.Templates {
		prior[t.ID] = t
	}
	for _, t := range next.Templates {
		if t.StreamProfile == "" {
			continue
		}
		r, ok := v.Items[t.StreamProfile]
		if !ok || r.Protocol != t.Protocol {
			return problem(422, "隧道版本不存在或业务协议不一致")
		}
		if actor != "admin" && !reflect.DeepEqual(t, prior[t.ID]) {
			return problem(403, "只有主管理员能变更 Stream 端点及证书授权")
		}
		for _, p := range t.Paths {
			if !slices.Contains(r.Entries, p.Entry) {
				return problem(403, "该入口不在 Stream 授权范围")
			}
			exits := p.Hops
			if t.Policy != nil {
				exits = t.Policy.Exits
			}
			for _, id := range exits {
				if !slices.Contains(r.Exits, id) {
					return problem(403, "该出口没有此证书或隧道的使用权")
				}
			}
		}
	}
	return nil
}

// A self-service rule or a diagnostic can select one protocol from a
// dual-protocol template. The template itself must still match exactly.
func (r streamInfo) allowsProtocol(protocol string) bool {
	switch protocol {
	case "tcp", "udp":
		return r.Protocol == "both" || r.Protocol == protocol
	case "both":
		return r.Protocol == "both"
	default:
		return false
	}
}

func verifyStreamPlan(db persist.DB, plan spec.Plan) error {
	if !slices.ContainsFunc(plan.Listeners, func(l spec.Listener) bool { return l.Stream != nil }) {
		return nil
	}
	v, e := loadStreams(db)
	if e != nil {
		return e
	}
	profiles := map[string]streamProtected{}
	nodes := map[string]string{}
	for _, l := range plan.Listeners {
		if l.Stream == nil {
			continue
		}
		r, ok := v.Items[l.Stream.Ref]
		if !ok || l.Driver != "nginx" || !r.allowsProtocol(l.Protocol) ||
			!(l.Role == "entry" && slices.Contains(r.Entries, l.NodeID) ||
				l.Role == "transit" && slices.Contains(r.Exits, l.NodeID)) {
			return problem(409, "当前 Stream 授权与该监听不一致")
		}
		if r.Expires != 0 && r.Expires <= time.Now().Unix() {
			return problem(409, "请更新过期的 Stream 证书或停用相关线路")
		}
		p, ok := profiles[r.ID]
		if !ok {
			if e := persist.Load(db, streamKey(r.ID), &p); e != nil {
				return e
			}
			profiles[r.ID] = p
		}
		if nodes[l.NodeID] == "" {
			fp, err := streamPeerID(db, l.NodeID)
			if err != nil {
				return err
			}
			nodes[l.NodeID] = fp
		}
		if nodes[l.NodeID] != p.Identities[l.NodeID] {
			return problem(409, "Stream 节点身份已变化，需要重新授权")
		}
	}
	return nil
}

// Hydrate only a freshly read, single-recipient assignment after mTLS and
// identity verification. The persisted assignment contains only a reference.
func (s *Server) issueStreamMaterial(db persist.DB, a *spec.Assignment, peer string) error {
	if !slices.ContainsFunc(a.Listeners, func(l spec.Listener) bool { return l.Stream != nil }) {
		return nil
	}
	v, e := loadStreams(db)
	if e != nil {
		return e
	}
	cache := map[string]streamProtected{}
	for i := range a.Listeners {
		l := &a.Listeners[i]
		if l.Stream == nil {
			continue
		}
		x := *l.Stream
		r, ok := v.Items[x.Ref]
		if !ok {
			return problem(409, "Stream 凭据已撤销")
		}
		if l.Driver != "nginx" || !r.allowsProtocol(l.Protocol) {
			return problem(409, "当前 Stream 授权与该监听不一致")
		}
		p, ok := cache[r.ID]
		if !ok {
			if e := persist.Load(db, streamKey(r.ID), &p); e != nil {
				return e
			}
			cache[r.ID] = p
		}
		if peer == "" || p.Identities[l.NodeID] != peer || p.Probe == "" {
			return problem(409, "请重新授权 Stream 节点身份")
		}
		// UDP carries no TLS handshake. Do not decrypt or send any TCP
		// credentials to an endpoint receiving a UDP-only assignment.
		m := &spec.StreamMaterial{Checks: map[string]string{}}
		if l.Protocol != "udp" {
			m.Certificate, m.ServerName = p.Cert, r.SNI
		}
		switch {
		case l.Role == "transit" && slices.Contains(r.Exits, l.NodeID):
			if m.ServerName != "" {
				m.PrivateKey, e = identity.OpenMaterial(s.auth.Root.Key, streamKey(r.ID), p.Secret)
				if e != nil {
					return e
				}
			}
			m.Checks[l.ID] = identity.Hash(p.Probe + "/" + l.ID)
		case l.Role == "entry" && slices.Contains(r.Entries, l.NodeID):
			for _, b := range x.Branches {
				m.Checks[b.ListenerID] = identity.Hash(p.Probe + "/" + b.ListenerID)
			}
		default:
			return problem(409, "此节点没有该端点的授权")
		}
		x.Material = m
		l.Stream = &x
	}
	return nil
}

func init() {
	registerRollbackCheck("stream", func(db persist.DB) ([]string, error) {
		cur, e := current(db)
		if e != nil {
			return nil, e
		}
		for _, t := range cur.Catalog.Templates {
			if t.StreamProfile != "" {
				return []string{"请先解除 Nginx Stream 模板引用，避免旧版按普通明文线路运行"}, nil
			}
		}
		return nil, nil
	})
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /streams", func(r *http.Request) (any, error) {
			v, e := loadStreams(s.db)
			if e != nil {
				return nil, e
			}
			ids := slices.Sorted(maps.Keys(v.Items))
			slices.SortFunc(ids, func(a, b string) int { return int(v.Items[b].Version) - int(v.Items[a].Version) })
			return map[string]any{"resources": v.Items, "order": ids, "version": v.Version}, nil
		})
		s.adminRoute(m, "POST /streams", func(r *http.Request) (any, error) {
			var c streamWrite
			if e := decode(r, &c); e != nil {
				return nil, e
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			var out streamInfo
			e := s.db.Update(func(tx *sql.Tx) error { v, e := s.streamChange(tx, c); out = v; return e })
			return out, e
		})
	}})
}
