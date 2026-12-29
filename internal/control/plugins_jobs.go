package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type pluginAction struct {
	ID           string              `json:"id"`
	SHA256       string              `json:"sha256"`
	Node         string              `json:"node"`
	Action       string              `json:"action"`
	Target       *spec.BBRParameters `json:"target,omitempty"`
	Confirmation string              `json:"confirmation,omitempty"`
	ConfirmNode  string              `json:"confirm_node,omitempty"`
	session      string
}

type pluginPlan struct {
	Plugin string             `json:"plugin"`
	Node   string             `json:"node"`
	Target spec.BBRParameters `json:"target"`
	At     time.Time          `json:"at"`
}

func (s *Server) queuePlugin(req pluginAction) (spec.PluginCommand, error) {
	var c spec.PluginCommand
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
		if !item.Enabled || item.SHA256 != req.SHA256 || !slices.Contains(item.Actions, req.Action) {
			return problem(409, "请检查插件版本、启用状态和已授权动作")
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
		if plugins.IsWrite(req.Action) {
			if !slices.Contains(n.Drivers, spec.PluginBBRWrite) {
				return problem(409, "节点未在本机授权 BBR 参数写入或没有权限")
			}
			if c.Approval, e = confirmBBR(tx, req); e != nil {
				return e
			}
			c.Expires = now.Add(time.Minute).Truncate(time.Second)
		}
		if item.ID == plugins.BuiltinID && item.SHA256 == plugins.Builtin().SHA256 {
			c.IncludeBackup = true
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
		return audit(tx, "admin", "plugin_queue", item.reference()+" "+c.Node+" "+c.Action+" "+c.ID)
	})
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
	case !item.Enabled || item.SHA256 != digest || c.Node != id || !slices.Contains(item.Actions, c.Action) || plugins.ValidateAction(c.Action, c.Target) != nil ||
		plugins.IsWrite(c.Action) && (!plugins.ValidApproval(c) || c.Approval.Digest != digest || plugin != plugins.BuiltinID):
		state = "cancelled"
	case r != nil && r.ID == c.ID:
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
			if err = endBBRCheck(tx, id, *r); err != nil {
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
		if ready && plugins.IsWrite(c.Action) {
			st, err := status(tx, id)
			if err != nil {
				return nil, err
			}
			ready = slices.Contains(st.Drivers, spec.PluginBBRWrite)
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
