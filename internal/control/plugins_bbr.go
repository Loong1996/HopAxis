package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Short-lived checks are tied to the enrolled certificate. Re-enrolling the
// same inventory ID cannot inherit a preview or a saved recovery target.
const bbrChecksKey = "plugin.bbr.checks"

type bbrCheck struct {
	Receipt             spec.PluginReceipt
	Certificate, Proof  string
	Until, ConfirmUntil int64
	Pending             bool
}

func bbrChecks(tx *sql.Tx) (map[string]bbrCheck, error) {
	checks := map[string]bbrCheck{}
	if err := persist.Load(tx, bbrChecksKey, &checks); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	now := time.Now().Unix()
	for id, c := range checks {
		if c.Until <= now {
			delete(checks, id)
		}
	}
	return checks, nil
}

func clearBBRChecks(tx *sql.Tx, node string) error {
	checks, e := bbrChecks(tx)
	if e != nil {
		return e
	}
	for id, check := range checks {
		if node != "" && id != node {
			continue
		}
		if check.Pending {
			return problem(409, "请等待已确认的参数变更返回结果或过期，再管理插件")
		}
		delete(checks, id)
	}
	return persist.Save(tx, bbrChecksKey, checks)
}

func beginBBRCheck(tx *sql.Tx, c spec.PluginCommand) error {
	checks, e := bbrChecks(tx)
	if e != nil {
		return e
	}
	delete(checks, c.Node)
	if plugins.IsWrite(c.Action) {
		checks[c.Node] = bbrCheck{Pending: true, Until: c.Expires.Unix()}
	}
	return persist.Save(tx, bbrChecksKey, checks)
}

func endBBRCheck(tx *sql.Tx, node string, r spec.PluginReceipt) error {
	checks, e := bbrChecks(tx)
	if e != nil {
		return e
	}
	delete(checks, node)
	if r.Error == "" && r.Current != nil {
		var cert string
		if e = tx.QueryRow("SELECT cert FROM nodes WHERE id=?", node).Scan(&cert); e != nil {
			return e
		}
		checks[node] = bbrCheck{Receipt: r, Certificate: identity.Hash(cert), Until: time.Now().Add(5 * time.Minute).Unix()}
	}
	return persist.Save(tx, bbrChecksKey, checks)
}

func checkedBBR(tx *sql.Tx, node string) (map[string]bbrCheck, bbrCheck, error) {
	checks, e := bbrChecks(tx)
	if e != nil {
		return nil, bbrCheck{}, e
	}
	check := checks[node]
	var cert string
	if e = tx.QueryRow("SELECT cert FROM nodes WHERE id=?", node).Scan(&cert); e != nil {
		return nil, bbrCheck{}, e
	}
	if check.Receipt.Current == nil || check.Certificate != identity.Hash(cert) {
		return nil, bbrCheck{}, problem(409, "请先检查该节点的当前参数，检查结果有效期为 5 分钟")
	}
	return checks, check, nil
}

type bbrRequest struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
	Node   string `json:"node"`
	Action string `json:"action"`
}

type bbrPreview struct {
	bbrRequest
	Current      spec.BBRParameters `json:"current"`
	Target       spec.BBRParameters `json:"target"`
	BBR          *spec.BBRStatus    `json:"bbr,omitempty"`
	Confirmation string             `json:"confirmation"`
	Expires      int64              `json:"expires"`
}

func pluginSession(r *http.Request) string {
	cookie, err := r.Cookie(cookieName)
	if err != nil || cookie.Value == "" || r.Header.Get("Authorization") != "" {
		return ""
	}
	return identity.Hash(cookie.Value)
}

// Bind the two requests to the same administrator, observation and exact
// change. Only a digest of the random one-use confirmation is stored.
func (p bbrPreview) proof(session string) string {
	b, _ := json.Marshal(p)
	return identity.Hash(session + string(b))
}

func bbrWriteManifest(digest string) bool {
	return digest == plugins.Builtin().SHA256 || digest == plugins.LegacyBBRDigest
}

func (s *Server) prepareBBR(req bbrRequest, session string) (bbrPreview, error) {
	p := bbrPreview{bbrRequest: req}
	if session == "" || req.ID != plugins.BuiltinID || !plugins.IsWrite(req.Action) || !bbrWriteManifest(req.SHA256) {
		return p, problem(403, "只允许管理员确认内置 BBR 插件的参数变更")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	plans, e := list[pluginPlan](s.db, "SELECT body FROM plugin_plans ORDER BY plugin,node")
	if e != nil {
		return p, e
	}
	err := s.db.Update(func(tx *sql.Tx) error {
		item, e := installedPlugin(tx, req.ID)
		if e != nil {
			return e
		}
		if !item.Enabled || item.SHA256 != req.SHA256 || !slices.Contains(item.Actions, req.Action) {
			return problem(409, "请更新并启用内置 BBR 插件")
		}
		n, e := status(tx, req.Node)
		if e != nil {
			return e
		}
		if !n.Online || n.Diverged || !slices.Contains(n.Drivers, spec.PluginBBRWrite) || !slices.Contains(n.Drivers, spec.PluginFeature) {
			return problem(409, "请选择已授权写入且具备系统权限的在线节点")
		}
		now := time.Now()
		checks, check, e := checkedBBR(tx, req.Node)
		if e != nil {
			return e
		}
		r := check.Receipt
		if !plugins.ValidBBR(*r.Current) {
			return problem(409, "原算法或队列不在恢复白名单内，保持只读")
		}
		p.Current, p.BBR = *r.Current, r.BBR
		probe := req.SHA256 == plugins.Builtin().SHA256 && slices.Contains(n.Drivers, spec.PluginBBRFeature)
		if probe != (p.BBR != nil) {
			return problem(409, "节点参数能力已变化，请重新检查")
		}
		if req.Action == spec.PluginRestore {
			if r.Original == nil {
				return problem(409, "该节点没有可恢复的原参数")
			}
			p.Target = *r.Original
		} else {
			if r.Recovery {
				return problem(409, "上次变更未完成，请先恢复原参数")
			}
			index := slices.IndexFunc(plans, func(plan pluginPlan) bool { return plan.Plugin == req.ID && plan.Node == req.Node })
			if index < 0 {
				return problem(409, "请先为该节点核对并保存参数方案")
			}
			p.Target = plans[index].Target
		}
		if (plugins.AdvancedBBR(&p.Target) || plugins.AdvancedReceipt(r)) && !slices.Contains(n.Drivers, spec.PluginBBRAdvanced) {
			return problem(409, "节点扩展能力已变化，请重新检查")
		}
		if plugins.ExtendedBBR(p.Target) && !probe {
			return problem(409, "请先升级内置 BBR 插件和节点，再重新检查")
		}
		if err := plugins.CheckBBRTarget(p.Current, p.Target, p.BBR, req.Action == spec.PluginRestore); err != nil {
			return problem(409, err.Error())
		}
		if req.Action == spec.PluginApply && plugins.BBRRuntime(p.Current, p.Target) == p.Current &&
			(!p.Target.Persist || p.BBR.Stored != nil && *p.BBR.Stored == p.Target) {
			return problem(409, "节点参数已符合方案")
		}
		if !plugins.ValidBBR(p.Target) || !slices.Contains(r.Available, p.Target.Algorithm) || !slices.Contains(r.Available, p.Current.Algorithm) {
			return problem(409, "目标或恢复参数不可用，请重新检查")
		}
		p.Confirmation = identity.Random()
		p.Expires = min(now.Add(90*time.Second).Unix(), check.Until)
		check.Proof, check.ConfirmUntil = p.proof(session), p.Expires
		checks[req.Node] = check
		if e = persist.Save(tx, bbrChecksKey, checks); e != nil {
			return e
		}
		target, _ := json.Marshal(p.Target)
		return audit(tx, "admin", "plugin_prepare", p.Node+" "+p.Action+" "+string(target))
	})
	return p, err
}

// The caller consumes the observation and inserts the job in this same
// transaction. A rollback therefore cannot leave a runnable half-approved job.
func confirmBBR(tx *sql.Tx, req pluginAction) (*spec.BBRApproval, error) {
	invalid := problem(409, "确认已失效或参数发生变化，请重新核对节点与参数")
	if req.session == "" || req.Confirmation == "" || len(req.Confirmation) > 80 || req.ConfirmNode != req.Node || req.ID != plugins.BuiltinID || req.Target == nil || req.ConfirmPersist != req.Target.Persist {
		return nil, invalid
	}
	p := bbrPreview{bbrRequest: bbrRequest{ID: req.ID, Node: req.Node, Action: req.Action, SHA256: req.SHA256}, Confirmation: req.Confirmation, Target: *req.Target}
	_, check, err := checkedBBR(tx, req.Node)
	if err != nil {
		return nil, err
	}
	p.Current, p.Expires, p.BBR = *check.Receipt.Current, check.ConfirmUntil, check.Receipt.BBR
	if p.Expires <= time.Now().Unix() || !identity.Matches(check.Proof, p.proof(req.session)) {
		return nil, invalid
	}
	approval := &spec.BBRApproval{Expected: p.Current, Confirmed: true, Digest: req.SHA256}
	if p.Target.Persist {
		if p.BBR == nil || p.BBR.ConfigHash == "" {
			return nil, invalid
		}
		approval.ConfigHash = p.BBR.ConfigHash
	}
	return approval, nil
}
