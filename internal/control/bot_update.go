package control

import (
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

const botUpdateKey = "bots/update-confirmations/v1"

type botUpdatePermit struct {
	Action                                     string
	ID, Channel, Node, Current, Target, Status string
	Expires                                    int64
	Session, Code, Subject, Generation, Factor string
	Policy, Apps, Revision                     int64
}

func botUpdateRecords(db persist.DB) ([]botUpdatePermit, error) {
	var records []botUpdatePermit
	e := tgLoad(db, botUpdateKey, &records)
	return records, e
}

// Both the webhook and the administrator status view hold Server.mu. A web
// approval does not survive logout, factor replacement or a process restart.
func (s *Server) botUpdateStatus(db persist.DB, x botUpdatePermit) string {
	if x.Status == "proposed" {
		if time.Now().Unix() >= x.Expires {
			return "expired"
		}
		if !s.appEnabled("bots") || !s.botLimits(x.Channel).Admin || x.Subject != s.botSubject(x.Channel, s.botAdminID(x.Channel)) || x.Apps != s.apps.value.Load().Revision {
			return "revoked"
		}
		p, e := loadBotPolicy(db)
		if e != nil || p.Version != x.Policy {
			return "revoked"
		}
		return x.Status
	}
	if x.Status == "waiting" {
		if time.Now().Unix() >= x.Expires {
			return "expired"
		}
		if !time.Now().Before(s.sessions[x.Session]) || !s.appEnabled("bots") || !s.botLimits(x.Channel).Admin {
			return "revoked"
		}
		f, e := readAdminFactor(db)
		if e != nil || x.Factor != memberHash([]string{f.Mode, f.Secret}) {
			return "revoked"
		}
		p, e := loadBotPolicy(db)
		if e != nil || p.Version != x.Policy || x.Apps != s.apps.value.Load().Revision || x.Subject != s.botSubject(x.Channel, s.botAdminID(x.Channel)) {
			return "revoked"
		}
		return "waiting"
	}
	if x.Status != "queued" {
		return x.Status
	}
	if x.Node != "" {
		var status string
		var expires int64
		if db.QueryRow("SELECT status,expires FROM maintenance WHERE id=? AND node=?", x.ID, x.Node).Scan(&status, &expires) != nil {
			return "unknown"
		}
		if status == "pending" && expires <= time.Now().Unix() {
			return "expired"
		}
		return status
	}
	h, e := updatecenter.Read(s.options.UpdateBridge, updatecenter.Controller)
	if e != nil {
		return "unknown"
	}
	if item, ok := h.Find(x.ID); ok {
		return item.Status
	}
	if h.Task != nil && h.Task.ID == x.ID && h.Fresh(time.Now()) {
		return h.Phase
	}
	if x.Expires < time.Now().Unix() {
		return "unknown"
	}
	return "queued"
}
func (s *Server) botApprovals() ([]map[string]any, error) {
	list, e := botUpdateRecords(s.db)
	if e != nil {
		return nil, e
	}
	items := []map[string]any{}
	for _, x := range list {
		items = append(items, map[string]any{"action": x.Action, "revision": x.Revision, "channel": x.Channel, "node": x.Node, "id": x.ID, "from": x.Current, "target": x.Target, "status": s.botUpdateStatus(s.db, x), "expires": x.Expires})
	}
	return items, nil
}
func (s *Server) botUpdateCheck(tx *sql.Tx, x *botUpdatePermit, issuing bool) error {
	if !s.appEnabled("bots") || !s.botLimits(x.Channel).Admin || (x.Action == "rollback" && (x.Node == "" || !spec.ValidVersion(x.Target) || x.Current == x.Target) || x.Action != "rollback" && !updatecenter.Newer(x.Target, x.Current)) {
		return problem(409, "请核对通道授权和更新版本")
	}
	p, e := loadBotPolicy(tx)
	if e != nil {
		return e
	}
	mode := p.channel(x.Channel)
	if mode.Paused || !mode.Operations || !mode.Updates || p.Version != x.Policy || x.Apps != s.apps.value.Load().Revision || x.Subject != s.botSubject(x.Channel, s.botAdminID(x.Channel)) {
		return problem(403, "该渠道的更新授权不可用")
	}
	if e = s.readyToUpdate(tx, x.Revision); e != nil {
		return e
	}
	if x.Status == "proposed" {
		return s.botUpdateHost(tx, x, issuing)
	}
	f, e := readAdminFactor(tx)
	if e != nil {
		return e
	}
	factor := memberHash([]string{f.Mode, f.Secret})
	if issuing {
		x.Factor = factor
	}
	if x.Factor != factor || !time.Now().Before(s.sessions[x.Session]) || time.Now().Unix() >= x.Expires {
		return problem(409, "管理员确认已失效")
	}
	return s.botUpdateHost(tx, x, issuing)
}
func (s *Server) botUpdateHost(tx *sql.Tx, x *botUpdatePermit, issuing bool) error {
	generation := ""
	if x.Node == "" {
		h, e := s.updateHost()
		if e != nil {
			return e
		}
		if h.Version != x.Current {
			return problem(409, "面板版本已变化")
		}
		generation = h.Generation
	} else {
		n, e := status(tx, x.Node)
		if e != nil || n.Version != x.Current || !n.Online || !n.Enrolled || n.Diverged || n.Update != nil && n.Update.Busy || !slices.Contains(n.Drivers, "maint-v1") || !slices.Contains(n.Drivers, "updates-v1") {
			return problem(409, "该节点未上线、未在本机授权升级，或版本已变化")
		}
		var cert string
		if x.Action == "rollback" && (n.Update == nil || n.Update.Previous != x.Target) {
			return problem(409, "节点回退目标已变化")
		}
		if e = tx.QueryRow("SELECT cert FROM nodes WHERE id=?", x.Node).Scan(&cert); e != nil || cert == "" {
			return problem(409, "请重新核对节点身份")
		}
		generation = identity.Hash(cert)
	}
	if issuing {
		x.Generation = generation
	}
	if generation == "" || generation != x.Generation {
		return problem(409, "节点身份或更新监管服务已变化")
	}
	return nil
}

// Approval is deliberately dual-channel: a web administrator verifies MFA
// and selects one exact upgrade. A local, independently identified operator
// confirms via DM. Neither a chatbot nor an assistant can mint approvals.
func (s *Server) botUpdateAuthorize(r *http.Request) (any, error) {
	var in struct {
		botCredentialsCheck
		Proposal string `json:"proposal"`
		Policy   int64  `json:"policy"`
		Revision int64  `json:"revision"`
		Channel  string `json:"channel"`
		Node     string `json:"node"`
		Current  string `json:"current"`
		Target   string `json:"target"`
		Ticket   string `json:"ticket"`
		Cancel   string `json:"cancel"`
	}
	if e := decode(r, &in); e != nil {
		return nil, e
	}
	var out any
	err := s.botAuthenticate(r, in.botCredentialsCheck, func(tx *sql.Tx, session string) error {
		list, e := botUpdateRecords(tx)
		if e != nil {
			return e
		}
		if in.Cancel != "" {
			for i, x := range list {
				if x.ID != in.Cancel || (x.Status != "waiting" && x.Status != "proposed") {
					continue
				}
				list[i].Status = "revoked"
				list[i].Code = ""
				if e = persist.Save(tx, botUpdateKey, list); e != nil {
					return e
				}
				return audit(tx, "admin", "bot_update_revoke", x.ID)
			}
			return problem(409, "更新任务已处理或不存在")
		}
		if in.Channel != "telegram" && in.Channel != "discord" {
			return problem(422, "请选择确认通道")
		}
		secret := identity.Random()
		now := time.Now()
		x := botUpdatePermit{ID: identity.Random(), Channel: in.Channel, Node: in.Node, Current: in.Current, Target: in.Target, Revision: in.Revision,
			Session: session, Policy: in.Policy, Apps: s.apps.value.Load().Revision, Subject: s.botSubject(in.Channel, s.botAdminID(in.Channel)), Status: "waiting",
			Code: identity.Hash(secret), Expires: now.Add(120 * time.Second).Unix()}
		var origin botUpdatePermit
		if in.Proposal != "" {
			for _, v := range list {
				if v.ID == in.Proposal && s.botUpdateStatus(tx, v) == "proposed" {
					origin = v
					break
				}
			}
			if origin.ID == "" || origin.Policy != x.Policy || origin.Revision != x.Revision || origin.Subject != x.Subject || origin.Channel != x.Channel || origin.Node != x.Node || origin.Current != x.Current || origin.Target != x.Target {
				return problem(409, "私聊申请已变化，请重新发起")
			}
			x.Action = origin.Action
			x.ID = origin.ID
		}
		if e = s.botUpdateCheck(tx, &x, true); e != nil {
			return e
		}
		if origin.ID != "" && origin.Generation != x.Generation {
			return problem(409, "申请时的对象身份已变化")
		}
		if x.Node == "" {
			intent, ok := s.updates.tickets[session]
			if !ok || intent.Ticket != in.Ticket || intent.Current != x.Current || intent.Generation != x.Generation || intent.Target != x.Target || intent.Action != "upgrade" || intent.Revision != x.Revision || !now.Before(intent.Expires) {
				return problem(409, "请重新在更新中心预览面板升级")
			}
			x.Expires = intent.Expires.Unix()
			delete(s.updates.tickets, session)
		}
		list = slices.DeleteFunc(list, func(v botUpdatePermit) bool { return v.ID == x.ID })
		for i, v := range list {
			if v.Status == "waiting" && v.Node == x.Node {
				list[i].Status = "revoked"
				list[i].Code = ""
			}
		}
		list = append([]botUpdatePermit{x}, list...)
		if e = persist.Save(tx, botUpdateKey, list[:min(20, len(list))]); e != nil {
			return e
		}
		out = map[string]any{"id": x.ID, "command": "/ops update " + secret, "expires": x.Expires}
		return audit(tx, "admin", "bot_update_authorize", x.Channel+"/"+x.ID+"/"+x.Target)
	})
	return out, err
}
func (s *Server) botUpdateConfirm(tx *sql.Tx, a chatActor, code string) (botReply, error) {
	list, e := botUpdateRecords(tx)
	if e != nil {
		return botReply{}, e
	}
	for i, x := range list {
		if x.Status != "waiting" || x.Subject != a.Subject || !a.Admin || x.Channel != a.Channel || !identity.Matches(x.Code, identity.Hash(code)) {
			continue
		}
		if e = s.botUpdateCheck(tx, &x, false); e != nil {
			return botReply{}, e
		}
		if x.Node != "" {
			req := maintRequest{Action: "upgrade", Nodes: []string{x.Node}, Version: x.Target, Expected: map[string]maintenanceSelection{x.Node: {Current: x.Current}}}
			if x.Action == "rollback" {
				req.Action = "rollback"
				req.Version = ""
				req.Expected[x.Node] = maintenanceSelection{Current: x.Current, Previous: x.Target}
			}
			if e = queueMaintenanceTx(tx, req, a.label()); e != nil {
				return botReply{}, e
			}
			task, err := read[spec.Maintenance](tx, "SELECT request FROM maintenance WHERE node=? AND status='pending' AND expires>?", x.Node, time.Now().Unix())
			if err != nil {
				return botReply{}, err
			}
			x.ID = task.ID
		}
		used := list[i].ID
		x.Status = "queued"
		x.Code = ""
		list[i] = x
		if e = persist.Save(tx, botUpdateKey, list); e != nil {
			return botReply{}, e
		}
		if e = audit(tx, a.label(), "bot_update_confirm", used+"/"+x.ID+"/"+x.Target); e != nil {
			return botReply{}, e
		}
		out := message(fmt.Sprintf("已确认 %s → %s。任务 %s 已提交，尚未确认安装。", x.Current, x.Target, x.ID[:8]), botButton{"更新回执", "ops receipts"})
		if x.Node == "" {
			out.switchPanel = &updateIntent{Ticket: x.ID, Action: "upgrade", Target: x.Target, Current: x.Current, Revision: x.Revision, Generation: x.Generation, Session: x.Session, Expires: time.Unix(x.Expires, 0)}
		}
		return out, nil
	}
	return message("未找到有效的一次性授权，请核对通道、过期时间和更新回执。"), nil
}
func (s *Server) submitBotUpdate(x updateIntent) bool {
	if st, e := updatecenter.Read(s.options.UpdateBridge, updatecenter.Controller); e == nil && x.Action == "upgrade" {
		ports, _ := updatecenter.ReadPorts(s.options.UpdateBridge, st)
		x.SyncHost = ports.SyncHost
	}
	if !time.Now().Before(x.Expires) || s.submitUpdate(x) != nil {
		_ = s.db.Update(func(tx *sql.Tx) error {
			list, e := botUpdateRecords(tx)
			if e != nil {
				return e
			}
			for i, item := range list {
				if item.ID == x.Ticket {
					list[i].Status = "unknown"
				}
			}
			if e = persist.Save(tx, botUpdateKey, list); e != nil {
				return e
			}
			return audit(tx, "system", "bot_update_unconfirmed", x.Ticket)
		})
		return false
	}
	s.updates.approved = x
	return true
}

// A proposal has no approval code, web session or dispatch authority. Only the
// authenticated panel may convert one into an exact, short-lived permit.
func (s *Server) proposeBotUpdate(tx *sql.Tx, a chatActor, op string, args []string) (botReply, error) {
	if !a.Admin || !(op == "upgrade" && len(args) == 2 || op == "rollback" && len(args) == 1) {
		return message("用法 /ops upgrade panel 或节点编号 v2.x.y，或 /ops rollback 节点编号"), nil
	}
	p, e := loadBotPolicy(tx)
	if e != nil {
		return botReply{}, e
	}
	cur, e := current(tx)
	if e != nil {
		return botReply{}, e
	}
	x := botUpdatePermit{Action: op, ID: identity.Random(), Channel: a.Channel, Subject: a.Subject, Policy: p.Version, Apps: s.apps.value.Load().Revision, Revision: cur.Revision, Status: "proposed", Expires: time.Now().Unix() + 600}
	if op == "upgrade" {
		x.Target = args[1]
		if !spec.ValidVersion(x.Target) {
			return message("请指定正式版本 v2.x.y。"), nil
		}
	}
	if args[0] == "panel" {
		x.Current = s.options.Version
	} else {
		x.Node = args[0]
		if !slices.ContainsFunc(cur.Catalog.Nodes, func(n spec.Node) bool { return n.ID == x.Node }) {
			return message("请核对节点编号。"), nil
		}
		n, e := status(tx, x.Node)
		if e != nil {
			return botReply{}, e
		}
		x.Current = n.Version
		if op == "rollback" && n.Update != nil {
			x.Target = n.Update.Previous
		}
	}
	if e = s.botUpdateCheck(tx, &x, true); e != nil {
		return botReply{}, e
	}
	list, e := botUpdateRecords(tx)
	if e != nil {
		return botReply{}, e
	}
	list = slices.DeleteFunc(list, func(v botUpdatePermit) bool {
		return v.Status == "proposed" && v.Channel == a.Channel && v.Subject == a.Subject && v.Node == x.Node
	})
	if len(list) >= 20 {
		i := len(list) - 1
		for i >= 0 && slices.Contains([]string{"waiting", "proposed", "queued"}, s.botUpdateStatus(tx, list[i])) {
			i--
		}
		if i < 0 {
			return message("更新申请已满，请先处理待办。"), nil
		}
		list = slices.Delete(list, i, i+1)
	}
	if e = persist.Save(tx, botUpdateKey, append([]botUpdatePermit{x}, list...)); e != nil {
		return botReply{}, e
	}
	if e = audit(tx, a.label(), "bot_update_propose", strings.Join([]string{x.ID, op, args[0], x.Current, x.Target}, "/")); e != nil {
		return botReply{}, e
	}
	return message(fmt.Sprintf("申请 %s · %s · %s → %s。请在 10 分钟内登录面板，在私聊与助手权限中复核并签发一次性命令。尚未执行。", x.ID[:8], botText(args[0], 48), x.Current, x.Target)), nil
}
