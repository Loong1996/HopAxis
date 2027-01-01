package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/notify"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A writer, a scheduled batch and manual tests cannot race credential changes.
// This lock is independent of the controller writer and is never taken by reads.
var noticeDispatch sync.Mutex

var noticeNames = map[string]string{"telegram": "Telegram", "discord": "Discord", "smtp": "SMTP", "webhook": "Webhook"}

type noticeChannel struct {
	Enabled     bool          `json:"enabled"`
	Destination notify.Target `json:"destination"`
}

type noticeSettings struct {
	RouteProtocol string          `json:"route_protocol,omitempty"`
	RouteAlerts   bool            `json:"route_alerts,omitempty"`
	Version       uint64          `json:"version,omitempty"`
	Channels      []noticeChannel `json:"channels,omitempty"`
	Enabled       bool            `json:"enabled"`
	Daily         bool            `json:"daily"`
	Hour          int             `json:"hour"`
	Threshold     int             `json:"threshold"`
	Destination   notify.Target   `json:"destination"`
}
type noticeBatch struct {
	PowerKeys []string `json:",omitempty"`
	Message   string
	Open      map[string]string
	Day       string
}
type noticeState struct {
	PowerSent map[string]int64 `json:",omitempty"`
	Pending   *noticeBatch     `json:",omitempty"`
	Open      map[string]string
	Day       string
	Last      time.Time
	Error     string
}
type noticeLedger struct {
	noticeState // pre-channel cursor, used only when reading legacy snapshots
	Channels    map[string]noticeState
}
type noticeEvent struct {
	At      string `json:"at"`
	Message string `json:"message"`
	Result  string `json:"result"`
}

func init() {
	paymentAlertHook = func(s *Server, msg string) {
		if !s.appEnabled("notifications") {
			return
		}
		// Wait for a current settings change to finish. The payment callback
		// already committed, so this cannot delay credits or trigger a retry.
		noticeDispatch.Lock()
		defer noticeDispatch.Unlock()
		s.handoff.gate.RLock()
		defer s.handoff.gate.RUnlock()
		if s.handoff.stopped || s.updates.draining || !s.appEnabled("notifications") {
			return
		}
		config, err := s.noticeConfig()
		if err != nil || !config.Enabled {
			return
		}
		for _, ch := range config.Channels {
			if !ch.Enabled || !s.appEnabled("notifications") {
				continue
			}
			deliveryErr := sendNotice(context.Background(), ch.Destination, msg)
			_ = s.recordNotice(ch.Destination.Kind, msg, deliveryErr)
		}
	}
	register(module{App: "notifications", Schema: `CREATE TABLE IF NOT EXISTS notice_log(id INTEGER PRIMARY KEY, at TEXT, message TEXT, result TEXT);`, Routes: (*Server).noticeAPI, Run: func(ctx context.Context, s *Server) {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := s.checkNotices(ctx); err != nil {
					log.Printf("通知状态检查失败，%v", err)
				}
			}
		}
	}})
}

func (s *Server) noticeConfig() (noticeSettings, error) {
	return loadNotices(s.db)
}

func loadNotices(db persist.DB) (noticeSettings, error) {
	c := noticeSettings{Threshold: 90, Hour: 1, Version: 1}
	e := persist.Load(db, "notifications", &c)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	if c.Channels == nil && c.Destination.Kind != "" {
		c.Channels = []noticeChannel{{c.Enabled, c.Destination}}
	}
	// Project the first enabled channel, or the first stored one if disabled.
	if len(c.Channels) > 0 {
		c.Destination = c.Channels[0].Destination
		c.Enabled = false
		for _, ch := range c.Channels {
			if ch.Enabled {
				c.Destination = ch.Destination
				c.Enabled = true
				break
			}
		}
	}
	return c, e
}

func loadNoticeLedger(db persist.DB, c noticeSettings) (map[string]noticeState, error) {
	var ledger noticeLedger
	if err := persist.Load(db, "notification-state", &ledger); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if ledger.Channels == nil {
		ledger.Channels = make(map[string]noticeState)
		if c.Enabled {
			ledger.Channels[c.Destination.Kind] = ledger.noticeState
		}
	}
	return ledger.Channels, nil
}

func (c noticeSettings) find(kind string) noticeChannel {
	for _, ch := range c.Channels {
		if ch.Destination.Kind == kind {
			return ch
		}
	}
	return noticeChannel{}
}

func (s *Server) saveNotices(c noticeSettings) error {
	if c.RouteProtocol != "" && c.RouteProtocol != "both" && c.RouteProtocol != "tcp" && c.RouteProtocol != "udp" {
		return problem(422, "请选择有效的线路告警协议")
	}
	if c.Hour < 0 || c.Hour > 23 || c.Threshold < 1 || c.Threshold > 100 {
		return problem(422, "预警值为 1–100%，日报小时为 0–23")
	}
	if !noticeDispatch.TryLock() {
		return problem(409, "通知正在发送，请稍后再试")
	}
	defer noticeDispatch.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		old, err := loadNotices(tx)
		if err != nil {
			return err
		}
		if c.RouteProtocol == "" {
			c.RouteProtocol = old.RouteProtocol
		}
		// Disabling a transport must also discard its pending delivery,
		// without generating a recovery or clearing unrelated incidents.
		prune := map[string]bool{}
		if old.RouteAlerts && c.RouteAlerts && c.RouteProtocol != old.RouteProtocol && (c.RouteProtocol == "tcp" || c.RouteProtocol == "udp") {
			cur, e := current(tx)
			if e != nil {
				return e
			}
			for _, l := range cur.Plan.Listeners {
				for _, network := range []string{"tcp", "udp"} {
					if network != c.RouteProtocol {
						prune[flowNoticeKey(l, network)] = true
					}
				}
			}
		}
		muted := func(key string) bool { return !c.RouteAlerts && strings.HasPrefix(key, "flow/") || prune[key] }
		if c.Version != 0 && c.Version != old.Version {
			return problem(409, "通知设置已更新，请刷新后重试")
		}
		states, err := loadNoticeLedger(tx, old)
		if err != nil {
			return err
		}
		if c.Channels == nil { // legacy clients must never discard unrelated channels
			if len(old.Channels) > 1 {
				return problem(409, "已配置多个渠道，请刷新后逐项配置")
			}
			if c.Destination.Kind != "" || c.Enabled {
				c.Channels = []noticeChannel{{c.Enabled, c.Destination}}
			}
		}
		if len(c.Channels) > len(noticeNames) {
			return problem(422, "每种通知渠道最多配置一次")
		}
		seen := map[string]bool{}
		c.Enabled = false
		c.Destination = notify.Target{}
		for i := range c.Channels {
			ch := &c.Channels[i]
			d := &ch.Destination
			if noticeNames[d.Kind] == "" || seen[d.Kind] {
				return problem(422, "通知渠道无效或重复")
			}
			seen[d.Kind] = true
			prior := old.find(d.Kind)
			if d.Kind != "smtp" {
				d.Server = ""
				d.User = ""
			}
			if d.Kind != "telegram" && d.Kind != "smtp" {
				d.Recipient = ""
			}
			if d.Secret == "" && prior.Destination.Server == d.Server && prior.Destination.User == d.User {
				d.Secret = prior.Destination.Secret
			}
			if ch.Enabled || d.Secret != "" {
				if err := d.Validate(); err != nil {
					return problem(422, noticeNames[d.Kind]+" · "+err.Error())
				}
			}
			if old.RouteAlerts && (!c.RouteAlerts || len(prune) > 0) {
				v := states[d.Kind]
				for key := range v.Open {
					if muted(key) {
						delete(v.Open, key)
						v.Pending = nil
					}
				}
				if v.Pending != nil {
					for key := range v.Pending.Open {
						if muted(key) {
							v.Pending = nil
							break
						}
					}
				}
				states[d.Kind] = v
			}
			if !ch.Enabled || *ch != prior {
				delete(states, d.Kind)
			}
			c.Enabled = c.Enabled || ch.Enabled
		}
		for k := range states {
			if !seen[k] {
				delete(states, k)
			}
		}
		c.Version = old.Version + 1
		if err := persist.Save(tx, "notifications", c); err != nil {
			return err
		}
		if err := persist.Save(tx, "notification-state", noticeLedger{Channels: states}); err != nil {
			return err
		}
		return audit(tx, "admin", "notifications", "settings")
	})
}

func (s *Server) noticeAPI(mux *http.ServeMux) {
	s.noticeRuleAPI(mux)
	s.operatorHosts(mux)
	s.operatorReports(mux)
	s.adminRoute(mux, "GET /notifications", func(r *http.Request) (any, error) {
		c, e := s.noticeConfig()
		if e != nil {
			return nil, e
		}
		states, e := loadNoticeLedger(s.db, c)
		if e != nil {
			return nil, e
		}
		status := map[string]any{}
		for i := range c.Channels {
			d := &c.Channels[i].Destination
			st := states[d.Kind]
			info := map[string]any{"configured": d.Secret != "", "last": st.Last, "error": st.Error, "open": len(st.Open)}
			if st.Pending != nil {
				info["retry_at"] = st.Last.Add(5 * time.Minute)
			}
			status[d.Kind] = info
			d.Secret = ""
		}
		rows, e := s.db.Query("SELECT at,message,result FROM notice_log ORDER BY id DESC LIMIT 100")
		if e != nil {
			return nil, e
		}
		defer rows.Close()
		events := []noticeEvent{}
		for rows.Next() {
			var ev noticeEvent
			if e := rows.Scan(&ev.At, &ev.Message, &ev.Result); e != nil {
				return nil, e
			}
			events = append(events, ev)
		}
		configured := c.Destination.Secret != ""
		c.Destination.Secret = ""
		return map[string]any{"config": c, "configured": configured, "status": status, "events": events}, rows.Err()
	})
	s.adminRoute(mux, "POST /notifications", func(r *http.Request) (any, error) {
		var c noticeSettings
		if err := decode(r, &c); err != nil {
			return nil, err
		}
		return nil, s.saveNotices(c)
	})
	s.adminRoute(mux, "POST /notifications/test", func(r *http.Request) (any, error) {
		var req struct {
			Kind    string `json:"kind"`
			Version uint64 `json:"version"`
		}
		if r.ContentLength != 0 {
			if err := decode(r, &req); err != nil {
				return nil, err
			}
		}
		if !noticeDispatch.TryLock() {
			return nil, problem(409, "通知正在发送，请稍后再试")
		}
		defer noticeDispatch.Unlock()
		c, e := s.noticeConfig()
		if e != nil {
			return nil, e
		}
		if req.Version != 0 && req.Version != c.Version {
			return nil, problem(409, "通知设置已更新，请刷新后重试")
		}
		if req.Kind == "" && len(c.Channels) == 1 {
			req.Kind = c.Channels[0].Destination.Kind
		}
		ch := c.find(req.Kind)
		if !ch.Enabled {
			return nil, problem(409, "请先选择已启用并保存的通知渠道")
		}
		const msg = "测试通知，请确认当前渠道可用。"
		err := sendNotice(r.Context(), ch.Destination, msg)
		if e = s.recordNotice(req.Kind, msg, err); e != nil {
			return nil, e
		}
		if err != nil {
			return nil, problem(502, err.Error())
		}
		return nil, nil
	})
}

func sendNotice(ctx context.Context, d notify.Target, msg string) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	return d.Send(ctx, "HopAxis\n"+msg)
}

func (s *Server) recordNotice(kind, msg string, err error) error {
	result := "已发送"
	if err != nil {
		result = err.Error()
	}
	if _, e := s.db.Exec("INSERT INTO notice_log(at,message,result) VALUES(?,?,?)", time.Now().UTC().Format(time.RFC3339), msg, noticeNames[kind]+" · "+result); e != nil {
		return e
	}
	_, e := s.db.Exec("DELETE FROM notice_log WHERE id<=(SELECT MAX(id)-1000 FROM notice_log)")
	return e
}

func noticeCondition(c noticeSettings, st spec.State, now time.Time) map[string]string {
	issues := map[string]string{}
	for _, n := range st.Nodes {
		label, _ := getNode(st.Catalog, n.ID)
		if !n.Enrolled {
			continue
		}
		if !n.Online {
			if n.LastSeen != nil {
				issues["offline/"+n.ID] = label.Name + " 管理连接已离线"
			}
			continue
		}
		if n.Error != "" {
			issues["driver/"+n.ID] = label.Name + " 执行器异常，请查看诊断"
		}
		if n.MeterError != "" {
			issues["meter/"+n.ID] = label.Name + " 计量异常"
		}
		if n.Limits != nil {
			if n.Limits.UploadLimited || n.Limits.DownloadLimited {
				issues["rate/"+n.ID] = label.Name + " 已触发动态限速"
			}
			for _, l := range n.Limits.Entries {
				if l.Paused != "" {
					issues["paused/"+n.ID+"/"+l.ServiceID] = label.Name + " 入口受限 " + l.ServiceID + " (" + l.Paused + ")"
				}
			}
		}
		if res := n.Resources; res != nil && now.Sub(res.SampledAt) < time.Minute*3 {
			for labelKey, v := range map[string]*float64{"CPU": res.CPU, "内存": res.Memory, "磁盘": res.Disk} {
				if v != nil && *v >= float64(c.Threshold) {
					issues[labelKey+"/"+n.ID] = fmt.Sprintf("%s %s 使用率达到 %d%%", label.Name, labelKey, c.Threshold)
				}
			}
		}
	}
	totals := map[string]uint64{}
	for _, u := range st.Usage {
		if u.Role == "entry" && strings.HasPrefix(u.Day, now.Format("2006-01")) {
			totals[u.ServiceID] += u.RX + u.TX
		}
	}
	for _, svc := range st.Catalog.Services {
		if svc.WarnBytes > 0 && totals[svc.ID] >= svc.WarnBytes {
			issues["usage/"+svc.ID] = svc.Name + " 达到月流量预警值"
		}
	}
	return issues
}

func dailySummary(st spec.State, now time.Time) string {
	y := now.AddDate(0, 0, -1).Format(time.DateOnly)
	var rx, tx uint64
	online, count := 0, 0
	for _, n := range st.Nodes {
		if n.Online {
			online++
		}
	}
	for _, u := range st.Usage {
		if u.Role == "entry" && u.Day == y {
			rx += u.RX
			tx += u.TX
			count++
		}
	}
	traffic := "没有入口采样"
	if count > 0 {
		traffic = fmt.Sprintf("已报上传 %.3f GiB，下载 %.3f GiB", float64(rx)/(1<<30), float64(tx)/(1<<30))
	}
	return fmt.Sprintf("%s UTC 日报，%s。当前 %d/%d 个节点在线，%d 条线路。", y, traffic, online, len(st.Nodes), len(st.Catalog.Services))
}

func (s *Server) checkNotices(ctx context.Context) error {
	if !noticeDispatch.TryLock() {
		return nil
	}
	defer noticeDispatch.Unlock()
	c, e := s.noticeConfig()
	if e != nil {
		return e
	}
	schedule, e := loadOpsSchedule(s.db)
	if e != nil {
		return e
	}
	// Monitoring and history work even without a delivery channel.
	if !c.Enabled && !schedule.Enabled {
		rules, err := loadNoticeRules(s.db)
		if err != nil {
			return err
		}
		if !rules.active() {
			return s.trackHostTransitions()
		}
	}
	st, e := s.state("", true)
	if e != nil {
		return e
	}
	now := time.Now().UTC()
	next := map[string]string{}
	if c.Enabled {
		next = noticeCondition(c, st, now)
		s.auditConditions(next, now)
		if err := powerAlerts(s.db, next); err != nil {
			return err
		}
		if s.appEnabled("observe") {
			if err := addressAlerts(s.db, next); err != nil {
				return err
			}
			var checks = map[string]string{}
			if err := tgLoad(s.db, healthAlertsKey, &checks); err != nil {
				return err
			}
			for k, v := range checks {
				next[k] = v
			}
		}
		book, e := loadHostBook(s.db)
		if e != nil {
			return e
		}
		reports, e := entryBlocked(s.db, now)
		if e != nil {
			return e
		}
		opsBillConditions(book, st, reports, now, next)
		nativeQuotaAlerts(st, reports, next)
		alerts, err := s.observeAlerts()
		if err != nil {
			return err
		}
		for k, v := range alerts {
			next[k] = v
		}
	}
	var dailyErr error
	if schedule.Enabled {
		c.Daily = false
		dailyErr = s.runOpsDaily(ctx, c, schedule, st, now, sendNotice)
	}
	return errors.Join(dailyErr, s.deliverNotices(ctx, c, st, now, next, sendNotice))
}

func noticeChanges(c noticeSettings, st spec.State, now time.Time, next map[string]string, prev noticeState) *noticeBatch {
	if prev.Error != "" && now.Sub(prev.Last) < 5*time.Minute {
		return nil
	}
	if prev.Pending != nil && len(prev.Pending.PowerKeys) == 0 {
		return prev.Pending
	}
	// Rebuild a failed power warning from the current policy, so a canceled
	// operation cannot be announced later by a retry.
	if batch := powerNoticeBatch(next, prev); batch != nil {
		return batch
	}
	day, summary := prev.Day, ""
	if c.Daily && now.Hour() >= c.Hour && prev.Day != now.Format(time.DateOnly) {
		day, summary = now.Format(time.DateOnly), dailySummary(st, now)
	}
	return noticeDiff(prev.Open, next, day, summary)
}

func noticeDiff(open, next map[string]string, day, summary string) *noticeBatch {
	var list []string
	for key, val := range next {
		if open[key] != val {
			list = append(list, "告警 · "+val)
		}
	}
	for key, val := range open {
		if _, found := next[key]; !found {
			list = append(list, "已解除 · "+val)
		}
	}
	sort.Strings(list)
	if len(list) > 18 {
		list = append(list[:18], fmt.Sprintf("另有 %d 条状态变化，请查看面板。", len(list)-18))
	}
	if summary != "" {
		// Preserve the report even if a large event batch is truncated.
		list = append([]string{summary}, list...)
	}
	if len(list) == 0 {
		return nil
	}
	return &noticeBatch{Message: strings.Join(list, "\n"), Open: next, Day: day}
}

// Each channel retries its own failed batch. Never advance its cursor on
// failure, and never hold a database transaction over a network request.
func (s *Server) deliverNotices(ctx context.Context, c noticeSettings, st spec.State, now time.Time, next map[string]string, send func(context.Context, notify.Target, string) error) error {
	states, err := loadNoticeLedger(s.db, c)
	if err != nil {
		return err
	}
	if c.RouteAlerts && c.Enabled {
		s.flowAlertsFor(st, next, states, c.RouteProtocol)
	}
	muted, err := s.evaluateNoticeRules(st, now, next, states)
	if err != nil {
		return err
	}
	if e := s.filterHostAlerts(st, now, next, states); e != nil {
		return e
	}
	masks, err := s.hostDeliveryMasks(st, now, next, states)
	if err != nil {
		return err
	}
	type result struct {
		kind      string
		confirmed time.Time
		batch     *noticeBatch
		err       error
	}
	out := make(chan result, len(c.Channels))
	sent := 0
	for _, ch := range c.Channels {
		if !ch.Enabled {
			continue
		}
		d := ch.Destination
		prev := states[d.Kind]
		batch := noticeChanges(c, st, now, masks[d.Kind].visible(muted.visible(next, prev.Open), prev.Open), prev)
		if batch == nil {
			if prev.Pending != nil && len(prev.Pending.PowerKeys) > 0 && now.Sub(prev.Last) >= 5*time.Minute {
				prev.Pending = nil
				prev.Error = ""
				states[d.Kind] = prev
				if err = persist.Save(s.db, "notification-state", noticeLedger{Channels: states}); err != nil {
					return err
				}
			}
			continue
		}
		sent++
		go func() {
			err := send(ctx, d, batch.Message)
			out <- result{kind: d.Kind, batch: batch, err: err, confirmed: time.Now().UTC()}
		}()
	}
	var failures error
	for range sent {
		res := <-out
		prev := states[res.kind]
		prev.Last = now
		if res.err == nil {
			prev.acceptPower(res.batch, res.confirmed)
			prev.Open = res.batch.Open
			prev.Day = res.batch.Day
			prev.Error = ""
			prev.Pending = nil
		} else {
			prev.Error = res.err.Error()
			prev.Pending = res.batch
		}
		states[res.kind] = prev
		failures = errors.Join(failures, persist.Save(s.db, "notification-state", noticeLedger{Channels: states}), s.recordNotice(res.kind, res.batch.Message, res.err))
	}
	return failures
}
