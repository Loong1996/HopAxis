package control

import (
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const secureSettingsKey = "management/secure-links-v1"

type secureModeKey struct{}
type secureConfig struct {
	Pin string `json:"pin"`
	spec.SecureSelection
}
type secureStatus struct {
	Online      bool   `json:"online"`
	Available   *bool  `json:"available,omitempty"`
	Restriction string `json:"restriction,omitempty"`
	Failure     string `json:"failure,omitempty"`
	Attempt     int64  `json:"attempt,omitempty"`
	Latency     int64  `json:"latency_ms,omitempty"`
	Mode        string `json:"mode"`
	Seen        int64  `json:"seen"`
	Version     int64  `json:"version"`
}
type secureSettings struct {
	listeners listenerGroup
	mu        sync.Mutex
	policy    map[string]secureConfig
	live      map[string]secureStatus
}

func (s *Server) noteTransport(r *http.Request, peer *x509.Certificate, report *spec.NodeStatus) {
	if peer == nil {
		return
	}
	mode, _ := r.Context().Value(secureModeKey{}).(string)
	if mode == "" {
		mode = "mtls"
		if viaNodeChannel(r) {
			mode = "wss"
		}
	}
	s.links.mu.Lock()
	defer s.links.mu.Unlock()
	id := peer.Subject.CommonName
	if s.links.live == nil {
		s.links.live = map[string]secureStatus{}
	}
	status := s.links.live[id]
	status.Mode = mode
	if v, err := strconv.ParseInt(r.Header.Get("X-HopAxis-Rtt"), 10, 64); err == nil && v >= 0 && v <= 120000 {
		status.Latency = v
	}
	status.Version, _ = strconv.ParseInt(r.Header.Get("X-HopAxis-Link"), 10, 64)
	if report != nil {
		available := slices.Contains(report.Drivers, spec.SecureFeature)
		status.Available = &available
		status.Restriction = ""
		if !available {
			switch reason := r.Header.Get("X-HopAxis-Link-Restriction"); reason {
			case "mode", "address", "proxy", "relay":
				status.Restriction = reason
			}
		}
	}
	status.Attempt, status.Failure = 0, ""
	if raw, reason, ok := strings.Cut(r.Header.Get("X-HopAxis-Link-Failure"), "/"); ok {
		if version, err := strconv.ParseInt(raw, 10, 64); err == nil && version > status.Version {
			switch reason {
			case "dns", "refused", "route", "timeout", "handshake", "proof", "config", "storage":
				status.Attempt, status.Failure = version, reason
			}
		}
	}
	status.Seen = time.Now().UnixMilli()
	s.links.live[id] = status
}
func (s *Server) loadLinks() error {
	var cfg map[string]secureConfig
	e := persist.Load(s.db, secureSettingsKey, &cfg)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if cfg == nil {
		cfg = map[string]secureConfig{}
	}
	s.links.policy = cfg
	return nil
}
func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /security/channels", func(r *http.Request) (any, error) {
			if !s.primaryAdmin(r) {
				return nil, problem(403, "仅主管理员可以设置管理地址")
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			live := func() map[string]secureStatus {
				s.links.mu.Lock()
				defer s.links.mu.Unlock()
				if s.links.live == nil {
					return map[string]secureStatus{}
				}
				return maps.Clone(s.links.live)
			}()
			now := time.Now()
			for id, v := range live {
				v.Online = recentNodeReport(time.UnixMilli(v.Seen), now)
				live[id] = v
			}
			desired := map[string]spec.SecureSelection{}
			for id, v := range s.links.policy {
				desired[id] = v.SecureSelection
			}
			v := s.listenerView()
			return map[string]any{"live": live, "desired": desired, "tcp": v.TCP.activeAddress(), "http": v.HTTP.activeAddress(), "listeners": v}, nil
		})
		s.adminRoute(m, "POST /security/channels", func(r *http.Request) (any, error) {
			var q struct {
				lifecycleApproval
				Node    string           `json:"node"`
				Address string           `json:"address"`
				Version int64            `json:"version"`
				Nodes   map[string]int64 `json:"nodes"`
			}
			if e := decode(r, &q); e != nil {
				return nil, e
			}
			q.Address = strings.TrimSpace(q.Address)
			if q.Address != "" {
				u, err := nodechannel.Endpoint(q.Address)
				if err != nil || !spec.ValidManagementEndpoint("https://"+u.Host) {
					return nil, problem(422, "请填写不含凭据和路径的节点管理地址")
				}
			}
			batch := q.Node == ""
			if !batch {
				if len(q.Nodes) != 0 {
					return nil, problem(422, "请使用一种节点选择方式")
				}
				q.Nodes = map[string]int64{q.Node: q.Version}
			}
			if len(q.Nodes) < 1 || len(q.Nodes) > 500 {
				return nil, problem(422, "请一次选择 1–500 个节点")
			}
			var next map[string]secureConfig
			e := s.approveLifecycle(r, q.lifecycleApproval, func(tx *sql.Tx) error {
				next = maps.Clone(s.links.policy)
				for id, version := range q.Nodes {
					st, e := status(tx, id)
					if e != nil || !st.Enrolled || !slices.Contains(st.Drivers, spec.SecureFeature) {
						return problem(409, "请检查节点版本、本机固定地址和中继配置")
					}
					var cert string
					if e = tx.QueryRow("SELECT cert FROM nodes WHERE id=?", id).Scan(&cert); e != nil {
						return e
					}
					peer, e := parse(cert)
					if e != nil {
						return e
					}
					old := s.links.policy[id]
					if old.Version != version {
						return problem(409, "管理通道已更新，请刷新")
					}

					next[id] = secureConfig{Pin: identity.Fingerprint(peer), SecureSelection: spec.SecureSelection{Version: old.Version + 1, Address: q.Address}}
					persist.Notify(tx, "task", id)
					if err := audit(tx, "admin", "secure_link", fmt.Sprintf("%s #%d %s", id, old.Version+1, q.Address)); err != nil {
						return err
					}
				}
				return persist.Save(tx, secureSettingsKey, next)
			}, func() { s.links.policy = next })
			if e != nil {
				return nil, e
			}
			if batch {
				return map[string]int{"updated": len(q.Nodes)}, nil
			}
			return next[q.Node].SecureSelection, nil
		})
		m.HandleFunc("POST "+spec.SecureCheckPath, func(w http.ResponseWriter, r *http.Request) {
			peer := nodePeer(r)
			if peer == nil || authorized(s.db, peer) != nil {
				write(w, nil, problem(403, "节点认证失败"))
				return
			}
			var probe spec.SecureProbe
			r.Body = http.MaxBytesReader(w, r.Body, 1024)
			if decode(r, &probe) != nil || len(probe.Nonce) < 12 || len(probe.Nonce) > 80 {
				write(w, nil, problem(422, "测试请求无效"))
				return
			}
			s.mu.Lock()
			p := s.links.policy[peer.Subject.CommonName]
			s.mu.Unlock()
			if p.Version != probe.Version || p.Pin != identity.Fingerprint(peer) {
				write(w, nil, problem(409, "管理通道已更改"))
				return
			}
			write(w, probe, nil)
		})
	}})
}
