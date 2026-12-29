package control

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	noticeRulesKey     = "notifications/rules"
	noticeTrackerKey   = "notifications/tracker"
	noticeHistoryKey   = "notifications/history"
	noticeHistoryLimit = 1000
)

var noticeMetrics = map[string]string{
	"cpu": "CPU", "memory": "内存", "disk": "磁盘", "offline": "管理连接离线",
	"rx": "下行带宽", "tx": "上行带宽", "bandwidth": "双向合计带宽",
}

type noticeRuleInput struct {
	Name           string   `json:"name"`
	Enabled        bool     `json:"enabled"`
	Metric         string   `json:"metric"`
	Scope          string   `json:"scope"`
	Nodes          []string `json:"nodes"`
	Threshold      float64  `json:"threshold"`
	Duration       int      `json:"duration_seconds"`
	Recovery       int      `json:"recovery_seconds"`
	NotifyRecovery bool     `json:"notify_recovery"`
}

type noticeRule struct {
	noticeRuleInput
	ID            string     `json:"id"`
	SilencedUntil *time.Time `json:"silenced_until,omitempty"`
}

type noticeRules struct {
	Version uint64       `json:"version"`
	Rules   []noticeRule `json:"rules"`
}

type noticeRuleCommand struct {
	Version uint64           `json:"version"`
	Action  string           `json:"action"`
	ID      string           `json:"id"`
	Rule    *noticeRuleInput `json:"rule"`
	Minutes int              `json:"minutes"`
}

func loadNoticeValue(db persist.DB, key string, dst any) error {
	err := persist.Load(db, key, dst)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func loadNoticeRules(db persist.DB) (noticeRules, error) {
	cfg := noticeRules{Version: 1, Rules: []noticeRule{}}
	err := loadNoticeValue(db, noticeRulesKey, &cfg)
	return cfg, err
}

func (cfg noticeRules) active() bool {
	return slices.ContainsFunc(cfg.Rules, func(r noticeRule) bool { return r.Enabled })
}

func (r noticeRule) silenced(now time.Time) bool {
	return r.SilencedUntil != nil && now.Before(*r.SilencedUntil)
}

func (r noticeRuleInput) matches(id string) bool {
	if r.Scope == "all" {
		return true
	}
	_, listed := slices.BinarySearch(r.Nodes, id)
	return listed == (r.Scope == "include")
}

func (r noticeRuleInput) sameCondition(other noticeRuleInput) bool {
	return r.Metric == other.Metric && r.Threshold == other.Threshold && r.Duration == other.Duration &&
		r.Recovery == other.Recovery && r.Scope == other.Scope && slices.Equal(r.Nodes, other.Nodes)
}

func (r *noticeRuleInput) validate(c spec.Catalog) error {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" || utf8.RuneCountInString(r.Name) > 40 || strings.IndexFunc(r.Name, func(ch rune) bool {
		return !unicode.IsPrint(ch)
	}) >= 0 {
		return problem(422, "规则名称需要 1–40 个可显示字符")
	}
	switch r.Metric {
	case "cpu", "memory", "disk":
		if !(r.Threshold > 0 && r.Threshold <= 100) {
			return problem(422, noticeMetrics[r.Metric]+" 使用率阈值应大于 0 且不超过 100%")
		}
	case "rx", "tx", "bandwidth":
		if !(r.Threshold > 0 && r.Threshold <= 10000000) {
			return problem(422, noticeMetrics[r.Metric]+"阈值应大于 0 且不超过 10000000 Mbit/s")
		}
	case "offline":
		if r.Threshold != 0 {
			return problem(422, "管理连接离线无需阈值，请省略 threshold 或填 0")
		}
	default:
		return problem(422, "告警指标 metric 应为 cpu、memory、disk、rx、tx、bandwidth 或 offline")
	}
	if r.Duration < 0 || r.Duration > 86400 {
		return problem(422, "持续时间 duration_seconds 应为 0–86400 的整数秒")
	}
	if r.Recovery < 0 || r.Recovery > 86400 {
		return problem(422, "恢复窗口 recovery_seconds 应为 0–86400 的整数秒")
	}
	switch r.Scope {
	case "all":
		if len(r.Nodes) != 0 {
			return problem(422, "全部节点无需额外指定节点")
		}
	case "include", "exclude":
		if len(r.Nodes) == 0 || len(r.Nodes) > len(c.Nodes) {
			return problem(422, "请指定有效的节点范围")
		}
		known := make(map[string]bool, len(c.Nodes))
		for _, n := range c.Nodes {
			known[n.ID] = true
		}
		slices.Sort(r.Nodes)
		for i, id := range r.Nodes {
			if !known[id] || (i > 0 && r.Nodes[i-1] == id) {
				return problem(422, "选择的节点不存在或重复")
			}
		}
	default:
		return problem(422, "节点范围无效")
	}
	return nil
}

func (s *Server) noticeRuleAPI(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /notifications/rules", func(r *http.Request) (any, error) {
		var out struct {
			noticeRules
			CheckedAt time.Time                 `json:"checked_at"`
			Counts    map[string]map[string]int `json:"counts"`
			Channels  int                       `json:"channels"`
			Now       time.Time                 `json:"now"`
		}
		err := s.db.Update(func(tx *sql.Tx) error {
			cfg, err := loadNoticeRules(tx)
			if err != nil {
				return err
			}
			c, err := loadNotices(tx)
			if err != nil {
				return err
			}
			for _, ch := range c.Channels {
				if ch.Enabled {
					out.Channels++
				}
			}
			t, err := loadNoticeTracker(tx)
			if err != nil {
				return err
			}
			out.noticeRules = cfg
			out.CheckedAt = t.CheckedAt
			out.Now = time.Now().UTC()
			out.Counts = map[string]map[string]int{}
			for _, w := range t.Watches {
				if out.Counts[w.RuleID] == nil {
					out.Counts[w.RuleID] = map[string]int{}
				}
				switch {
				case w.Event == nil:
					out.Counts[w.RuleID]["pending"]++
				case !w.NormalSince.IsZero():
					out.Counts[w.RuleID]["recovering"]++
				default:
					out.Counts[w.RuleID]["open"]++
				}
			}
			return nil
		})
		return out, err
	})
	s.adminRoute(mux, "POST /notifications/rules", func(r *http.Request) (any, error) {
		var cmd noticeRuleCommand
		if err := decode(r, &cmd); err != nil {
			return nil, err
		}
		return nil, s.changeNoticeRule(cmd, time.Now().UTC())
	})
	s.adminRoute(mux, "GET /notifications/history", s.noticeHistory)
	s.adminRoute(mux, "POST /notifications/history/delete", func(r *http.Request) (any, error) {
		var req struct {
			ID uint64 `json:"id"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if req.ID == 0 {
			return nil, problem(422, "请指定已结束的告警记录")
		}
		return nil, s.deleteNoticeIncident(req.ID)
	})
}

// A rule edit, its history and removal of any obsolete notification are
// committed together. Never hold this transaction over channel delivery.
func (s *Server) changeNoticeRule(cmd noticeRuleCommand, now time.Time) error {
	if !noticeDispatch.TryLock() {
		return problem(409, "通知正在发送，请稍后再试")
	}
	defer noticeDispatch.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		cfg, err := loadNoticeRules(tx)
		if err != nil {
			return err
		}
		if cfg.Version != cmd.Version {
			return problem(409, "告警规则已变更，请刷新后重试")
		}
		edit := cmd.Action == "create" || cmd.Action == "update"
		if (cmd.Rule != nil) != edit || (cmd.Action != "silence" && cmd.Minutes != 0) {
			return problem(422, "规则操作参数无效")
		}
		idx := slices.IndexFunc(cfg.Rules, func(r noticeRule) bool { return r.ID == cmd.ID })
		if cmd.Action == "create" {
			if cmd.ID != "" || len(cfg.Rules) >= 64 {
				return problem(422, "新规则由系统分配编号，最多可添加 64 条")
			}
			idx = len(cfg.Rules)
			cfg.Rules = append(cfg.Rules, noticeRule{ID: "r" + strconv.FormatUint(cfg.Version, 10)})
		} else if idx < 0 {
			return problem(404, "告警规则不存在")
		}
		r := cfg.Rules[idx]
		end := ""
		if edit || cmd.Action == "enable" {
			cur, err := current(tx)
			if err != nil {
				return err
			}
			input := cmd.Rule
			if cmd.Action == "enable" {
				input = &r.noticeRuleInput
			}
			if err := input.validate(cur.Catalog); err != nil {
				return err
			}
		}
		switch cmd.Action {
		case "create", "update":
			if cmd.Action == "update" && !r.sameCondition(*cmd.Rule) {
				end = "changed"
			}
			r.noticeRuleInput = *cmd.Rule
		case "disable", "enable":
			r.Enabled = cmd.Action == "enable"
		case "silence":
			if !r.Enabled || cmd.Minutes < 1 || cmd.Minutes > 43200 {
				return problem(422, "可对已启用的规则沉默 1–43200 分钟")
			}
			until := now.Add(time.Duration(cmd.Minutes) * time.Minute)
			r.SilencedUntil = &until
		case "resume":
			r.SilencedUntil = nil
		case "delete":
			end = "deleted"
		default:
			return problem(422, "未知告警规则操作")
		}
		if cmd.Action == "delete" {
			cfg.Rules = slices.Delete(cfg.Rules, idx, idx+1)
		} else {
			if !r.Enabled {
				end = "disabled"
				r.SilencedUntil = nil
			}
			for i, o := range cfg.Rules {
				if i != idx && o.Enabled && r.Enabled && o.sameCondition(r.noticeRuleInput) {
					return problem(409, "已有相同的启用规则，请修改条件或范围")
				}
			}
			cfg.Rules[idx] = r
		}
		cfg.Version++
		if err := persist.Save(tx, noticeRulesKey, cfg); err != nil {
			return err
		}
		if err := reconcileNoticeRule(tx, r, end, now); err != nil {
			return err
		}
		return audit(tx, "admin", "notifications.rules."+cmd.Action, r.ID)
	})
}
