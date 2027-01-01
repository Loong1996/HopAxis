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
	Host                string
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

func endBBRCheck(tx *sql.Tx, node string, r spec.PluginReceipt, host *spec.BBRHostProof) error {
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
		var binding string
		if host != nil {
			binding = host.Instance
		}
		checks[node] = bbrCheck{Host: binding, Receipt: r, Certificate: identity.Hash(cert), Until: time.Now().Add(5 * time.Minute).Unix()}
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
	Observation string `json:"observation,omitempty"`
	Quick       string `json:"quick,omitempty"`
	ID          string `json:"id"`
	SHA256      string `json:"sha256"`
	Node        string `json:"node"`
	Action      string `json:"action"`
}

type bbrPreview struct {
	bbrRequest
	KernelRequest bool               `json:"kernel_request,omitempty"`
	Host          string             `json:"host,omitempty"`
	Current       spec.BBRParameters `json:"current"`
	Target        spec.BBRParameters `json:"target"`
	BBR           *spec.BBRStatus    `json:"bbr,omitempty"`
	Confirmation  string             `json:"confirmation"`
	Expires       int64              `json:"expires"`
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
	if (req.Quick == "") != (req.Observation == "") || len(req.Observation) > 80 {
		return p, problem(422, "快速变更需绑定本次检查")
	}
	if req.Quick != "" && (req.Action != spec.PluginApply || req.SHA256 != plugins.Builtin().SHA256 || (req.Quick != "runtime" && req.Quick != "persist")) {
		return p, problem(422, "快速开启仅支持新版内置 BBR 的运行或持久方案")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
		if binding := plugins.BBRHost(n.Drivers); binding != check.Host || binding == spec.PluginBBRUnavailable {
			return problem(409, "节点的 BBR 执行环境已改变，请重新检查")
		}
		if req.Observation != "" && req.Observation != check.Receipt.ID {
			return problem(409, "检查结果已更换，请重新选择节点")
		}
		p.Host = check.Host
		r := check.Receipt
		if !plugins.ValidBBRBaseline(*r.Current) || r.Current.Qdisc == "pfifo_fast" && !slices.Contains(n.Drivers, spec.PluginBBRAuto) {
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
			if req.Quick != "" {
				if !probe {
					return problem(409, "请先升级节点并重新检查 BBR")
				}
				if req.Quick == "persist" && p.BBR.Stored != nil {
					// Retain owned optional startup values. Never silently reset an
					// independently tuned runtime value from the stored file.
					p.Target = *p.BBR.Stored
					p.Target.Algorithm, p.Target.Qdisc = p.Current.Algorithm, p.Current.Qdisc
					if plugins.BBRRuntime(p.Current, p.Target) != p.Current {
						return problem(409, "启动文件与当前扩展参数不同，请选择仅本次运行或手动核对方案")
					}
				}
				p.Target.Algorithm, p.Target.Qdisc, p.Target.Persist = "bbr", "fq", req.Quick == "persist"
			} else {
				plans, err := list[pluginPlan](tx, "SELECT body FROM plugin_plans ORDER BY plugin,node")
				if err != nil {
					return err
				}
				index := slices.IndexFunc(plans, func(plan pluginPlan) bool { return plan.Plugin == req.ID && plan.Node == req.Node })
				if index < 0 {
					return problem(409, "请先为该节点核对并保存参数方案")
				}
				p.Target = plans[index].Target
			}
		}
		if (plugins.AdvancedBBR(&p.Target) || plugins.AdvancedReceipt(r)) && !slices.Contains(n.Drivers, spec.PluginBBRAdvanced) {
			return problem(409, "节点扩展能力已变化，请重新检查")
		}
		if plugins.ExtendedBBR(p.Target) && !probe {
			return problem(409, "请先升级内置 BBR 插件和节点，再重新检查")
		}
		if req.Action == spec.PluginApply {
			f, e := readFeatures(tx)
			if e != nil {
				return e
			}
			if e = f.bbr(req.Node, p.Target.Persist); e != nil {
				return e
			}
		}
		if err := plugins.CheckBBRTarget(p.Current, p.Target, p.BBR, req.Action == spec.PluginRestore); err != nil {
			return problem(409, err.Error())
		}
		if req.Action == spec.PluginApply && plugins.BBRRuntime(p.Current, p.Target) == p.Current &&
			(!p.Target.Persist || p.BBR.Stored != nil && *p.BBR.Stored == p.Target) {
			return problem(409, "节点参数已符合方案")
		}
		p.KernelRequest = req.Quick != "" && !slices.Contains(r.Available, "bbr") && slices.Contains(n.Drivers, spec.PluginBBRAuto)
		if plugins.ValidateAction(req.Action, &p.Target) != nil || !p.KernelRequest && !slices.Contains(r.Available, p.Target.Algorithm) || !slices.Contains(r.Available, p.Current.Algorithm) {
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
func confirmBBR(tx *sql.Tx, req pluginAction, binding string) (*spec.BBRApproval, error) {
	invalid := problem(409, "确认已失效或参数发生变化，请重新核对节点与参数")
	if req.session == "" || req.Confirmation == "" || len(req.Confirmation) > 80 || req.ConfirmNode != req.Node || req.ID != plugins.BuiltinID || req.Target == nil || req.ConfirmPersist != req.Target.Persist {
		return nil, invalid
	}
	p := bbrPreview{Host: binding, bbrRequest: bbrRequest{Quick: req.Quick, ID: req.ID, Node: req.Node, Action: req.Action, SHA256: req.SHA256}, Confirmation: req.Confirmation, Target: *req.Target}
	_, check, err := checkedBBR(tx, req.Node)
	if err != nil {
		return nil, err
	}
	if req.Quick != "" {
		p.Observation = check.Receipt.ID
	}
	p.Current, p.Expires, p.BBR = *check.Receipt.Current, check.ConfirmUntil, check.Receipt.BBR
	p.KernelRequest = req.Quick != "" && !slices.Contains(check.Receipt.Available, "bbr")
	if check.Host != binding || p.Expires <= time.Now().Unix() || !identity.Matches(check.Proof, p.proof(req.session)) {
		return nil, invalid
	}
	if req.Action == spec.PluginApply {
		f, e := readFeatures(tx)
		if e != nil {
			return nil, e
		}
		if e = f.bbr(req.Node, p.Target.Persist); e != nil {
			return nil, e
		}
	}
	approval := &spec.BBRApproval{KernelRequest: p.KernelRequest, Expected: p.Current, Confirmed: true, Digest: req.SHA256}
	if p.Target.Persist {
		if p.BBR == nil || p.BBR.ConfigHash == "" {
			return nil, invalid
		}
		approval.ConfigHash = p.BBR.ConfigHash
	}
	return approval, nil
}

// Poll just the selected job. Do not repeatedly transmit the entire plugin
// catalog, signed manifests or the last hundred receipts during a heartbeat.
func (s *Server) bbrTaskState(id string) (any, error) {
	if id == "" || len(id) > 80 {
		return nil, problem(400, "无效的 BBR 任务")
	}
	var row struct {
		Status  string `json:"status"`
		Startup string `json:"startup,omitempty"`
		Error   string `json:"error,omitempty"`
	}
	var until int64
	var raw []byte
	err := s.db.QueryRow("SELECT status,expires,receipt FROM plugin_jobs WHERE id=? AND plugin=?", id, plugins.BuiltinID).Scan(&row.Status, &until, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, problem(404, "未找到该 BBR 任务")
	}
	if err != nil {
		return nil, err
	}
	if row.Status == "pending" && until <= time.Now().Unix() {
		row.Status = "expired"
	}
	if len(raw) > 0 {
		var r spec.PluginReceipt
		if err = json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		row.Error = r.Error
		if r.BBR != nil {
			row.Startup = r.BBR.State
		}
	}
	return row, nil
}
