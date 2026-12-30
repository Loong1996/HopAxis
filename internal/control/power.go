package control

import (
	"database/sql"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/crypto/bcrypt"
)

const powerBookKey = "operator/power-v1"

type powerRule struct {
	Version   uint64 `json:"version"`
	Enabled   bool   `json:"enabled"`
	Threshold uint64 `json:"threshold"`
	Delay     int    `json:"delay_seconds"`
	Since     int64  `json:"since,omitempty"`
	Period    string `json:"period,omitempty"`
	Reset     string `json:"reset,omitempty"`
	Stage     string `json:"stage"`
	Reason    string `json:"reason,omitempty"`
}
type powerPolicy struct {
	powerRule
	QuotaVersion                             uint64
	LastRaw                                  uint64
	ClaimedUntil                             string
	Identity, Scope, Boot, Permit, Authority string
	Challenge                                *spec.PowerChallenge
}
type powerBook map[string]*powerPolicy
type powerView struct {
	powerRule
	Warned    int64  `json:"warned_at,omitempty"`
	Node      string `json:"node"`
	Review    string `json:"review"`
	Current   string `json:"current"`
	Used      uint64 `json:"used"`
	Raw       uint64 `json:"raw"`
	Minimum   uint64 `json:"minimum"`
	Interface string `json:"interface"`
	Impact    int    `json:"listeners"`
	Entries   int    `json:"entries"`
	Blocked   string `json:"blocked,omitempty"`
	MFA       bool   `json:"mfa"`
}
type powerCommand struct {
	Node      string `json:"node"`
	Action    string `json:"action"`
	Threshold uint64 `json:"threshold"`
	Delay     int    `json:"delay_seconds"`
	Review    string `json:"review"`
	Confirm   string `json:"confirm"`
	Password  string `json:"password"`
	OTP       string `json:"otp"`
}

func powerLoad(db persist.DB) (powerBook, error) {
	v := powerBook{}
	e := tgLoad(db, powerBookKey, &v)
	return v, e
}
func powerCancel(tx *sql.Tx, ids []string, reason string) error {
	if len(ids) == 0 {
		return nil
	}
	b, e := powerLoad(tx)
	if e != nil {
		return e
	}
	changed := false
	for _, id := range ids {
		if p := b[id]; p != nil && p.Enabled {
			p.Enabled = false
			p.Challenge = nil
			p.Stage = "canceled"
			p.Reason = reason
			p.Version++
			if e := audit(tx, "system", "power_canceled", id); e != nil {
				return e
			}
			changed = true
		}
	}
	if changed {
		return persist.Save(tx, powerBookKey, b)
	}
	return nil
}
func powerScope(cur snapshot, id string) string {
	n, _ := getNode(cur.Catalog, id)
	return memberHash([]any{n, listeners(cur.Plan, id)})
}
func powerLatest(id string) string { return "operator/power-sample/" + id }
func powerSampleValid(r spec.PowerReport, at time.Time) bool {
	return r.State == "eligible" && len(r.Permit) == 64 && len(r.Boot) == 64 && r.Boot != spec.BootProof() && r.Minimum > 0 &&
		r.Sample > 0 && r.Sample <= at.Unix()+1 && at.Unix()-r.Sample <= 15 && r.Interface != "" && len(r.Interface) <= 64
}
func powerBilling(tx *sql.Tx, id string, now time.Time) (*dispatchReport, error) {
	policies, e := loadDispatch(tx)
	if e != nil {
		return nil, e
	}
	p := policies[id]
	if !p.Rule.Enabled || p.Rule.Interface == "" {
		return nil, nil
	}
	reports, e := dispatchReports(tx, map[string]dispatchPolicy{id: p}, now, true)
	return reports[id], e
}
func powerInspection(tx *sql.Tx, id string, now time.Time) (powerView, spec.PowerReport, error) {
	v := powerView{Node: id}
	var sample spec.PowerReport
	cur, e := current(tx)
	if e != nil {
		return v, sample, e
	}
	if _, ok := getNode(cur.Catalog, id); !ok {
		return v, sample, problem(404, "未找到主机")
	}
	cfg, e := powerLoad(tx)
	if e != nil {
		return v, sample, e
	}
	if p := cfg[id]; p != nil {
		v.powerRule = p.powerRule
		if p.Since > 0 && p.Enabled {
			cfg, err := loadNotices(tx)
			if err != nil {
				return v, sample, err
			}
			if v.Warned, err = powerWarnedAt(tx, cfg, id, p); err != nil {
				return v, sample, err
			}
		}
	} else {
		v.Stage = "off"
		v.Delay = 300
	}
	for _, l := range cur.Plan.Listeners {
		if l.NodeID == id {
			v.Impact++
			if l.Role == "entry" {
				v.Entries++
			}
		}
	}
	if e = tgLoad(tx, powerLatest(id), &sample); e != nil {
		return v, sample, e
	}
	v.Minimum = sample.Minimum
	st, e := status(tx, id)
	if e != nil {
		return v, sample, e
	}
	d, e := powerBilling(tx, id, now)
	if e != nil {
		return v, sample, e
	}
	factor, e := readAdminFactor(tx)
	if e != nil {
		return v, sample, e
	}
	v.MFA = factor.Mode == "enabled"
	if d != nil {
		v.Used = d.Used
		v.Raw = d.Raw
		v.Current = d.Start
		v.Interface = d.Interface
		if v.Threshold == 0 {
			v.Threshold = d.QuotaBytes
		}
	}
	switch {
	case d == nil:
		v.Blocked = "请先在调度额度为此主机指定一张网卡并开启计量策略"
	case !st.Enrolled || !st.Online || st.Diverged || st.Error != "":
		v.Blocked = "主机离线、尚未接入或配置异常"
	case !slices.Contains(st.Drivers, spec.PowerFeature):
		v.Blocked = "节点没有明确授予整机关机权限"
	case sample.Boot == spec.BootProof() && sample.Boot != "":
		v.Blocked = "控制器所在主机禁止关机"
	case !powerSampleValid(sample, now) || sample.Interface != d.Interface:
		v.Blocked = "许可未生效、网卡不符或缺少近期采样"
	case d.Gap || !d.Reported:
		v.Blocked = "本期用量缺失或不完整"
	case cfg[id] != nil && cfg[id].ClaimedUntil > d.Start:
		v.Blocked = "该节点本期已提交过关机指令"
	default:
		v.Review = memberHash([]any{id, v.Version, d.Version, d.Start, d.Interface, sample.Permit, sample.Boot, powerScope(cur, id)})
	}
	return v, sample, nil
}
func (s *Server) configurePower(tx *sql.Tx, c powerCommand, now time.Time) error {
	if c.Action == "stop" {
		return powerCancel(tx, []string{c.Node}, "管理员已紧急取消")
	}
	view, grant, e := powerInspection(tx, c.Node, now)
	if e != nil {
		return e
	}
	if c.Action != "enable" || view.Blocked != "" || c.Review == "" || c.Review != view.Review || c.Confirm != "POWER OFF "+c.Node {
		return problem(409, "请先完成预演，重新核对授权、主机和业务影响")
	}
	if c.Delay < 120 || c.Delay > 86400 || c.Threshold < grant.Minimum || c.Threshold > 1<<53-1 || c.Threshold <= max(view.Used, view.Raw) {
		return problem(422, "阈值必须达到本机下限且高于当前读数，预警期 120–86400 秒")
	}
	if !s.appEnabled("notifications") {
		return problem(409, "请先开启通知并配置预警渠道")
	}
	notices, e := loadNotices(tx)
	if e != nil {
		return e
	}
	if !hasPowerChannel(notices) {
		return problem(409, "至少需要一个已开启的预警渠道")
	}
	factor, e := readAdminFactor(tx)
	if e != nil {
		return e
	}
	if factor.Mode == "enabled" {
		if e = factor.consume(tx, c.OTP); e != nil {
			return e
		}
		if e = persist.Save(tx, adminFactorKey, factor); e != nil {
			return e
		}
	}
	cur, e := current(tx)
	if e != nil {
		return e
	}
	d, e := powerBilling(tx, c.Node, now)
	if e != nil {
		return e
	}
	fp, e := streamPeerID(tx, c.Node)
	if e != nil {
		return e
	}
	book, e := powerLoad(tx)
	if e != nil {
		return e
	}
	p := powerPolicy{powerRule: powerRule{Version: view.Version + 1, Enabled: true, Threshold: c.Threshold, Delay: c.Delay, Stage: "watching", Period: d.Start, Reset: d.Reset}, LastRaw: d.Raw, QuotaVersion: d.Version, Identity: fp, Scope: powerScope(cur, c.Node), Boot: grant.Boot, Permit: grant.Permit}
	if prior := book[c.Node]; prior != nil {
		p.ClaimedUntil = prior.ClaimedUntil
	}
	book[c.Node] = &p
	if e = persist.Save(tx, powerBookKey, book); e != nil {
		return e
	}
	return audit(tx, "admin", "power_enabled", c.Node)
}
func powerFreshHost(b *spec.Batch, day, iface string) bool {
	if b == nil {
		return false
	}
	for _, u := range b.Usage {
		if u.Role == "host" && u.Day == day && u.ListenerID == iface && u.ServiceID == "" && !u.Incomplete && (u.TX > 0 || u.RX > 0) {
			return true
		}
	}
	return false
}

func (s *Server) powerExchange(tx *sql.Tx, r spec.Report, out *spec.Reply, fp string, now time.Time, fresh, busy bool) error {
	if !slices.Contains(r.Status.Drivers, spec.PowerFeature) {
		return nil
	}
	out.Features = append(out.Features, spec.PowerFeature)
	if r.Power == nil {
		return nil
	}
	node := r.Status.ID
	sample := *r.Power
	if len(sample.Interface) > 64 || len(sample.Permit) > 64 || len(sample.Boot) > 64 || len(sample.Ready) > 26 || len(sample.Receipt) > 26 ||
		!slices.Contains([]string{"eligible", "permission", "platform"}, sample.State) || !slices.Contains([]string{"", "accepted", "claimed", "failed"}, sample.Outcome) {
		return problem(400, "电源许可回执格式错误")
	}
	if err := persist.Save(tx, powerLatest(node), sample); err != nil {
		return err
	}
	book, e := powerLoad(tx)
	if e != nil {
		return e
	}
	p := book[node]
	if p == nil {
		return nil
	}
	save := func(action string) error {
		if e := persist.Save(tx, powerBookKey, book); e != nil {
			return e
		}
		if action != "" {
			return audit(tx, "system", action, node+" "+p.Period)
		}
		return nil
	}
	if p.Stage == "issued" && p.Challenge != nil && sample.Receipt == p.Challenge.ID && sample.Outcome != "" {
		p.Stage = sample.Outcome
		p.Version++
		return save("power_" + sample.Outcome)
	}
	if !p.Enabled {
		return nil
	}
	cancel := func(why string) error { return powerCancel(tx, []string{node}, why) }
	if !powerSampleValid(sample, now) || fp != p.Identity || sample.Boot != p.Boot || sample.Permit != p.Permit || !s.appEnabled("notifications") {
		return cancel("身份、本机授权或采样已变化，重新预演后方可启用")
	}
	if r.Status.Error != "" || r.Status.MeterError != "" || r.Status.Diverged {
		return cancel("新采样存在缺口或执行异常")
	}
	if !fresh && p.Challenge == nil {
		return nil
	}
	d, e := powerBilling(tx, node, now)
	if e != nil {
		return e
	}
	if d == nil || d.Gap || !d.Reported || d.Version != p.QuotaVersion || sample.Interface != d.Interface || p.ClaimedUntil > d.Start {
		return cancel("账期策略、人工校正或计量状态已变化")
	}
	if p.Period != d.Start {
		p.Period = d.Start
		p.Reset = d.Reset
		p.LastRaw = d.Raw
		p.Since = 0
		p.Stage = "watching"
		p.Challenge = nil
		p.Version++
		return save("power_period")
	}
	if p.Challenge == nil && !powerFreshHost(r.Batch, now.UTC().Format(time.DateOnly), d.Interface) {
		return nil
	}
	if d.Used < p.Threshold || d.Raw < p.Threshold {
		p.LastRaw = d.Raw
		p.Since = 0
		p.Challenge = nil
		p.Stage = "watching"
		return save("")
	}
	cur, e := current(tx)
	if e != nil {
		return e
	}
	if p.Scope != powerScope(cur, node) {
		return cancel("共享业务范围变化，需要重新授权")
	}
	c, e := loadNotices(tx)
	if e != nil {
		return e
	}
	if !hasPowerChannel(c) {
		return cancel("预警渠道已关闭")
	}
	if p.Since == 0 {
		if d.Raw <= p.LastRaw {
			return nil
		}
		p.Stage = "warning"
		p.Since = now.Unix()
		p.LastRaw = d.Raw
		p.Version++
		return save("power_warning")
	}
	if now.Unix() < p.Since+int64(p.Delay) || busy || out.Target != nil || out.Maintenance != nil || out.Kernels != nil {
		return nil
	}
	warned, e := powerWarnedAt(tx, c, node, p)
	if e != nil {
		return e
	}
	if warned == 0 || now.Unix() < warned+int64(p.Delay) {
		if p.Challenge != nil {
			return cancel("预警投递凭据已变化，本期指令取消")
		}
		return nil
	}
	end, e := time.Parse(time.DateOnly, d.Reset)
	if e != nil || end.Unix() <= now.Unix()+25 {
		return nil
	}
	if p.Challenge == nil || now.Unix() >= p.Challenge.Expires {
		if !fresh || d.Raw <= p.LastRaw || !powerFreshHost(r.Batch, now.UTC().Format(time.DateOnly), d.Interface) {
			return nil
		}
		p.Challenge = &spec.PowerChallenge{ID: identity.Random(), Node: node, Period: d.Start, Reset: d.Reset, Boot: p.Boot, Permit: p.Permit, Interface: d.Interface, Threshold: p.Threshold, Reading: min(d.Used, d.Raw), Expires: now.Unix() + 20}
		p.Stage = "confirming"
		p.Version++
		out.Power = p.Challenge
		return save("power_recheck")
	}
	if sample.Ready != p.Challenge.ID || p.Challenge.Reading > min(d.Used, d.Raw) || sample.Sample < p.Since {
		return nil
	}
	// One durable claim per Node and window, before the HTTP response. A
	// lost response consumes this period; neither reboot nor a retry repeats it.
	command := *p.Challenge
	command.Execute = true
	out.Power = &command
	p.ClaimedUntil = d.Reset
	p.Stage = "issued"
	p.Enabled = false
	p.Version++
	return save("power_issued")
}
func powerWarningMessage(id string, p *powerPolicy) string {
	return "主机 " + id + " 在 " + time.Unix(p.Since, 0).UTC().Format(time.RFC3339) + " 达到整机关机阈值。渠道接收告警后至少等待 " + strconv.Itoa(p.Delay) + " 秒，请到主机保护取消。关机后需外部开机。"
}
func powerAlerts(db persist.DB, next map[string]string) error {
	v, e := powerLoad(db)
	if e != nil {
		return e
	}
	for id, p := range v {
		if p.Enabled && (p.Stage == "warning" || p.Stage == "confirming") {
			next["power/"+id] = powerWarningMessage(id, p)
		}
	}
	return nil
}
func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /host-power", func(r *http.Request) (any, error) {
			var view powerView
			e := s.db.Update(func(tx *sql.Tx) error {
				var e error
				view, _, e = powerInspection(tx, r.URL.Query().Get("node"), time.Now())
				return e
			})
			return view, e
		})
		s.adminRoute(m, "POST /host-power", func(r *http.Request) (any, error) {
			var c powerCommand
			if e := decode(r, &c); e != nil {
				return nil, e
			}
			session := browserHash(r, cookieName)
			if c.Action == "enable" {
				if !s.factorAttempt("power/"+session) || len(c.Password) > 72 || bcrypt.CompareHashAndPassword(s.auth.PasswordHash, []byte(c.Password)) != nil {
					return nil, problem(403, "管理员身份验证失败")
				}
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if !time.Now().Before(s.sessions[session]) {
				return nil, problem(401, "登录已过期")
			}
			return map[string]bool{"saved": true}, s.db.Update(func(tx *sql.Tx) error { return s.configurePower(tx, c, time.Now().UTC()) })
		})
	}})
	registerRollbackCheck("power", func(db persist.DB) ([]string, error) {
		b, e := powerLoad(db)
		if e != nil {
			return nil, e
		}
		for _, p := range b {
			if p.Enabled {
				return []string{"请先取消所有整机关机授权"}, nil
			}
		}
		return nil, nil
	})
}
