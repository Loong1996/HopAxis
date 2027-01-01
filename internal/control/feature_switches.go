package control

import (
	"database/sql"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const featureKey = "node/feature-policy-v1"

// A deny list keeps an unconfigured installation usable. A node-level
// selection can only narrow global permissions. Local opt-outs, actual
// dependencies, customer consents and each product's own ACL are independent.
var featureNames = map[string]string{
	"support": "脱敏诊断包", "updates": "节点升级和回滚",
	"stream": "Nginx Stream", "wireguard": "托管 WireGuard", "forwardxwg": "ForwardxWG", "mimic": "Mimic",
	"ingress": "区域入站规则", "nftables": "nftables", "iptables": "iptables",
	"bbr": "BBR 调优", "bbr-persist": "BBR 开机持久化",
	"kernel-install": "安装外置内核", "kernel-upgrade": "升级和回退外置内核", "kernel-remove": "移除外置内核",
	"relay": "管理中继前置", "diagnosis": "线路诊断", "speed": "分段与整链测速", "trace": "MTR 路由报告",
	"power": "关机保护配置", "address": "换址保护配置", "fxp": "FXP 转发", "fxp-plain": "FXP V3 明文传输",
}

type featurePolicy struct {
	Revision int64               `json:"revision"`
	Disabled []string            `json:"disabled"`
	Nodes    map[string][]string `json:"nodes"`
}

func readFeatures(db persist.DB) (featurePolicy, error) {
	p := featurePolicy{Disabled: []string{}, Nodes: map[string][]string{}}
	e := tgLoad(db, featureKey, &p)
	return p, e
}

func (p featurePolicy) allow(id, key string) error {
	if featureNames[key] == "" {
		return problem(422, "未知的节点功能")
	}
	if slices.Contains(p.Disabled, key) || slices.Contains(p.Nodes[id], key) {
		return problem(403, "节点 "+id+" 的「"+featureNames[key]+"」已在应用中心的功能开关中关闭")
	}
	return nil
}

func featureCheck(db persist.DB, key string, ids ...string) error {
	p, err := readFeatures(db)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if e := p.allow(id, key); e != nil {
			return e
		}
	}
	return nil
}

func (p featurePolicy) bbr(id string, persist bool) error {
	if err := p.allow(id, "bbr"); err != nil {
		return err
	}
	if persist {
		return p.allow(id, "bbr-persist")
	}
	return nil
}

// Restrict new and modified listeners. Keeping, removing or rolling back
// existing assignments must not require enabling their driver again.
func (p featurePolicy) listeners(id string, old, next []spec.Listener) error {
	if len(p.Disabled) == 0 && len(p.Nodes[id]) == 0 {
		return nil
	}
	previous := make(map[string]spec.Listener, len(old))
	for _, l := range old {
		previous[l.ID] = l
	}
	for _, l := range next {
		if before, ok := previous[l.ID]; ok && reflect.DeepEqual(before, l) {
			continue
		}
		check := func(key string) error { return p.allow(id, key) }
		switch l.Driver {
		case "nftables", "iptables", "nftables-managed", "iptables-managed":
			if err := check(strings.TrimSuffix(l.Driver, "-managed")); err != nil {
				return err
			}
		}
		if l.Stream != nil || l.Driver == "nginx" {
			if err := check("stream"); err != nil {
				return err
			}
		}
		if l.WireGuard != "" {
			if err := check("wireguard"); err != nil {
				return err
			}
		}
		if spec.FXPDriver(l.Driver) {
			if err := check("fxp"); err != nil {
				return err
			}
			if l.FXP != nil && (l.FXP.V3Transport == "http" || l.FXP.V3Transport == "ws") {
				if err := check("fxp-plain"); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type featureView struct {
	featurePolicy
	Review string `json:"review"`
}

func featureSettings(db persist.DB) (featureView, snapshot, error) {
	p, err := readFeatures(db)
	if err != nil {
		return featureView{}, snapshot{}, err
	}
	cur, err := current(db)
	if err != nil {
		return featureView{}, snapshot{}, err
	}
	return featureView{p, packageHash([]any{p, cur.Revision})}, cur, nil
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /features", func(r *http.Request) (any, error) {
			if !s.primaryAdmin(r) {
				return nil, problem(403, "仅主管理员可查看功能开关")
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			v, _, e := featureSettings(s.db)
			return v, e
		})
		s.adminRoute(m, "POST /features", s.changeFeatures)
	}})
}

func (s *Server) changeFeatures(r *http.Request) (any, error) {
	var c struct {
		lifecycleApproval
		Review   string   `json:"review"`
		Node     *string  `json:"node"`
		Disabled []string `json:"disabled"`
	}
	if e := decode(r, &c); e != nil {
		return nil, e
	}
	if c.Node == nil || c.Disabled == nil || len(c.Disabled) > len(featureNames) {
		return nil, problem(422, "请选择作用范围并核对功能列表")
	}
	slices.Sort(c.Disabled)
	for i, k := range c.Disabled {
		if featureNames[k] == "" || i > 0 && k == c.Disabled[i-1] {
			return nil, problem(422, "存在未知或重复的功能")
		}
	}
	var result featureView
	e := s.approveLifecycle(r, c.lifecycleApproval, func(tx *sql.Tx) error {
		v, cur, e := featureSettings(tx)
		if e != nil {
			return e
		}
		if v.Review != c.Review {
			return problem(409, "目录或功能授权已经变化，请刷新后再确认")
		}
		id := *c.Node
		scope := "global"
		if id == "" {
			v.Disabled = c.Disabled
		} else {
			if _, ok := getNode(cur.Catalog, id); !ok {
				return problem(404, "未找到节点")
			}
			scope = "node/" + id
			if len(c.Disabled) == 0 {
				delete(v.Nodes, id)
			} else {
				if v.Nodes == nil {
					v.Nodes = map[string][]string{}
				}
				v.Nodes[id] = c.Disabled
			}
		}
		// Discard obsolete overrides for deleted node IDs on the next edit.
		live := make(map[string]bool, len(cur.Catalog.Nodes))
		for _, n := range cur.Catalog.Nodes {
			live[n.ID] = true
		}
		for id := range v.Nodes {
			if !live[id] {
				delete(v.Nodes, id)
			}
		}
		v.Revision++
		if e = persist.Save(tx, featureKey, v.featurePolicy); e != nil {
			return e
		}
		if e = audit(tx, "admin", "features.change", scope+" disabled=["+strings.Join(c.Disabled, ",")+"]"); e != nil {
			return e
		}
		v.Review = packageHash([]any{v.featurePolicy, cur.Revision})
		result = v
		return nil
	})
	if e != nil {
		return nil, e
	}
	return result, nil
}
