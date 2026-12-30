package control

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Keep the public projection and the operator's configuration in different
// records. Anonymous requests read only the bounded, precomputed projection.
const (
	boardConfigKey = "statusboard/config"
	boardStateKey  = "statusboard/history"
	boardPublicKey = "statusboard/public"
	boardDays      = 7
	boardLimit     = 64
)

type boardItem struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Alias string `json:"alias"`
}
type boardConfig struct {
	Enabled  bool        `json:"enabled"`
	Items    []boardItem `json:"items"`
	Revision int64       `json:"revision"`
}
type boardCount struct {
	Up    int `json:"up"`
	Total int `json:"total"`
}
type boardHealth struct {
	State string                `json:"state"`
	Days  [boardDays]boardCount `json:"days"`
}
type boardLine struct {
	Kind  string `json:"kind"`
	Alias string `json:"alias"`
	boardHealth
}
type boardPublication struct {
	At    time.Time   `json:"at"`
	Items []boardLine `json:"items"`
}
type boardEvent struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
	Ended   bool      `json:"ended"`
}
type boardMonitor struct {
	At        time.Time              `json:"at"`
	Resources map[string]boardHealth `json:"resources"`
	Events    []boardEvent           `json:"events"`
	Open      map[string]string      `json:"open"`
}

func init() {
	register(module{App: "statusboard", Routes: (*Server).boardRoutes, Run: func(ctx context.Context, s *Server) {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if _, e := s.recordBoard(now.UTC()); e != nil && ctx.Err() == nil {
					s.journal.failure("publication")
				}
			}
		}
	}})
}

func (s *Server) boardRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /statusboard", func(r *http.Request) (any, error) {
		data, e := s.recordBoard(time.Now().UTC())
		if e != nil {
			return nil, e
		}
		return data, nil
	})
	s.adminRoute(mux, "POST /statusboard", func(r *http.Request) (any, error) {
		var req boardConfig
		if e := decode(r, &req); e != nil {
			return nil, e
		}
		return nil, s.configureBoard(req)
	})
	mux.HandleFunc("GET /api/v2/public/status", func(w http.ResponseWriter, r *http.Request) {
		var pub boardPublication
		if err := persist.Load(s.db, boardPublicKey, &pub); err != nil || len(pub.Items) == 0 {
			write(w, nil, problem(404, "状态页未开放"))
			return
		}
		age := time.Since(pub.At)
		if age < 0 || age > 100*time.Second {
			write(w, nil, problem(503, "等待新的状态采样"))
			return
		}
		write(w, pub, nil)
	})
}

func loadBoard(db persist.DB, key string, out any) error {
	err := persist.Load(db, key, out)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func (s *Server) configureBoard(req boardConfig) error {
	// Disabling always wins, even from a page showing an outdated revision.
	if !req.Enabled {
		req.Items = nil
	}
	if req.Enabled && (len(req.Items) == 0 || len(req.Items) > boardLimit) {
		return problem(422, "请选择 1 至 64 个公开项目")
	}
	if req.Enabled {
		if _, e := s.recordBoard(time.Now().UTC()); e != nil {
			return e
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		if req.Enabled && cur.Revision != req.Revision {
			return problem(409, "资源目录已更新，请刷新后重新选择")
		}
		req.Revision = cur.Revision
		var history boardMonitor
		if err := loadBoard(tx, boardStateKey, &history); err != nil && req.Enabled {
			return err
		}
		known := map[string]bool{}
		for _, n := range cur.Catalog.Nodes {
			known["node/"+n.ID] = true
		}
		for _, v := range cur.Catalog.Services {
			known["service/"+v.ID] = true
		}
		aliases := map[string]bool{}
		for _, item := range req.Items {
			key := item.Kind + "/" + item.ID
			if !known[key] {
				return problem(422, "选择了无效或重复的项目")
			}
			delete(known, key)
			if !validBoardAlias(item.Alias) || strings.EqualFold(item.Alias, item.ID) || aliases[strings.ToLower(item.Alias)] {
				return problem(422, "请使用不同于资源 ID 的独立别名。限 1–32 个文字、数字、空格或短横线，至少含一个文字")
			}
			aliases[strings.ToLower(item.Alias)] = true
		}
		if e = persist.Save(tx, boardConfigKey, req); e != nil {
			return e
		}
		if e = publishBoard(tx, req, history); e != nil {
			return e
		}
		action := "statusboard_close"
		if req.Enabled {
			action = "statusboard_publish"
		}
		return audit(tx, "admin", action, "status")
	})
}

// Remove references in the same transaction as the resource deletion so an
// immediate recreation cannot inherit a publication or a previous history.
func pruneBoard(tx *sql.Tx, c spec.Catalog) error {
	var cfg boardConfig
	if e := loadBoard(tx, boardConfigKey, &cfg); e != nil {
		return e
	}
	var h boardMonitor
	if e := loadBoard(tx, boardStateKey, &h); e != nil {
		return e
	}
	if !cfg.Enabled && len(h.Resources) == 0 {
		return nil
	}
	keep := make(map[string]bool, len(c.Nodes)+len(c.Services))
	for _, n := range c.Nodes {
		keep["node/"+n.ID] = true
	}
	for _, v := range c.Services {
		keep["service/"+v.ID] = true
	}
	changed := false
	for key := range h.Resources {
		if !keep[key] {
			delete(h.Resources, key)
			changed = true
		}
	}
	if changed {
		if e := persist.Save(tx, boardStateKey, h); e != nil {
			return e
		}
	}
	before := len(cfg.Items)
	cfg.Items = slices.DeleteFunc(cfg.Items, func(i boardItem) bool { return !keep[i.Kind+"/"+i.ID] })
	if len(cfg.Items) == before {
		return nil
	}
	cfg.Enabled = len(cfg.Items) > 0
	if e := persist.Save(tx, boardConfigKey, cfg); e != nil {
		return e
	}
	return publishBoard(tx, cfg, h)
}

func validBoardAlias(alias string) bool {
	if len(alias) == 0 || strings.TrimSpace(alias) != alias || utf8.RuneCountInString(alias) > 32 {
		return false
	}
	letter := false
	for _, c := range alias {
		if unicode.IsLetter(c) {
			letter = true
			continue
		}
		if c != ' ' && c != '-' && !unicode.IsNumber(c) {
			return false
		}
	}
	return letter
}

func publishBoard(tx *sql.Tx, config boardConfig, h boardMonitor) error {
	pub := boardPublication{At: h.At}
	if config.Enabled {
		for _, item := range config.Items {
			if health, exists := h.Resources[item.Kind+"/"+item.ID]; exists {
				pub.Items = append(pub.Items, boardLine{item.Kind, item.Alias, health})
			}
		}
	}
	return persist.Save(tx, boardPublicKey, pub)
}

func boardStates(st spec.State) map[string]string {
	levels := make(map[string]string, len(st.Nodes)+len(st.Catalog.Services))
	paused := map[string]bool{}
	for _, n := range st.Nodes {
		state := "up"
		switch {
		case !n.Enrolled || n.LastSeen == nil:
			state = "waiting"
		case !n.Online:
			state = "down"
		case n.Error != "" || n.Diverged:
			state = "degraded"
		}
		levels["node/"+n.ID] = state
		if n.Limits != nil {
			for _, entry := range n.Limits.Entries {
				if entry.Paused != "" {
					paused[entry.ServiceID] = true
				}
			}
		}
	}
	templates := map[string]string{}
	for _, t := range st.Catalog.Templates {
		state := "up"
		for _, p := range t.Paths {
			required := append([]string{p.Entry}, p.Hops...)
			for _, id := range required {
				level := levels["node/"+id]
				if level == "down" {
					state = "down"
				} else if level == "degraded" && state != "down" {
					state = "degraded"
				} else if (level == "" || level == "waiting") && state == "up" {
					state = "waiting"
				}
			}
		}
		if policy := t.Policy; policy != nil {
			healthy, pending, impaired := 0, 0, 0
			for _, id := range policy.Exits {
				switch levels["node/"+id] {
				case "up":
					healthy++
				case "", "waiting":
					pending++
				case "degraded":
					impaired++
				}
			}
			switch {
			case state == "down":
			case healthy == 0 && impaired == 0 && pending > 0:
				state = "waiting"
			case healthy == 0 && impaired == 0:
				state = "down"
			case healthy < len(policy.Exits) && state == "up":
				state = "degraded"
			}
		}
		if len(t.Paths) == 0 {
			state = "waiting"
		}
		templates[t.ID] = state
	}
	for _, svc := range st.Catalog.Services {
		state := templates[svc.TemplateID]
		switch {
		case svc.Disabled:
			state = "disabled"
		case state == "":
			state = "waiting"
		case paused[svc.ID] && state == "up":
			state = "degraded"
		}
		levels["service/"+svc.ID] = state
	}
	return levels
}

// Seven UTC days with at most one sample per resource per minute. Missing
// minutes, unregistered devices and disabled services add no denominator.
func (m *boardMonitor) update(now time.Time, states, issues map[string]string) {
	shift := int(now.Unix()/86400 - m.At.Unix()/86400)
	tick := m.At.IsZero() || now.Unix()/60 != m.At.Unix()/60
	next := make(map[string]boardHealth, len(states))
	for k, state := range states {
		h, exists := m.Resources[k]
		if shift < 0 || shift >= boardDays {
			h = boardHealth{}
		} else if shift > 0 {
			copy(h.Days[:], h.Days[shift:])
			clear(h.Days[boardDays-shift:])
		}
		if (tick || !exists) && state != "waiting" && state != "disabled" {
			h.Days[boardDays-1].Total++
			if state == "up" {
				h.Days[boardDays-1].Up++
			}
		}
		h.State = state
		next[k] = h
	}
	m.Resources = next
	m.At = now
	var fresh []boardEvent
	for key, msg := range issues {
		if _, opened := m.Open[key]; !opened {
			fresh = append(fresh, boardEvent{now, msg, false})
		}
	}
	for key, msg := range m.Open {
		if _, present := issues[key]; !present {
			fresh = append(fresh, boardEvent{now, msg, true})
		}
	}
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].Message < fresh[j].Message })
	m.Events = append(fresh, m.Events...)
	m.Events = m.Events[:min(100, len(m.Events))]
	m.Open = issues
}

type boardOverview struct {
	Config  boardConfig  `json:"config"`
	History boardMonitor `json:"history"`
}

func (s *Server) recordBoard(now time.Time) (boardOverview, error) {
	var out boardOverview
	settings, e := s.noticeConfig()
	if e != nil {
		return out, e
	}
	health, e := s.observeAlerts()
	if e != nil {
		return out, e
	}
	st, e := s.state("", true)
	if e != nil {
		return out, e
	}
	issues := noticeCondition(settings, st, now)
	for k, v := range health {
		issues[k] = v
	}
	states := boardStates(st)
	s.mu.Lock()
	defer s.mu.Unlock()
	e = s.db.Update(func(tx *sql.Tx) error {
		var revision int64
		if e := tx.QueryRow("SELECT revision FROM versions ORDER BY revision DESC LIMIT 1").Scan(&revision); e != nil {
			return e
		}
		if revision != st.Revision {
			return problem(409, "配置已变更，请刷新状态")
		}
		if e := loadBoard(tx, boardStateKey, &out.History); e != nil {
			return e
		}
		if e := loadBoard(tx, boardConfigKey, &out.Config); e != nil {
			return e
		}
		out.Config.Revision = st.Revision
		// A periodic sample and a page refresh can overlap. Do not let
		// the slower one replace a newer snapshot or shift buckets twice.
		if age := out.History.At.Sub(now); age > 0 && age <= time.Minute {
			return nil
		}
		out.History.update(now, states, issues)
		if err := persist.Save(tx, boardStateKey, out.History); err != nil {
			return err
		}
		old := len(out.Config.Items)
		out.Config.Items = slices.DeleteFunc(out.Config.Items, func(i boardItem) bool { _, ok := states[i.Kind+"/"+i.ID]; return !ok })
		if old != len(out.Config.Items) {
			if len(out.Config.Items) == 0 {
				out.Config.Enabled = false
			}
			if err := persist.Save(tx, boardConfigKey, out.Config); err != nil {
				return err
			}
		}
		if err := s.publishMetrics(tx, st, now, false); err != nil {
			return err
		}
		if out.Config.Enabled {
			return publishBoard(tx, out.Config, out.History)
		}
		return nil
	})
	return out, e
}
