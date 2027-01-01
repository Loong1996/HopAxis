package control

import (
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type dispatchAdjustment struct {
	Key        string `json:"key"`
	Version    uint64 `json:"version"`
	Period     string `json:"period"`
	Interface  string `json:"interface"`
	Direction  string `json:"direction"`
	Raw        uint64 `json:"raw"`
	Before     uint64 `json:"before"`
	Correct    uint64 `json:"correct"`
	Difference int64  `json:"difference"`
	At         int64  `json:"at"`
	Reason     string `json:"reason"`
}

func (d *dispatchReport) correct(history []dispatchAdjustment) {
	d.Raw = d.Used
	for i := len(history) - 1; i >= 0; i-- {
		p := history[i]
		if p.Period != d.Start || p.Interface != d.Interface || p.Direction != d.Direction {
			continue
		}
		if d.Raw < p.Raw || d.Raw-p.Raw > math.MaxUint64-p.Correct {
			d.Gap = true
			return
		}
		d.Used = p.Correct + (d.Raw - p.Raw)
		d.Adjustment = &p
		d.Reported = true
		return
	}
}
func dispatchWake(tx *sql.Tx, cur snapshot, id string) {
	persist.Notify(tx, "task", id)
	for _, r := range cur.Plan.Routes {
		for _, b := range r.Exits {
			if b.NodeID == id {
				persist.Notify(tx, "task", r.Entry)
				break
			}
		}
	}
}
func validateDispatchScope(tx *sql.Tx, cur snapshot, r dispatchRule) error {
	if strings.HasPrefix(r.Node, "@") {
		if r.IncludeEntries || r.Interface != "" {
			return problem(422, "商家池仅支持前置侧流量估算")
		}
		return nil
	}
	if !r.Enabled {
		return nil
	}
	n, err := status(tx, r.Node)
	if err != nil {
		return err
	}
	if r.Interface != "" {
		src, ok := getNode(cur.Catalog, r.Node)
		if !ok || !slices.Contains(n.Interfaces, r.Interface) || len(src.Interfaces) > 0 && !slices.Contains(src.Interfaces, r.Interface) {
			return problem(422, "请选择节点正在计量的网卡")
		}
	}
	if r.IncludeEntries && !slices.Contains(n.Drivers, spec.EntryGateFeature) {
		return problem(409, "当前入口不支持调度控制，请先升级节点")
	}
	if r.IncludeEntries {
		for _, l := range cur.Plan.Listeners {
			if l.NodeID == r.Node && l.Role == "entry" && (l.Driver == "iptables" || l.Driver == "nftables") {
				return problem(409, "内核 NAT 入口不能应用此限制")
			}
		}
	}
	return nil
}
func (s *Server) dispatchCorrections(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /dispatch-quota/history", func(r *http.Request) (any, error) {
		rules, e := loadDispatch(s.db)
		if e != nil {
			return nil, e
		}
		return rules[r.URL.Query().Get("node")].Adjustments, nil
	})
	s.adminRoute(mux, "POST /dispatch-quota/correct", func(r *http.Request) (any, error) {
		var cmd struct {
			Node    string `json:"node"`
			Version uint64 `json:"version"`
			Key     string `json:"key"`
			Start   string `json:"start"`
			Correct uint64 `json:"correct"`
			Raw     uint64 `json:"raw"`
			Reason  string `json:"reason"`
			Confirm bool   `json:"confirm"`
		}
		if err := decode(r, &cmd); err != nil {
			return nil, err
		}
		cmd.Reason = strings.TrimSpace(cmd.Reason)
		if len(cmd.Reason) < 1 || len(cmd.Reason) > 300 || strings.ContainsAny(cmd.Reason, "\r\n\x00") || cmd.Correct > 1<<53-1 || len(cmd.Key) < 12 || len(cmd.Key) > 96 {
			return nil, problem(422, "请核对正确用量、原因及请求编号")
		}
		var out dispatchAdjustment
		err := s.db.Update(func(tx *sql.Tx) error {
			rules, err := loadDispatch(tx)
			if err != nil {
				return err
			}
			p, ok := rules[cmd.Node]
			if !ok {
				return problem(409, "请先保存节点账期和网卡设置")
			}
			for _, a := range p.Adjustments {
				if a.Key == cmd.Key {
					if a.Correct != cmd.Correct || a.Reason != cmd.Reason || a.Version != cmd.Version || a.Period != cmd.Start || a.Raw != cmd.Raw {
						return problem(409, "校正请求编号已用于其他内容")
					}
					out = a
					return nil
				}
			}
			if cmd.Version != p.Rule.Version {
				return problem(409, "校正基线或策略已更新")
			}
			now := time.Now().UTC()
			all, err := dispatchReports(tx, map[string]dispatchPolicy{cmd.Node: p}, now, true)
			if err != nil {
				return err
			}
			d := all[cmd.Node]
			if d == nil || d.Gap || d.Start != cmd.Start || cmd.Raw > d.Raw || d.Adjustment != nil && cmd.Raw < d.Adjustment.Raw {
				return problem(409, "本期原始数据有缺口或账期已改变，请先刷新核对")
			}
			prior := d.Used - (d.Raw - cmd.Raw)
			if prior > 1<<53-1 {
				return problem(422, "本期读数超出可精确校正范围")
			}
			out = dispatchAdjustment{Key: cmd.Key, Version: cmd.Version, Period: d.Start, Interface: d.Interface, Direction: d.Direction, Raw: cmd.Raw, Before: prior, Correct: cmd.Correct, Difference: int64(cmd.Correct) - int64(prior), At: now.Unix(), Reason: cmd.Reason}
			if !cmd.Confirm {
				return nil
			}
			p.Adjustments = append(p.Adjustments, out)
			if len(p.Adjustments) > 512 {
				p.Adjustments = p.Adjustments[len(p.Adjustments)-512:]
			}
			if err := powerCancel(tx, []string{cmd.Node}, "已人工校正，关机策略需单独重新授权"); err != nil {
				return err
			}
			p.Rule.Version++
			p.ExcludedSince, p.StoppedSince = "", ""
			rules[cmd.Node] = p
			if err = persist.Save(tx, dispatchKey, rules); err != nil {
				return err
			}
			if _, err = s.excludedNodes(tx, now); err != nil {
				return err
			}
			cur, err := current(tx)
			if err != nil {
				return err
			}
			dispatchWake(tx, cur, cmd.Node)
			return audit(tx, "admin", "dispatch_correct", fmt.Sprintf("%s %d=>%d", cmd.Node, prior, cmd.Correct))
		})
		return out, err
	})
}
