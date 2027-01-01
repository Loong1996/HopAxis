package control

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/ingress"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type settingsRecord struct {
	Peer      string
	Command   spec.NodeSettingsCommand
	Applied   spec.NodeSettings
	Confirmed int64
	Floor     int64
	Code      string
	Updated   time.Time
}
type settingsPath struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}
type settingsView struct {
	Node        string            `json:"node"`
	Online      bool              `json:"online"`
	Supported   bool              `json:"supported"`
	State       string            `json:"state"`
	Review      string            `json:"review"`
	CanWithdraw bool              `json:"can_withdraw,omitempty"`
	Message     string            `json:"message,omitempty"`
	Revision    int64             `json:"revision"`
	Confirmed   int64             `json:"confirmed"`
	Applied     spec.NodeSettings `json:"applied"`
	Value       spec.NodeSettings `json:"value"`
	Paths       []settingsPath    `json:"paths,omitempty"`
	Updated     time.Time         `json:"updated"`
}

var settingsReasons = map[string]string{
	"invalid":    "节点不支持这组参数，请核对版本和输入。",
	"local_port": "节点本机固定或关闭了诊断端口，面板不能扩大本机授权。",
	"port_busy":  "与节点管理、业务或受保护端口冲突，请选择其他端口。",
	"trace":      "本机诊断授权不包含该区段。",
	"transport":  "本机外置服务清单未授权相同目标、协议、本地地址或健康检查。",
	"binding":    "请先停止使用原外置服务的线路，再变更或清除绑定。",
	"peers":      "正在使用的专网对端超出新范围，请先核对托管专网。",
	"ingress":    "入站范围与本机授权或正在使用的入站策略冲突。",
	"storage":    "节点无法保存设置，请检查本机存储后重试。",
	"stale":      "本机保留了更新的配置，请核对后重新确认。",
}

func nodeSettingsKey(id string) string { return "node-settings/v1/" + id }
func loadNodeSettings(db persist.DB, id string) (settingsRecord, error) {
	var v settingsRecord
	e := persist.Load(db, nodeSettingsKey(id), &v)
	if errors.Is(e, sql.ErrNoRows) {
		return v, nil
	}
	return v, e
}

func allowedTracePaths(cur snapshot, id string) []settingsPath {
	listeners := make(map[string]spec.Listener, len(cur.Plan.Listeners))
	for _, l := range cur.Plan.Listeners {
		listeners[l.ID] = l
	}
	seen := map[string]bool{}
	var out []settingsPath
	for _, r := range cur.Plan.Routes {
		for i := 1; i < len(r.ListenerIDs); i++ {
			from, next := listeners[r.ListenerIDs[i-1]], listeners[r.ListenerIDs[i]]
			if from.NodeID != id || next.NodeID == "" || next.NodeID == id || next.Role != "transit" || next.WireGuard != "" || next.Strategy != "" ||
				(i == 1 && (from.Role != "entry" || from.ServiceID != r.ServiceID)) || (i > 1 && from.Role != "transit") ||
				(len(r.Exits) > 0 && (i != 1 || len(from.RelayChain) == 0 || !next.RelayHop)) {
				continue
			}
			edge := from.TraceEndpoint(next.ID)
			if edge == "" || i > len(r.Via) || edge != r.Via[i-1] {
				continue
			}
			key := from.ID + "@" + next.NodeID + "@" + edge
			if !seen[key] {
				out = append(out, settingsPath{key, fmt.Sprintf("%s · %s → %s · %s", r.ServiceID, id, next.NodeID, edge)})
				seen[key] = true
			}
		}
	}
	return out
}

func nodeSettingsView(db persist.DB, id string) (settingsView, settingsRecord, error) {
	var out settingsView
	v, e := loadNodeSettings(db, id)
	if e != nil {
		return out, v, e
	}
	cur, e := current(db)
	if e != nil {
		return out, v, e
	}
	if _, ok := getNode(cur.Catalog, id); !ok {
		return out, v, problem(404, "节点不存在")
	}
	st, e := status(db, id)
	if e != nil {
		return out, v, e
	}
	out.Node, out.Online = id, st.Online
	if !st.Enrolled {
		out.State = "unregistered"
		return out, v, nil
	}
	peer, e := streamPeerID(db, id)
	if e != nil {
		return out, v, e
	}
	if v.Peer != peer {
		v = settingsRecord{Peer: peer}
	}
	out.State = v.Code
	if out.State == "" {
		out.State = "default"
	}
	if reason := settingsReasons[v.Code]; reason != "" {
		out.State = "rejected"
		out.Message = reason
	}
	out.CanWithdraw = v.Command.ID != "" && v.Code != "applied" && v.Code != "stale"
	out.Value, out.Applied = v.Command.Value, v.Applied
	out.Revision, out.Confirmed, out.Updated = max(v.Command.Revision, v.Floor), v.Confirmed, v.Updated
	out.Supported = slices.Contains(st.Drivers, spec.NodeSettingsFeature) && !st.Diverged
	out.Paths = allowedTracePaths(cur, id)
	out.Review = packageHash([]any{id, peer, v.Command.ID, v.Command.Revision, v.Floor, v.Code, v.Confirmed, cur.Revision})
	return out, v, nil
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /node-settings/{id}", func(r *http.Request) (any, error) {
			if !s.primaryAdmin(r) {
				return nil, problem(403, "仅主管理员可查看节点参数")
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			v, _, e := nodeSettingsView(s.db, r.PathValue("id"))
			return v, e
		})
		s.adminRoute(m, "POST /node-settings/{id}", s.saveNodeSettings)
	}})
}

func (s *Server) saveNodeSettings(r *http.Request) (any, error) {
	var cmd struct {
		lifecycleApproval
		Action string             `json:"action"`
		Review string             `json:"review"`
		Value  *spec.NodeSettings `json:"value"`
	}
	if e := decode(r, &cmd); e != nil {
		return nil, e
	}
	id := r.PathValue("id")
	var next settingsRecord
	e := s.approveLifecycle(r, cmd.lifecycleApproval, func(tx *sql.Tx) error {
		view, v, e := nodeSettingsView(tx, id)
		if e != nil {
			return e
		}
		if !view.Supported || view.Review == "" || view.Review != cmd.Review {
			return problem(409, "节点未就绪、版本不支持或参数已更改，请刷新后再确认")
		}
		var value spec.NodeSettings
		switch {
		case cmd.Action == "reset" && cmd.Value == nil:
		case cmd.Action == "withdraw" && cmd.Value == nil && view.CanWithdraw:
			value = v.Applied
		case cmd.Action == "save" && cmd.Value != nil:
			value = *cmd.Value
			if e = value.Check(); e != nil {
				return problem(422, e.Error())
			}
			if e = driver.ValidateNodeTransports(value); e != nil {
				return problem(422, e.Error())
			}
			if value.ProbePort != nil && *value.ProbePort != 0 && ingress.Protected(*value.ProbePort) {
				return problem(422, "诊断端口不能占用受保护的管理端口")
			}
			if len(value.Ingress) > 0 {
				if _, e = ingress.PortScope(strings.Join(value.Ingress, ",")); e != nil {
					return problem(422, "请检查入站授权范围和保留端口")
				}
			}
			for _, k := range value.TracePaths {
				if !slices.ContainsFunc(view.Paths, func(p settingsPath) bool { return p.Key == k }) {
					return problem(422, "诊断区段须来自此节点当前已配置的相邻路径")
				}
			}
			for _, x := range value.Transports {
				if value.ProbePort != nil && int(netip.MustParseAddrPort(x.Local).Port()) == *value.ProbePort {
					return problem(422, "外置服务与诊断端口冲突")
				}
			}
		default:
			return problem(400, "无效的节点参数操作")
		}
		next = v
		next.Command = spec.NodeSettingsCommand{ID: identity.Random(), Node: id, Revision: view.Revision + 1, Value: value}
		next.Code = "pending"
		next.Updated = time.Now().UTC()
		if e = persist.Save(tx, nodeSettingsKey(id), next); e != nil {
			return e
		}
		return audit(tx, "admin", "node_settings."+cmd.Action, id)
	}, func() { delete(s.settingsCache, id) })
	if e != nil {
		return nil, e
	}
	return map[string]any{"revision": next.Command.Revision, "state": "pending"}, nil
}

func (s *Server) recordSettingsReceipt(id string, v settingsRecord) error {
	e := s.db.Update(func(tx *sql.Tx) error {
		if e := persist.Save(tx, nodeSettingsKey(id), v); e != nil {
			return e
		}
		return audit(tx, "node", "node_settings."+v.Code, id)
	})
	if e == nil {
		s.settingsCache[id] = v
	}
	return e
}

// Called under the server mutex following successful client-certificate
// authentication. Old nodes never receive an unknown field. Do not cache
// receipts or desired values inside the compressed protocol's stable reply.
func (s *Server) exchangeSettings(r spec.Report, reply *spec.Reply, peer string) {
	if !slices.Contains(r.Status.Drivers, spec.NodeSettingsFeature) {
		return
	}
	id := r.Status.ID
	reply.Features = append(reply.Features, spec.NodeSettingsFeature)
	v, known := s.settingsCache[id]
	if !known {
		row, e := loadNodeSettings(s.db, id)
		if e != nil {
			return
		}
		if s.settingsCache == nil {
			s.settingsCache = map[string]settingsRecord{}
		}
		v = row
		s.settingsCache[id] = v
	}
	if v.Peer != peer {
		v = settingsRecord{Peer: peer}
	}
	// After restoring an older controller backup, never silently overwrite a
	// newer local policy. Record its sequence only, and require fresh approval.
	if ack := r.Settings; ack != nil && ack.ID != "" && len(ack.ID) <= 80 && ack.Revision > 0 && ack.Revision < 1<<52 &&
		(ack.Revision > v.Command.Revision || ack.Revision == v.Command.Revision && ack.ID != v.Command.ID) {
		if ack.Revision > v.Floor {
			v.Command.Node = id
			v.Floor = ack.Revision
			v.Code = "stale"
			v.Updated = time.Now().UTC()
			if e := s.recordSettingsReceipt(id, v); e != nil {
				return
			}
		}
		reply.SettingsAck = ack.ID
		return
	}
	if v.Code == "stale" {
		return
	}
	if v.Command.ID == "" {
		if r.Settings != nil && r.Settings.ID == "" {
			reply.SettingsAck = "none"
		}
		return
	}
	if ack := r.Settings; ack != nil && ack.ID == v.Command.ID && ack.Revision == v.Command.Revision {
		if ack.Code != "applied" && settingsReasons[ack.Code] == "" {
			return
		}
		if v.Code != "pending" && v.Code != ack.Code {
			return
		}
		if v.Code != ack.Code {
			v.Code = ack.Code
			if v.Code == "applied" {
				v.Applied, v.Confirmed = v.Command.Value, ack.Revision
			}
			v.Updated = time.Now().UTC()
			if e := s.recordSettingsReceipt(id, v); e != nil {
				return
			}
		}
		reply.SettingsAck = ack.ID
		return
	}
	if v.Code != "pending" && r.Settings == nil {
		return
	}
	if reply.Target != nil || reply.Maintenance != nil || reply.ManagedWG != nil || (reply.Ingress != nil && !reply.Ingress.Lease) || reply.Probe != nil || reply.Kernels != nil {
		return
	}
	copy := v.Command
	reply.Settings = &copy
}
