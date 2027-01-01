package control

import (
	"database/sql"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

func (s *Server) trustedOrigins() []string {
	list := []string{}
	for _, v := range append([]string{s.options.Advertise}, strings.Split(os.Getenv("HOPAXIS_MANAGEMENT_ORIGINS"), ",")...) {
		v = strings.TrimSpace(v)
		if spec.ValidManagementEndpoint(v) && !slices.Contains(list, v) {
			list = append(list, v)
		}
	}
	for _, v := range s.panelAccess().origins {
		if !slices.Contains(list, v) {
			list = append(list, v)
		}
	}
	return list
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		m.HandleFunc("POST /api/v2/node/origin", s.verifyDirect)
		s.adminRoute(m, "GET /maintenance/origin/{id}", func(r *http.Request) (any, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			var v originView
			err := s.db.Update(func(tx *sql.Tx) error {
				var e error
				v, e = s.originReview(tx, r.PathValue("id"))
				return e
			})
			return v, err
		})
		s.adminRoute(m, "POST /maintenance/origin/{id}", func(r *http.Request) (any, error) {
			var q struct {
				lifecycleApproval
				Review  string `json:"review"`
				Address string `json:"address"`
				Restore bool   `json:"restore"`
				Startup bool   `json:"startup"`
			}
			if e := decode(r, &q); e != nil {
				return nil, e
			}
			id := r.PathValue("id")
			return nil, s.approveLifecycle(r, q.lifecycleApproval, func(tx *sql.Tx) error {
				v, e := s.originReview(tx, id)
				if e != nil {
					return e
				}
				if v.Review != q.Review || v.Block != "" {
					return problem(409, "身份、线路或管理授权已变化，请重新核对")
				}
				if q.Startup {
					if q.Restore || q.Address != "" || v.Address == "" {
						return problem(422, "请确认回到本机启动配置")
					}
				} else if q.Restore {
					if !v.CanRestore || q.Address != v.Previous {
						return problem(409, "原管理地址已改变")
					}
				} else if !slices.Contains(v.Addresses, q.Address) {
					return problem(422, "请选择本机已信任的管理入口")
				}
				return s.assignDirect(tx, id, v.Key, q.Address)
			})
		})
	}})
}

func (s *Server) verifyDirect(w http.ResponseWriter, r *http.Request) {
	nonce := r.Header.Get("X-HopAxis-Nonce")
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 || !spec.ValidManagementRelayID(nonce) {
		write(w, nil, problem(403, "未验证节点身份"))
		return
	}
	peer := r.TLS.VerifiedChains[0][0]
	s.mu.Lock()
	defer s.mu.Unlock()
	var a managementAssignment
	if authorized(s.db, peer) != nil || !time.Now().Before(peer.NotAfter) ||
		persist.Load(s.db, managementConfigKey+peer.Subject.CommonName, &a) != nil ||
		a.DirectKey != identity.Fingerprint(peer) || strconv.FormatInt(a.Config.Revision, 10) != r.Header.Get("X-HopAxis-Origin") ||
		a.Config.Direct != "" && (a.Config.Direct != "https://"+r.Host || !slices.Contains(s.trustedOrigins(), a.Config.Direct)) {
		write(w, nil, problem(403, "未确认当前地址与授权"))
		return
	}
	w.Header().Set("X-HopAxis-Nonce", nonce)
	w.WriteHeader(http.StatusNoContent)
}

type originView struct {
	Key        string   `json:"key"`
	Review     string   `json:"review"`
	Address    string   `json:"address"`
	Previous   string   `json:"previous"`
	CanRestore bool     `json:"can_restore"`
	Addresses  []string `json:"addresses"`
	State      string   `json:"state"`
	Block      string   `json:"block"`
}

func (s *Server) originReview(tx *sql.Tx, id string) (originView, error) {
	v := originView{Addresses: s.trustedOrigins(), State: "沿用启动配置"}
	n, e := s.onboardingSnapshot(tx, id)
	if e != nil {
		return v, e
	}
	v.Key = n.NodeKey
	var a managementAssignment
	if e = tgLoad(tx, managementConfigKey+id, &a); e != nil {
		return v, e
	}
	v.Review = identity.Hash(n.Review + "/" + strconv.FormatInt(a.Config.Revision, 10))
	v.Address = a.Config.Direct
	if a.DirectKey != "" && a.DirectKey == n.NodeKey {
		v.Previous = a.Previous
		v.CanRestore = v.Previous != v.Address && (v.Previous == "" || slices.Contains(v.Addresses, v.Previous))
		v.State = "等待新地址回连"
		receipt, current, e := currentManagementReceipt(tx, id)
		if e != nil {
			return v, e
		}
		if current {
			if receipt.Report.Error != "" {
				v.State = "探测失败，保留原地址并重试"
			} else {
				v.State = "已确认回连"
			}
		}
	}
	p, e := managementPolicies(tx)
	if e != nil {
		return v, e
	}
	busy, e := pendingMaintenance(tx)
	if e != nil {
		return v, e
	}
	switch {
	case n.NodeKey == "" || !n.Online || n.Issue || busy[id]:
		v.Block = "请等待已登记节点在线、维护完成并核对配置"
	case !slices.Contains(n.Drivers, spec.LifecycleFeature) || !slices.Contains(n.Drivers, spec.ManagementRelayFeature):
		v.Block = "节点需升级后才能验证管理入口"
	case slices.ContainsFunc(p.Routes, func(r spec.ManagementRelayRoute) bool { return r.Front == id || r.Node == id }):
		v.Block = "请先解除管理中继并核对直连回执"
	}
	return v, nil
}

// An older controller would not bind this direct grant to its approved
// public key. Do not let it load a live grant for a different identity.
func guardOriginRollback(db persist.DB, id, target string) error {
	if target == "v2.4.0" || updatecenter.Newer(target, "v2.4.0") {
		return nil
	}
	var a managementAssignment
	if e := tgLoad(db, managementConfigKey+id, &a); e != nil {
		return e
	}
	if a.DirectKey == "" {
		return nil
	}
	if a.Config.Direct == "" {
		receipt, e := managementReceiptFor(db, id)
		if e != nil {
			return e
		}
		if validManagementReport(a.Config, receipt.Report) && receipt.Report.Error == "" {
			return nil
		}
	}
	return problem(409, "节点 "+id+" 有专属管理入口，请先回到启动配置并确认回执")
}
func guardControllerTarget(db persist.DB, target string) error {
	if updatecenter.Newer(nodeSettingsMinimum, target) {
		if e := guardAllNodeSettings(db); e != nil {
			return e
		}
	}
	if updatecenter.Newer("v2.11.0", target) {
		p, e := readFeatures(db)
		if e != nil {
			return e
		}
		if len(p.Disabled) > 0 || len(p.Nodes) > 0 {
			return problem(409, "旧版控制器无法保留节点功能限制，请先在应用中心核对并撤销这些限制")
		}
	}
	if e := guardRollback(db, target); e != nil {
		return e
	}
	if target == "v2.4.0" || updatecenter.Newer(target, "v2.4.0") {
		return nil
	}
	cur, e := current(db)
	if e != nil {
		return e
	}
	for _, n := range cur.Catalog.Nodes {
		if e = guardOriginRollback(db, n.ID, target); e != nil {
			return e
		}
	}
	return nil
}

func guardNodeTarget(db persist.DB, id, target string, c *maintenanceChecks) error {
	if updatecenter.Newer(nodeSettingsMinimum, target) {
		v, e := loadNodeSettings(db, id)
		if e != nil {
			return e
		}
		if e = guardNodeSettings(db, id, v); e != nil {
			return e
		}
	}
	if e := checkMaintenanceVersion(db, id, target, c); e != nil {
		return e
	}
	return guardOriginRollback(db, id, target)
}

func (s *Server) assignDirect(tx *sql.Tx, id, key, address string) error {
	if key == "" || address != "" && !spec.ValidManagementEndpoint(address) {
		return problem(422, "无效的管理入口或主机身份")
	}
	p, e := managementPolicies(tx)
	if e != nil {
		return e
	}
	if slices.ContainsFunc(p.Routes, func(r spec.ManagementRelayRoute) bool { return r.Front == id || r.Node == id }) {
		return problem(409, "管理中继授权已变化")
	}
	var last managementAssignment
	if e = tgLoad(tx, managementConfigKey+id, &last); e != nil {
		return e
	}
	p.Revision++
	a := managementAssignment{DirectKey: key, Previous: last.Config.Direct, Config: spec.ManagementRelayConfig{Revision: p.Revision, Direct: address, Probe: last.Config.Probe + 1}}
	if last.DirectKey == key {
		prior, valid, err := currentManagementReceipt(tx, id)
		if err != nil {
			return err
		}
		// A failed probe never installed the proposed address. Preserve
		// the last confirmed fallback across retries and new proposals.
		if !valid || prior.Report.Error != "" {
			a.Previous = last.Previous
		}
	}
	if last.DirectKey != "" && last.DirectKey != key {
		a.Previous = ""
	}
	delete(s.managementRelays, id)
	if e = persist.Save(tx, managementPolicyKey, p); e != nil {
		return e
	}
	if e = persist.Save(tx, managementConfigKey+id, a); e != nil {
		return e
	}
	persist.Notify(tx, "task", id)
	return audit(tx, "admin", "maintenance_origin", id+" / "+address)
}
