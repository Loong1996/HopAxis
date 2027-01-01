package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type selfReceipt struct {
	Digest, ID, Job string
	Families        *selfFamilies     `json:",omitempty"`
	Rows            []selfBatchResult `json:",omitempty"`
	Response        json.RawMessage   `json:",omitempty"`
}
type selfManaged = spec.SelfManagedLimits
type selfScope struct {
	review      *selfPortReview
	targetGroup func(spec.Service) error
	protected   []string
	denied      []string
}

func (s *Server) selfScope(tx *sql.Tx, cur snapshot, r *http.Request) (selfScope, error) {
	hosts, e := s.selfManagementHosts(tx, cur.Catalog, r)
	if e != nil {
		return selfScope{}, e
	}
	p, e := loadTargetPolicy(tx)
	return selfScope{protected: hosts, denied: p.Targets, targetGroup: targetGroupCheck(tx, cur.Catalog)}, e
}

func selfCloneRule(v spec.Service) *spec.SelfRule {
	if v.Self == nil {
		r := &spec.SelfRule{Source: manualSelfSource, Mode: "fixed"}
		if v.Disabled {
			r.Stops = []string{"user"}
		}
		return r
	}
	r := *v.Self
	r.Stops = slices.Clone(r.Stops)
	return &r
}
func selfPause(v *spec.Service, reason string, on bool) {
	r := selfCloneRule(*v)
	if v.Self != nil && v.Disabled && len(r.Stops) == 0 {
		r.Stops = []string{"target_policy"}
	}
	if on {
		if !slices.Contains(r.Stops, reason) {
			r.Stops = append(r.Stops, reason)
			slices.Sort(r.Stops)
		}
	} else {
		r.Stops = slices.DeleteFunc(r.Stops, func(s string) bool { return s == reason })
	}
	v.Self = r
	v.Disabled = len(r.Stops) != 0
}

func selfLookupOption(items []selfOption, account, kind, handle string, admin bool) string {
	if admin && slices.ContainsFunc(items, func(item selfOption) bool { return item.ID == handle }) {
		return handle
	}
	return selfFind(items, account, kind, handle)
}
func selfTemplateByID(c spec.Catalog, id string) spec.Template {
	for _, t := range c.Templates {
		if t.ID == id {
			return t
		}
	}
	return spec.Template{}
}
func selfReasonList(v spec.Service) []string {
	if v.Self != nil && len(v.Self.Stops) > 0 {
		return slices.Clone(v.Self.Stops)
	}
	if v.Disabled {
		if v.Self != nil {
			return []string{"target_policy"}
		}
		return []string{"user"}
	}
	return nil
}

func selfMinLimit(a, b int) int {
	if a == 0 {
		return b
	}
	if b == 0 {
		return a
	}
	return min(a, b)
}
func selfEarlier(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	x, _ := time.Parse(time.RFC3339, a)
	y, _ := time.Parse(time.RFC3339, b)
	if x.Before(y) {
		return a
	}
	return b
}

// A draft created before independent ceilings were recorded only has
// effective values. Preserve those ceilings until an operator edits them.
func selfManagedLimits(v spec.Service) *selfManaged {
	if v.Self == nil || !v.Self.Managed {
		return nil
	}
	if v.Self.Override != nil {
		return v.Self.Override
	}
	m := &selfManaged{Up: v.UpMbps, Down: v.DownMbps}
	var limits spec.ServiceLimits
	if v.Limits != nil {
		limits = *v.Limits
		limits.ProductRate = spec.ProductRate{}
	}
	if q := v.SharedQuota; q != nil {
		limits.QuotaBytes, limits.MultiplierMilli, limits.Direction = q.QuotaBytes, q.MultiplierMilli, q.Direction
		limits.Reset, limits.ResetDay = q.Reset, q.ResetDay
		limits.ExpiresAt = selfEarlier(limits.ExpiresAt, q.ExpiresAt)
	}
	if limits != (spec.ServiceLimits{}) {
		m.Limits = &limits
	}
	return m
}

func selfGrantQuota(owner string, source selfSource) *spec.SharedQuota {
	a := source.Grant.Limits
	if a == nil || a.QuotaBytes == 0 {
		return nil
	}
	return &spec.SharedQuota{PoolID: "ss-" + identity.Hash(owner + "/" + source.ID)[:32],
		Bonus: a.Bonus.Clone(), QuotaBytes: a.QuotaBytes + source.ExtraBytes, Direction: a.Direction,
		MultiplierMilli: a.MultiplierMilli, Reset: a.Reset, ResetDay: a.ResetDay, ExpiresAt: source.Grant.ExpiresAt, Epoch: source.Epoch}
}

func selfSetLimits(v *spec.Service, source selfSource, managed *selfManaged) error {
	if managed == nil {
		managed = selfManagedLimits(*v)
	} else if v.Self == nil || !v.Self.Managed {
		return problem(403, "不能变更授权或代建参数")
	}
	g := source.Grant
	v.UpMbps, v.DownMbps = g.Up, g.Down
	limits := spec.ServiceLimits{ExpiresAt: g.ExpiresAt}
	v.GrantQuota = selfGrantQuota(v.Owner, source)
	if g.Limits != nil {
		a := g.Limits
		limits.ProductRate = a.ProductRate
		limits.MaxConnections = a.MaxConnections
		limits.MaxIPs = a.MaxIPs
		if err := v.GrantQuota.Validate(true); err != nil {
			return problem(422, err.Error())
		}
	}
	if managed != nil {
		if managed.Limits != nil && (managed.Limits.Bonus != nil || managed.Limits.ProductRate != (spec.ProductRate{})) {
			return problem(422, "不得在规则中预置赠量批次")
		}
		if err := managed.Limits.Validate(); err != nil {
			return problem(422, err.Error())
		}
		if min(managed.Up, managed.Down) < 0 || max(managed.Up, managed.Down) > 1000000 {
			return problem(422, "请核对代建规则限速")
		}
		v.Self.Override = managed
		epoch := ""
		if v.SharedQuota != nil {
			epoch = v.SharedQuota.Epoch
		}
		v.SharedQuota = nil
		v.UpMbps = selfMinLimit(v.UpMbps, managed.Up)
		v.DownMbps = selfMinLimit(v.DownMbps, managed.Down)
		if m := managed.Limits; m != nil {
			limits.ExpiresAt = selfEarlier(m.ExpiresAt, limits.ExpiresAt)
			limits.MaxConnections = selfMinLimit(m.MaxConnections, limits.MaxConnections)
			limits.MaxIPs = selfMinLimit(m.MaxIPs, limits.MaxIPs)
			if m.QuotaBytes > 0 {
				v.SharedQuota = &spec.SharedQuota{QuotaBytes: m.QuotaBytes, Direction: m.Direction, MultiplierMilli: m.MultiplierMilli, Reset: m.Reset, ResetDay: m.ResetDay, ExpiresAt: m.ExpiresAt, Epoch: epoch}
			}
		}
	}
	v.Limits = nil
	if limits != (spec.ServiceLimits{}) {
		v.Limits = &limits
	}
	return nil
}

func (cmd selfCommand) configureTarget(v *spec.Service, g selfGrant, scope selfScope, admin bool) error {
	mode := cmd.DestinationMode
	if mode == "" && g.mode() == "fixed" {
		mode = "fixed"
	}
	v.DestinationID, v.Target, v.Targets = "", "", nil
	v.Self.Policy = nil
	switch mode {
	case "fixed":
		if cmd.Targets != nil || cmd.TargetHost != "" || cmd.TargetPort != 0 {
			return problem(400, "固定落地只能提交选项编号")
		}
		v.DestinationID = selfLookupOption(g.Destinations, cmd.Account, "d", cmd.Destination, admin)
		if g.mode() == "custom" || v.DestinationID == "" {
			return problem(403, "落地不在授权范围内")
		}
		v.Self.Mode = "fixed"
	case "custom", "multi":
		if g.mode() == "fixed" {
			return problem(403, "当前授权不允许自定义落地")
		}
		if cmd.Destination != "" {
			return problem(400, "自定义落地不能同时选择固定选项")
		}
		p, e := g.policy(v.TemplateID)
		if e != nil {
			return e
		}
		p.Protected = slices.Clone(scope.protected)
		p.Denied = slices.Clone(scope.denied)
		if err := p.Validate(); err != nil {
			return problem(422, "安全策略过大，请联系管理员复核")
		}
		if mode == "multi" {
			list := cmd.Targets
			if list == nil || list.Version != 1 || len(list.Items) < 2 || cmd.TargetHost != "" || cmd.TargetPort != 0 {
				return problem(400, "请提交版本 1 的完整目标组，不能混填单个目标")
			}
			if len(list.Items) > min(g.MaxTargets, 11) {
				return problem(403, "当前授权不支持此数量的目标")
			}
			if !slices.Contains([]string{"round_robin", "random", "ip_hash", "failover"}, list.Strategy) {
				return problem(422, "未知的最终目标调度策略")
			}
			v.Targets = &spec.TargetPool{Strategy: list.Strategy}
			for _, target := range list.Items {
				address, err := p.Destination(target.Host, target.Port)
				if err != nil || slices.Contains(v.Targets.Addresses, address) {
					return problem(422, "目标组包含重复项或超出安全范围")
				}
				v.Targets.Addresses = append(v.Targets.Addresses, address)
			}
			v.Target = v.Targets.Addresses[0]
		} else {
			if cmd.Targets != nil || cmd.TargetHost == "" || cmd.TargetPort == 0 {
				return problem(400, "单个自定义落地需要目标主机与目标端口，不能混填目标组")
			}
			target, err := p.Destination(cmd.TargetHost, cmd.TargetPort)
			if err != nil {
				return problem(422, spec.ErrSelfTarget.Error())
			}
			v.Target = target
		}
		v.Self.Mode, v.Self.Policy = "custom", p
		if err := scope.checkGroup(*v); err != nil {
			return err
		}
	default:
		return problem(400, "请明确选择固定或自定义落地模式")
	}
	return nil
}

func (cmd selfCommand) catalog(cur snapshot, rec selfRecord, admin bool) (spec.Catalog, string, error) {
	return cmd.change(cur, rec, admin, selfScope{protected: planner.SelfProtectedHosts(cur.Catalog), targetGroup: targetGroupCheck(nil, cur.Catalog)})
}

func (cmd selfCommand) change(cur snapshot, rec selfRecord, admin bool, scope selfScope) (spec.Catalog, string, error) {
	c := cur.Catalog
	c.Services = slices.Clone(c.Services)
	index := -1
	counts := map[string]int{}
	for i, v := range c.Services {
		if !rec.owns(cmd.Account, v) {
			continue
		}
		counts[selfSourceID(v)]++
		if cmd.ID == v.ID {
			index = i
		}
	}
	if admin && (cmd.Action == "stop_all" || cmd.Action == "delete_all") {
		if len(counts) == 0 {
			return c, "", problem(404, "没有自助规则")
		}
		if cmd.Action == "delete_all" {
			c.Services = slices.DeleteFunc(c.Services, func(v spec.Service) bool { return rec.owns(cmd.Account, v) })
		} else {
			for i, v := range c.Services {
				if rec.owns(cmd.Account, v) {
					selfPause(&c.Services[i], "admin", true)
				}
			}
		}
		return c, "", nil
	}
	if cmd.Grant != nil || !admin && cmd.Managed != nil {
		return c, "", problem(403, "不能变更授权或代建参数")
	}
	newRule := cmd.Action == "create" || cmd.Action == "copy"
	if cmd.Action == "create" && cmd.ID != "" {
		return c, "", problem(400, "规则编号由系统分配")
	}
	if cmd.Action != "create" && index < 0 {
		return c, "", problem(404, "未找到规则")
	}
	var prior spec.Service
	if index >= 0 {
		prior = c.Services[index]
		if !admin && prior.Self != nil && prior.Self.Managed {
			return c, "", problem(403, "管理员代建的规则只供查看")
		}
	}
	id := cmd.ID
	reason := "user"
	if admin {
		reason = "admin"
	}
	switch cmd.Action {
	case "delete":
		c.Services = slices.Delete(c.Services, index, index+1)
		return c, id, nil
	case "stop":
		v := &c.Services[index]
		if v.Self == nil && !admin {
			v.Disabled = true
		} else {
			selfPause(v, reason, true)
		}
		return c, id, nil
	case "create", "copy", "start", "restart", "update", "move":
	default:
		return c, id, problem(400, "不支持的操作")
	}
	src := rec.sourceHandle(cmd.Account, cmd.Source)
	if index >= 0 && cmd.Source == "" {
		src = rec.source(selfSourceID(prior))
	}
	if !src.usable(c) {
		return c, id, problem(403, "自助授权不可用或已到期，请联系管理员")
	}
	moving := cmd.Action == "move"
	cross := index >= 0 && selfSourceID(prior) != src.ID
	if moving && !cross {
		return c, id, problem(400, "请指定另一份有效授权")
	}
	if cross {
		if (!moving && cmd.Action != "copy") || admin || !selfCanMove(prior) || cmd.Managed != nil {
			return c, id, problem(403, "当前规则不允许切换授权")
		}
		if scope.review == nil {
			return c, id, problem(409, "跨授权操作需先预览并确认")
		}
		if cmd.Action == "copy" && !rec.source(selfSourceID(prior)).usable(c) {
			return c, id, problem(403, "原授权已失效，请使用迁移")
		}
	}
	g := src.Grant
	if newRule || moving {
		if g.Limit != 0 && counts[src.ID] >= g.Limit {
			return c, id, problem(409, "本授权规则数量已达上限")
		}
		id = "ss-" + identity.Random()
		if newRule {
			index = len(c.Services)
			c.Services = append(c.Services, spec.Service{})
		}
		c.Services[index] = spec.Service{ID: id, Owner: "selfservice-" + cmd.Account}
	}
	v := &c.Services[index]
	rule := selfCloneRule(*v)
	rule.Source = src.ID
	rule.IX = g.IX != nil
	rule.Fronts = nil
	if rule.IX {
		if len(src.Fronts) == 0 || len(src.Fronts) > g.IX.MaxIPs {
			return c, id, problem(409, "请先为本份纯 IX 订阅绑定前置 IP")
		}
		rule.Fronts = slices.Clone(src.Fronts)
	}
	if moving {
		rule.Created = selfCloneRule(prior).Created
		// Retire only the former grant's holds. A customer pause survives.
		if slices.Contains(selfReasonList(prior), "user") {
			rule.Stops = []string{"user"}
			v.Disabled = true
		}
	}
	if newRule {
		rule.Created = time.Now().UTC()
		rule.Managed = admin && cmd.Managed != nil
		if cmd.Action == "copy" && prior.Disabled {
			if stops := selfReasonList(prior); len(stops) != 1 || stops[0] != "user" {
				return c, id, problem(403, "受限停用的规则不可复制")
			}
			rule.Stops = []string{"user"}
			v.Disabled = true
		}
	}
	v.Self = rule
	if cmd.Action == "start" || cmd.Action == "restart" {
		if cmd.Action == "restart" && v.Disabled {
			return c, id, problem(409, "已停用的规则不可重启")
		}
		if cmd.Action == "start" {
			if !admin && slices.Contains(rule.Stops, "admin") {
				return c, id, problem(403, "管理员已停用此规则")
			}
			if admin && v.Disabled && (len(rule.Stops) == 0 || slices.Contains(rule.Stops, "target_policy")) {
				// A target-policy job can be superseded by a billing pause
				// or grant renewal. Only an explicit admin start may drop
				// that hold. Both the planner and current deny list remain
				// mandatory and other stops retain their own owner.
				selfPause(v, "target_policy", false)
			} else if v.Disabled && len(rule.Stops) == 0 {
				return c, id, problem(409, "规则受其他停用原因保护")
			}
			selfPause(v, reason, false)
			if v.Disabled && !admin {
				return c, id, problem(409, "规则仍有其他停用原因")
			}
		} else {
			v.RestartToken = identity.Random()
		}
		if !selfRuleAllowed(c, g, *v) {
			return c, id, problem(403, "原规则已超出当前授权范围")
		}
		if v.Self.Mode == "custom" {
			p, e := g.policy(v.TemplateID)
			if e != nil {
				return c, id, e
			}
			p.Protected, p.Denied = scope.protected, scope.denied
			if p.CheckAddress(v.Target) != nil || v.Targets != nil && slices.ContainsFunc(v.Targets.Addresses, func(raw string) bool { return p.CheckAddress(raw) != nil }) {
				return c, id, selfRelayConflictError()
			}
			v.Self.Policy = p
			if err := scope.checkGroup(*v); err != nil {
				return c, id, err
			}
		}
		if e := selfSetLimits(v, src, nil); e != nil {
			return c, id, e
		}
		return c, id, nil
	}
	if !selfName(cmd.Name) {
		return c, id, problem(422, "名称须为 1–60 字，不能包含控制字符或首尾空格")
	}
	v.Name = cmd.Name
	v.TemplateID = selfLookupOption(g.Templates, cmd.Account, "t", cmd.Template, admin)
	if v.TemplateID == "" {
		return c, id, problem(403, "线路模板超出本授权范围")
	}
	t := selfTemplateByID(c, v.TemplateID)
	if err := cmd.setFamilies(v, prior, t); err != nil {
		return c, id, err
	}
	protocols := g.protocols(t)
	proto := cmd.Protocol
	if proto == "" && len(protocols) == 1 {
		proto = protocols[0]
	}
	if !slices.Contains(protocols, proto) {
		return c, id, problem(403, "该协议不在本模板的授权范围内")
	}
	rule.Protocol = proto
	rule.Proxy = cmd.Proxy
	if rule.Proxy == "inherit" {
		rule.Proxy = ""
	}
	if rule.Proxy != "" && (!g.AllowProxy || proto != "tcp" || !slices.Contains([]string{"v1", "v2", "off"}, rule.Proxy)) {
		return c, id, problem(403, "本授权只允许在获准的 TCP 规则上覆盖 PROXY 发送方式")
	}
	if e := cmd.configureTarget(v, g, scope, admin); e != nil {
		return c, id, e
	}
	skip, oldPort := cmd.ID, prior.Port
	if newRule {
		skip, oldPort = "", 0
	}
	port, e := cmd.pickPort(cur, src, t, proto, skip, oldPort, scope.review)
	if e != nil {
		return c, id, e
	}
	v.Port = port
	if !selfAllowed(g, *v) || src.ReservedFirst > 0 && (v.Port < src.ReservedFirst || v.Port > src.ReservedLast) {
		return c, id, problem(403, "模板、落地或入口端口超出授权范围")
	}
	if e := selfSetLimits(v, src, cmd.Managed); e != nil {
		return c, id, e
	}
	if v.Self.Managed && cmd.Managed != nil {
		if selfIndependentExpired(*v) {
			return c, id, problem(422, "授权到期时间须为未来的带时区时间")
		}
		if slices.Contains(v.Self.Stops, "expired") {
			// Editing a stopped rule never opens the port implicitly.
			selfPause(v, "admin", true)
			selfPause(v, "expired", false)
		}
	}
	if !g.extended() && v.GrantQuota == nil && rule.Mode == "fixed" && rule.Proxy == "" && !rule.Managed && src.ID == manualSelfSource && len(rule.Stops) == 0 && proto == t.Protocol {
		v.Self = nil
	}
	return c, id, nil
}

func selfServiceRequestHash(cmd selfCommand) string {
	b, _ := json.Marshal(cmd)
	return identity.Hash(string(b))
}
func selfReplay(tx *sql.Tx, cmd selfCommand, admin bool) (any, error) {
	if cmd.Key == "" || cmd.Preview {
		return nil, nil
	}
	if !commerceKey.MatchString(cmd.Key) {
		return nil, problem(400, "请求标识无效")
	}
	var rec selfReceipt
	err := persist.Load(tx, selfReceiptKey(cmd, admin), &rec)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if rec.Digest != selfServiceRequestHash(cmd) {
		return nil, problem(409, "重试内容已改变，请重新确认")
	}
	if len(rec.Response) > 0 {
		return rec.Response, nil
	}
	job, err := read[spec.Job](tx, "SELECT body FROM jobs WHERE id=?", rec.Job)
	if err != nil {
		return nil, err
	}
	if len(rec.Rows) > 0 {
		return selfBatchReply(rec.Rows, job.Status), nil
	}
	return rec.reply(job.Status), nil
}
func selfReceiptKey(cmd selfCommand, admin bool) string {
	who := "portal/"
	if admin {
		who = "admin/"
	}
	return "selfservice-receipt/" + identity.Hash(who+cmd.Account+"/"+cmd.Key)
}
func (s *Server) selfExternal(tx *sql.Tx, account string, cmd selfCommand, apply bool) (any, error) {
	if account == "" || cmd.Account != "" && cmd.Account != account || !s.appEnabled("commerce") {
		return nil, problem(403, "未获授权的账号")
	}
	// An old successful receipt must not let a revoked customer inspect
	// a result via another channel whose session is still being retired.
	var enabled bool
	var sponsor sql.NullString
	if tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", account).Scan(&enabled, &sponsor) != nil || !enabled {
		return nil, problem(403, "未获授权的账号")
	}
	if !allowSelfRequest(account) {
		return nil, problem(429, "操作过于频繁，请稍后再试")
	}
	cmd.Account = account
	cmd.Preview = !apply
	raw, e := json.Marshal(cmd)
	var fields map[string]json.RawMessage
	if e != nil || json.Unmarshal(raw, &fields) != nil || selfFields(cmd, fields) != nil {
		return nil, problem(400, "操作字段不匹配")
	}
	if !slices.Contains([]string{"create", "update", "start", "stop", "restart", "copy", "delete"}, cmd.Action) {
		return nil, problem(403, "仅允许本人普通规则操作")
	}
	return s.selfExecute(tx, nil, cmd, false)
}

func (s *Server) selfExecute(tx *sql.Tx, r *http.Request, cmd selfCommand, admin bool) (any, error) {
	if !admin && r != nil {
		account, err := commercePrincipal(tx, r)
		if err != nil || account != cmd.Account {
			return nil, problem(401, "登录状态已变更")
		}
		if !cmd.Preview {
			if err := supportSelfAction(tx, r, cmd.Action, cmd.ID); err != nil {
				return nil, err
			}
		}
	}
	if cmd.Account == "" {
		return nil, problem(400, "请提交确认时的账户")
	}
	if result, err := selfReplay(tx, cmd, admin); err != nil || result != nil {
		return result, err
	}
	cur, rec, err := cmd.check(tx, r, admin)
	if err != nil {
		return nil, err
	}
	switch cmd.Action {
	case "ix_fronts":
		return selfIXFronts(tx, cmd, cur, rec, admin)
	case "display_date":
		if !admin || cmd.ID == "" || !commerceKey.MatchString(cmd.Key) || cmd.Preview || !slices.ContainsFunc(cur.Catalog.Services, func(v spec.Service) bool { return v.ID == cmd.ID && rec.owns(cmd.Account, v) }) {
			return nil, problem(403, "请由管理员选择本账户的规则")
		}
		if cmd.DisplayDate == "" {
			delete(rec.DisplayDates, cmd.ID)
		} else {
			at, e := time.Parse(time.RFC3339, cmd.DisplayDate)
			if e != nil || at.Unix() < 0 || at.After(time.Now()) {
				return nil, problem(422, "创建日期应在 1970 年至当前时间之间")
			}
			if rec.DisplayDates == nil {
				rec.DisplayDates = map[string]time.Time{}
			}
			rec.DisplayDates[cmd.ID] = at.UTC()
		}
		rec.Version++
		if e := persist.Save(tx, "selfservice/"+cmd.Account, rec); e != nil {
			return nil, e
		}
		if e := audit(tx, "admin", "selfservice_display_date", cmd.Account+"/"+cmd.ID+"/"+cmd.DisplayDate); e != nil {
			return nil, e
		}
		return map[string]string{"status": "succeeded"}, persist.Save(tx, selfReceiptKey(cmd, true), selfReceipt{Digest: selfServiceRequestHash(cmd), Response: []byte(`{"status":"succeeded"}`)})
	case "reset":
		return selfResetUsage(tx, r, cmd, cur, rec, admin)
	case "batch":
		return s.selfBatchAction(tx, r, cmd, cur, rec, admin)
	case "group", "layout", "meter_offer", "meter_claim", "meter_return":
		var result any
		if cmd.Action == "group" || cmd.Action == "layout" {
			result, err = selfGroupChange(tx, cmd, rec, cur.Catalog, admin)
		} else {
			result, err = s.selfMeterAction(tx, cmd, cur, rec, admin)
		}
		if err == nil && cmd.Key != "" && !cmd.Preview {
			body, e := json.Marshal(result)
			if e != nil {
				return nil, e
			}
			err = persist.Save(tx, selfReceiptKey(cmd, admin), selfReceipt{Digest: selfServiceRequestHash(cmd), Response: body})
		}
		return result, err
	}
	scope, err := s.selfScope(tx, cur, r)
	if err != nil {
		return nil, err
	}
	scope.review, err = cmd.portReview(tx, r, admin)
	if err != nil {
		return nil, err
	}
	c, id, err := cmd.change(cur, rec, admin, scope)
	if err != nil {
		return nil, err
	}
	if reflect.DeepEqual(c.Services, cur.Catalog.Services) {
		return nil, problem(409, "规则没有变化，请刷新后重试")
	}
	actor := "selfservice:portal:" + cmd.Account
	if admin {
		actor = "selfservice:admin:" + cmd.Account
	}
	result, err := selfDeploy(tx, actor, cmd, cur, rec, c, id, admin)
	if err != nil {
		return nil, err
	}
	return result, scope.review.finish(tx, cmd, admin, result)
}

func selfDeploy(tx *sql.Tx, actor string, cmd selfCommand, cur snapshot, rec selfRecord, c spec.Catalog, id string, admin bool) (any, error) {
	for _, src := range rec.Sources {
		if err := selfSplitRate(&c, cmd.Account, src); err != nil {
			return nil, err
		}
	}
	c, err := planner.ResolveCatalog(c)
	if err != nil {
		return nil, problem(409, "无法生成配置，请核对资源组合与模板")
	}
	if err := authorizeRemoval(tx, actor, cur.Catalog, c); err != nil {
		return nil, problem(409, "资源已受保护，请刷新或联系管理员核对目标策略")
	}
	plan, err := planner.Build(c, cur.Plan)
	if err != nil {
		return nil, problem(409, "无法生成配置，请检查端口占用、映射及资源组合")
	}
	if err = checkAccountCatalog(tx, cmd.Account, cur.Catalog, c); err != nil {
		return nil, err
	}
	// Batch edits and automatic balance recovery can change sibling
	// shares even without a single target service. Verify each changed
	// product entry once and do not require an unrelated node to be online.
	prior := make(map[string]*spec.ServiceLimits)
	for _, l := range cur.Plan.Listeners {
		if l.UsesProductRate() {
			prior[l.ID] = l.Limits
		}
	}
	checked := map[string]bool{}
	for _, l := range plan.Listeners {
		if !l.UsesProductRate() || checked[l.NodeID] || reflect.DeepEqual(prior[l.ID], l.Limits) {
			continue
		}
		state, e := status(tx, l.NodeID)
		if e != nil {
			return nil, e
		}
		if !slices.Contains(state.Drivers, spec.AccountPolicyFeature) {
			return nil, problem(409, "请联系管理员升级商品入口节点")
		}
		checked[l.NodeID] = true
	}
	var changed spec.Service
	for _, v := range c.Services {
		if v.ID == id {
			changed = v
			break
		}
	}
	if changed.ID != "" {
		if err := checkSelfSelection(tx, cmd, rec, cur, changed); err != nil {
			return nil, err
		}
	}
	if changed.ID != "" && !changed.Disabled {
		if err := checkAccountEntries(tx, cmd.Account, id, plan); err != nil {
			return nil, err
		}
	}
	offered := rec
	if changed.ID != "" {
		offered.Grant = rec.source(selfSourceID(changed)).Grant
	}
	if err := selfCheckRoutes(cur.Plan, plan, offered, id); err != nil {
		return nil, err
	}
	if cmd.Action != "billing" {
		if e := selfMeterChanged(tx, rec, cmd, cur, c, plan); e != nil {
			return nil, e
		}
	}
	nodes, err := required(tx, cur.Plan, plan)
	if err != nil {
		return nil, problem(409, "节点离线、缺少安全能力或正在维护，请联系管理员")
	}
	families := selfEffectiveFamilies(changed, selfTemplateByID(c, changed.TemplateID))
	if cmd.Preview {
		return map[string]any{
			"listen_family": families.Listen, "target_family": families.Target,
			"status": "preview", "count": 1, "disabled": changed.Disabled,
			"port": changed.Port, "public_ports": selfReviewPorts(plan, id),
			"source": rec.source(selfSourceID(changed)).handle(cmd.Account),
			"up":     changed.UpMbps, "down": changed.DownMbps,
		}, nil
	}
	j := spec.Job{ID: identity.Random(), Actor: actor, Changes: plan.Changes, Nodes: nodes, Status: "pending", CreatedAt: time.Now().UTC()}
	row, err := tx.Exec("INSERT INTO jobs(id,body) VALUES(?,?)", j.ID, "{}")
	if err != nil {
		return nil, err
	}
	if j.Revision, err = row.LastInsertId(); err != nil {
		return nil, err
	}
	next := snapshot{Revision: j.Revision, Catalog: c, Plan: plan}
	d := deployment{Job: j, Previous: cur, Next: next}
	object := selfAuditObject(cmd.Account, id, j.ID, cur.Catalog, c)
	if cmd.Action == "move" {
		object += " from=" + selfAuditObject(cmd.Account, cmd.ID, j.ID, cur.Catalog, c)
	}
	if err = audit(tx, actor, "selfservice_"+cmd.Action, object); err != nil {
		return nil, err
	}
	if err = d.advance(tx); err != nil {
		return nil, problem(409, "暂时无法下发规则，请联系管理员")
	}
	owned := map[string]bool{}
	for _, v := range cur.Catalog.Services {
		if rec.owns(cmd.Account, v) {
			owned[v.ID] = true
		}
	}
	if cmd.Action == "move" {
		rec.moveGroups(cur, cmd, id)
	}
	if cmd.Action == "create" || cmd.Action == "copy" || cmd.Action == "move" {
		owned[id] = true
	}
	var batch []selfBatchResult
	if cmd.Action == "batch" {
		for _, v := range c.Services {
			if rec.owns(cmd.Account, v) {
				owned[v.ID] = true
			}
		}
		rec.LastBatchJob = j.ID
		batch = rec.LastBatch
	}
	rec.Owned = owned
	if selfIndependentExpiry(changed) != "" {
		if err = scheduleSelfDeadlines(tx, cmd.Account, rec, rec.Grant, []spec.Service{changed}, true); err != nil {
			return nil, err
		}
	}
	if rec.History == nil {
		rec.History = map[string]string{}
	}
	for _, catalog := range []spec.Catalog{cur.Catalog, c} {
		for _, v := range catalog.Services {
			if rec.owns(cmd.Account, v) {
				rec.History[v.ID] = selfSourceID(v)
			}
		}
	}
	rec.Job = j.ID
	rec.Version++
	receipt := selfReceipt{ID: id, Job: j.ID, Rows: batch, Digest: selfServiceRequestHash(cmd)}
	if changed.ID != "" {
		receipt.Families = &families
	}
	if cmd.Key != "" {
		if err := persist.Save(tx, selfReceiptKey(cmd, admin), receipt); err != nil {
			return nil, err
		}
	}
	return receipt.reply(d.Job.Status), persist.Save(tx, "selfservice/"+cmd.Account, rec)
}
