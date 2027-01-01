package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/sshinstall"
)

const repairAction = "repair-exec"

type repairView struct {
	Node    string             `json:"node"`
	Version string             `json:"version"`
	Review  string             `json:"review"`
	State   string             `json:"state"`
	Command string             `json:"command,omitempty"`
	Targets []sshinstall.Grant `json:"targets,omitempty"`
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /maintenance/preflight/{id}", func(r *http.Request) (any, error) {
			if !s.primaryAdmin(r) {
				return nil, problem(403, "仅主管理员可核对升级环境")
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.reviewRepair(s.db, r.PathValue("id"))
		})
		s.adminRoute(m, "POST /maintenance/preflight/{id}", s.repairUpdates)
	}})
}

func (s *Server) reviewRepair(db persist.DB, id string) (repairView, error) {
	var v repairView
	if err := featureCheck(db, "updates", id); err != nil {
		return v, err
	}
	if !sshinstall.ValidID(id) {
		return v, problem(400, "节点 ID 无效")
	}
	st, e := status(db, id)
	if e != nil {
		return v, e
	}
	if !st.Enrolled || !st.Online || st.Diverged || st.Update != nil && st.Update.Busy || !slices.Contains(st.Drivers, "maint-v1") {
		return v, problem(409, "请先等待节点在线、版本一致且没有升级任务")
	}
	key, e := streamPeerID(db, id)
	if e != nil || key == "" {
		return v, problem(409, "节点身份尚未确认")
	}
	v.Node, v.Version, v.State = id, st.Version, "legacy"
	for _, tag := range st.Drivers {
		if check, ok := strings.CutPrefix(tag, "upgrade-check-"); ok && slices.Contains([]string{"ok", "noexec", "space", "permission", "arch", "busy", "record", "unsupported"}, check) {
			v.State = check
		}
	}
	if slices.Contains(st.Drivers, "docker-updates-v1") {
		v.State = "image"
	} else if !slices.Contains(st.Drivers, "updates-v1") {
		v.State = "disabled"
	}
	if (v.State == "legacy" || v.State == "noexec" || v.State == "permission") && !slices.Contains(st.Drivers, "upgrade-container") {
		if script, e := sshinstall.RepairScript(id, s.fingerprint, st.Version); e == nil {
			v.Command = "sh <<'HOPAXIS_EXEC'\n" + script + "HOPAXIS_EXEC"
			if p, err := s.sshPolicy(); err == nil {
				for _, g := range p.Hosts {
					if g.Node == id && !g.JumpOnly {
						v.Targets = append(v.Targets, g)
					}
				}
			}
		}
	}
	v.Review = packageHash([]any{v, key, s.remote.policy, s.setting("ssh").Revision})
	return v, nil
}

func (s *Server) repairUpdates(r *http.Request) (any, error) {
	var in struct {
		lifecycleApproval
		Target      string                 `json:"target"`
		Review      string                 `json:"review"`
		Credentials sshinstall.Credentials `json:"credentials"`
	}
	if e := decode(r, &in); e != nil {
		return nil, e
	}
	id := r.PathValue("id")
	var v repairView
	var pol sshinstall.Policy
	task := identity.Random()
	select {
	case s.remote.slots <- struct{}{}:
		defer func() { <-s.remote.slots }()
	default:
		return nil, problem(409, "有其他 SSH 任务正在执行")
	}
	err := s.approveLifecycle(r, in.lifecycleApproval, func(tx *sql.Tx) error {
		var e error
		v, e = s.reviewRepair(tx, id)
		if e != nil {
			return e
		}
		if v.Review != in.Review || v.Command == "" || !slices.ContainsFunc(v.Targets, func(g sshinstall.Grant) bool { return g.ID == in.Target && in.Credentials.Valid(g.Jump != "") }) {
			return problem(409, "请核对本机绑定的 SSH 授权与凭据，重新预检")
		}
		pol, e = s.sshPolicy()
		if e != nil {
			return e
		}
		if err := requireNoSSH(tx, id); err != nil {
			return err
		}
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != "" {
			return problem(409, "请等待配置变更完成")
		}
		if _, e = tx.Exec("UPDATE maintenance SET request=NULL,status='expired' WHERE status='pending' AND expires<=?", time.Now().Unix()); e != nil {
			return e
		}
		now := time.Now().UTC()
		t := spec.Maintenance{ID: task, Node: id, Action: repairAction, Version: v.Version, Created: now, Expires: now.Add(3 * time.Minute)}
		raw, _ := json.Marshal(t)
		if _, e = tx.Exec("INSERT INTO maintenance(id,node,action,version,created,expires,status,request) VALUES(?,?,?,?,?,?,'pending',?)", t.ID, id, t.Action, t.Version, now.Unix(), t.Expires.Unix(), raw); e != nil {
			return problem(409, "请等待原节点维护任务结束")
		}
		return audit(tx, "admin", "maintenance.repair.start", id)
	})
	if err != nil {
		return nil, err
	}
	// Do not hold a database lock or the controller mutex across SSH or restart.
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	conn, err := sshinstall.Connect(ctx, pol, in.Target, in.Credentials)
	in.Credentials = sshinstall.Credentials{}
	var detail string
	if err == nil {
		defer conn.Close()
		if !s.primaryAdmin(r) {
			err = problem(403, "会话已过期")
		} else {
			s.mu.Lock()
			fresh, e := s.reviewRepair(s.db, id)
			s.mu.Unlock()
			if e != nil || fresh.Review != v.Review {
				err = problem(409, "身份或授权变化")
			} else {
				detail, err = conn.RepairUpdates(id, s.fingerprint, v.Version)
			}
		}
	}
	state := "succeeded"
	if err != nil {
		state = "failed"
		detail = "未能确认修复，请核对 SSH 指纹、主机凭据和心跳，或在原机执行预检中的指令。"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.db.Update(func(tx *sql.Tx) error {
		_, e := tx.Exec("UPDATE maintenance SET request=NULL,status=?,result=? WHERE id=? AND node=? AND status='pending'", state, detail, task, id)
		if e != nil {
			return e
		}
		return audit(tx, "admin", "maintenance.repair."+state, id)
	})
	if e != nil {
		return nil, e
	}
	if err != nil {
		return nil, problem(409, detail)
	}
	return map[string]string{"result": detail}, nil
}
