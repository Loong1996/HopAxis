package control

import (
	"crypto"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type pluginAction struct {
	Quick          string              `json:"quick,omitempty"`
	TuningText     string              `json:"tuning_text,omitempty"`
	Source         string              `json:"source,omitempty"`
	ID             string              `json:"id"`
	SHA256         string              `json:"sha256"`
	Node           string              `json:"node"`
	Action         string              `json:"action"`
	Target         *spec.BBRParameters `json:"target,omitempty"`
	Confirmation   string              `json:"confirmation,omitempty"`
	ConfirmNode    string              `json:"confirm_node,omitempty"`
	ConfirmPersist bool                `json:"confirm_persist,omitempty"`
	session        string
}

type pluginPlan struct {
	Plugin string             `json:"plugin"`
	Node   string             `json:"node"`
	Target spec.BBRParameters `json:"target"`
	At     time.Time          `json:"at"`
}

func (s *Server) queuePlugin(req pluginAction) (spec.PluginCommand, error) {
	var c spec.PluginCommand
	if req.Quick != "" && req.Action != spec.PluginApply {
		return c, problem(422, "快速方案仅适用于开启 BBR")
	}
	if req.TuningText != "" {
		if req.ID != plugins.BuiltinID || req.SHA256 != plugins.Builtin().SHA256 || req.Target == nil || req.Action != spec.PluginPlan {
			return c, problem(422, "仅内置 BBR 保存方案时可用扩展文本")
		}
		parsed, e := plugins.ParseBBRText(*req.Target, req.TuningText)
		if e != nil {
			return c, problem(422, e.Error())
		}
		req.Target = &parsed
	}
	if err := plugins.ValidateAction(req.Action, req.Target); err != nil {
		return c, problem(422, err.Error())
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.db.Update(func(tx *sql.Tx) error {
		item, e := installedPlugin(tx, req.ID)
		if e != nil {
			return e
		}
		if !item.Enabled || item.SHA256 != req.SHA256 || !slices.Contains(item.Actions, req.Action) ||
			(req.Source != "" || item.extended()) && req.Source != item.Source {
			return problem(409, "请检查插件版本、启用状态和已授权动作")
		}
		if e = s.checkPluginRuntime(tx, item); e != nil {
			return e
		}
		n, e := status(tx, req.Node)
		if e != nil {
			return e
		}
		if !n.Online || n.Diverged || !slices.Contains(n.Drivers, spec.PluginFeature) {
			return problem(409, "请选择有插件能力且版本同步的在线节点")
		}
		now := time.Now().UTC()
		if _, e = tx.Exec("UPDATE plugin_jobs SET status='expired' WHERE status='pending' AND expires<=?", now.Unix()); e != nil {
			return e
		}
		c = spec.PluginCommand{ID: identity.Random(), Node: req.Node, Action: req.Action, Target: req.Target, Expires: now.Add(5 * time.Minute).Truncate(time.Second)}
		builtin := item.ID == plugins.BuiltinID && bbrWriteManifest(item.SHA256)
		c.BBRProbe = builtin && item.SHA256 == plugins.Builtin().SHA256 && slices.Contains(n.Drivers, spec.PluginBBRFeature)
		c.BBRAdvanced = c.BBRProbe && slices.Contains(n.Drivers, spec.PluginBBRAdvanced)
		if plugins.AdvancedBBR(req.Target) && !c.BBRAdvanced {
			return problem(409, "请先升级支持扩展文本参数的节点")
		}
		if req.Target != nil && plugins.ExtendedBBR(*req.Target) && !c.BBRProbe {
			return problem(409, "扩展参数仅适用于新版内置 BBR 插件和支持该功能的节点，请先升级")
		}
		host := plugins.BBRHost(n.Drivers)
		if builtin && host == spec.PluginBBRUnavailable {
			return problem(409, "未连接到 BBR 宿主机服务，请先检查本机服务")
		}
		if plugins.IsWrite(req.Action) {
			if !slices.Contains(n.Drivers, spec.PluginBBRWrite) {
				return problem(409, "节点未在本机授权 BBR 参数写入或没有权限")
			}
			if c.Approval, e = confirmBBR(tx, req, host); e != nil {
				return e
			}
			if c.Approval.KernelRequest && !slices.Contains(n.Drivers, spec.PluginBBRAuto) {
				return problem(409, "节点内核能力已变化，请重新检查")
			}
			c.Expires = now.Add(time.Minute).Truncate(time.Second)
		}
		if builtin {
			c.IncludeBackup = true
			if plugins.IsWrite(c.Action) && !plugins.ValidApproval(c) {
				return problem(409, "BBR 授权或节点能力已变化，请重新检查")
			}
			if host != "" {
				if !c.BBRProbe || s.tls == nil || len(s.tls.Certificates) == 0 {
					return problem(409, "宿主机操作需要新版内置插件和控制器签名")
				}
				key, _ := s.tls.Certificates[0].PrivateKey.(crypto.Signer)
				if err := plugins.SignBBRHost(&c, host, key); err != nil {
					return problem(409, "无法签发宿主机 BBR 任务，请检查控制器证书")
				}
			}
			if e = beginBBRCheck(tx, c); e != nil {
				return e
			}
		}
		raw, e := json.Marshal(c)
		if e != nil {
			return e
		}
		res, e := tx.Exec(`INSERT INTO plugin_jobs(id,node,plugin,digest,status,created,expires,command)
  VALUES(?,?,?,?,'pending',?,?,?) ON CONFLICT DO NOTHING`, c.ID, c.Node, item.ID, item.SHA256, now.Unix(), c.Expires.Unix(), raw)
		if e != nil {
			return e
		}
		count, e := res.RowsAffected()
		if e != nil {
			return e
		}
		if count != 1 {
			return problem(409, "该节点已有待执行的插件任务")
		}
		persist.Notify(tx, "task", c.Node)
		return audit(tx, "admin", "plugin_queue", item.reference()+" "+c.Node+" "+c.Action+" "+c.ID)
	})
	// The signed command is only sent on the node's mTLS connection.
	c.Host = nil
	return c, err
}

// pluginExchange runs inside the authenticated node's existing transaction.
// Receipts can be repeated after a lost response. Only a currently pending
// job bound to this node and exact installed version can commit a plan.
func pluginExchange(tx *sql.Tx, id string, r *spec.PluginReceipt, ready bool) (*spec.PluginReply, error) {
	var reply spec.PluginReply
	if r != nil {
		if len(r.ID) == 0 || len(r.ID) > 80 {
			return nil, problem(400, "插件回执标识无效")
		}
		reply.Ack = r.ID
	}
	var raw []byte
	var plugin, digest string
	err := tx.QueryRow("SELECT plugin,digest,command FROM plugin_jobs WHERE node=? AND status='pending'", id).Scan(&plugin, &digest, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		if r != nil {
			return &reply, nil
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c spec.PluginCommand
	if err = json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	var result []byte
	state := ""
	item, e := installedPlugin(tx, plugin)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return nil, e
	}
	switch {
	case !now.Before(c.Expires):
		state = "expired"
	case !item.Enabled || item.SHA256 != digest || c.Node != id || !validPluginActionGrant(tx, item, c) || plugins.ValidateAction(c.Action, c.Target) != nil ||
		plugins.IsWrite(c.Action) && (!plugins.ValidApproval(c) || c.Approval.Digest != digest || plugin != plugins.BuiltinID):
		state = "cancelled"
	case r != nil && r.ID == c.ID:
		if c.BBRProbe && r.BBR == nil && r.Error == "" {
			// A downgraded node may silently ignore options in a pending plan.
			r = &spec.PluginReceipt{ID: c.ID, Error: "节点未核验扩展参数，请升级节点并重新检查"}
		}
		if err = plugins.CheckReceipt(c, *r); err != nil {
			return nil, problem(400, err.Error())
		}
		result, err = json.Marshal(r)
		if err != nil {
			return nil, err
		}
		state = "succeeded"
		if r.Error != "" {
			state = "failed"
		}
		if plugin == plugins.BuiltinID && c.IncludeBackup {
			if err = endBBRCheck(tx, id, *r, c.Host); err != nil {
				return nil, err
			}
		}
		if state == "succeeded" && c.Action == spec.PluginPlan {
			b, err := json.Marshal(pluginPlan{Plugin: plugin, Node: id, Target: *c.Target, At: now})
			if err != nil {
				return nil, err
			}
			if _, err = tx.Exec(`INSERT INTO plugin_plans(plugin,node,body) VALUES(?,?,?)
    ON CONFLICT(plugin,node) DO UPDATE SET body=excluded.body`, plugin, id, b); err != nil {
				return nil, err
			}
		}
	default:
		if ready && (plugins.IsWrite(c.Action) || c.BBRProbe) {
			st, err := status(tx, id)
			if err != nil {
				return nil, err
			}
			binding := ""
			if c.Host != nil {
				binding = c.Host.Instance
			}
			ready = (c.Approval == nil || !c.Approval.KernelRequest || slices.Contains(st.Drivers, spec.PluginBBRAuto)) && (!c.IncludeBackup || plugins.BBRHost(st.Drivers) == binding) && (!plugins.IsWrite(c.Action) || slices.Contains(st.Drivers, spec.PluginBBRWrite)) &&
				(!c.BBRProbe || slices.Contains(st.Drivers, spec.PluginBBRFeature)) && (!c.BBRAdvanced || slices.Contains(st.Drivers, spec.PluginBBRAdvanced))
		}
		if ready {
			reply.Command = &c
		}
		if reply.Command == nil && r == nil {
			return nil, nil
		}
		return &reply, nil
	}
	if _, err = tx.Exec("UPDATE plugin_jobs SET status=?,receipt=? WHERE id=? AND node=? AND status='pending'", state, result, c.ID, id); err != nil {
		return nil, err
	}
	if err = audit(tx, id, "plugin_"+state, plugin+" "+c.Action+" "+c.ID); err != nil {
		return nil, err
	}
	if r == nil {
		return nil, nil
	}
	return &reply, nil
}
