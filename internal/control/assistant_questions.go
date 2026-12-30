package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var guideLabels = map[string]string{
	"transport": "选择隧道协议。", "cidr": "填写一个允许访问的来源网段，如 192.0.2.10/32，不允许 /0。", "side": "选择入口组或出口组。", "members": "选择一个成员或用英文逗号分隔多个节点 ID。", "target": "选择已有的固定落地。", "days": "每期多少天？请填 1 至 3650。", "price": "每期价格为多少分？请输入非负整数。", "stock": "填写库存，0 表示不限。", "limit": "每位用户的规则数上限是多少？", "metered": "选择已开启入口计量的模板。", "double": "新授权是否按双倍总量计费？", "line": "选择未归属且开启入口计量的普通线路。", "unitPrice": "每 GiB 的单价是多少毫分？1000 毫分等于 1 分。", "multiple": "填写倍率千分数，1000 表示一倍。", "meterGrant": "选择该账户的在用按量授权。", "first": "允许的首个入口端口。", "last": "允许的最后一个入口端口。", "expires": "授权到何时截止？填写带时区的时间，如 2027-12-31T23:59:59+08:00。",
	"rule": "选择一条本人可修改的普通规则。", "name": "新名称是什么？", "source": "选择可用授权。", "template": "选择该授权下的模板。", "port": "选择入口端口。可手填时请输入端口号。", "destination": "选择固定落地，或按授权输入主机与端口。IPv6 用 [地址]:端口。", "protocol": "使用哪种协议？", "proxy": "请选择向目标发送的 PROXY Protocol 方式。", "account": "选择账户，或输入完整的客户 ID 或邮箱。", "plan": "选择套餐。", "subscription": "选择需要续期的原订阅。本次赠送一期，不扣余额。", "switch": "选择开启或关闭。", "cents": "请用带正负号的整数分填写调账金额。", "reason": "请填写调账原因，不含密码、令牌或收款信息。", "title": "请填写公告标题。", "body": "请输入公告正文，仅限纯文本，向全部客户发布。", "notice": "选择要撤回的公告。", "change": "请描述一条普通线路的变更，如“重启线路 #ID”。", "node": "请选择已登记的节点。", "up": "上行限速为多少 Mbit/s？0 表示移除固定上限。", "down": "下行限速为多少 Mbit/s？0 表示移除固定上限。", "group": "请选择入口组或出口组。", "entry": "选择本次需要变更的入口。", "tunnel": "请选择线路模板。", "hops": "按顺序输入自管节点 ID，用英文逗号分隔。不能跳过已配置的固定中转或变更商家映射。",
}

func missingField(op assistant.Operation, s *guideStep) int {
	if op.Kind == "route" && s.Input.Route != nil {
		return -1
	}
	for i := range op.Fields {
		if i >= len(s.Input.Values) || s.Input.Values[i] == "" {
			return i
		}
	}
	return -1
}
func guideAnswer(op assistant.Operation, s *guideStep, value string) error {
	i := missingField(op, s)
	if i < 0 {
		return problem(409, "此步骤无需补充信息")
	}
	if op.Kind == "route" {
		edit, e := assistant.ParseChange(value)
		if e != nil {
			return problem(422, e.Error())
		}
		s.Input.Route = &edit
		return nil
	}
	if i == len(s.Input.Values) {
		s.Input.Values = append(s.Input.Values, value)
	} else {
		s.Input.Values[i] = value
	}
	return nil
}
func guideQuestion(tx *sql.Tx, a chatActor, op assistant.Operation, s *guideStep, page int) (guideResponse, error) {
	var v guideResponse
	i := missingField(op, s)
	if i == -1 {
		return v, nil
	}
	v.Field = op.Fields[i]
	v.Prompt = guideLabels[v.Field]
	v.Page = page
	const width = 5
	options := []guideOption{}
	add := func(val, label string) { options = append(options, guideOption{val, label}) }
	field := func(name string) string {
		for j, key := range op.Fields {
			if key == name && j < len(s.Input.Values) {
				return s.Input.Values[j]
			}
		}
		return ""
	}
	switch v.Field {
	case "side":
		add("in", "入口组")
		add("out", "出口组")
	case "transport":
		add("tcp", "TCP")
		add("udp", "UDP")
		add("both", "TCP 和 UDP")
	case "meterGrant":
		user, err := accountRef(tx, field("account"))
		if err != nil {
			return v, err
		}
		grants, err := meteredLoad(tx)
		if err != nil {
			return v, err
		}
		for _, g := range grants {
			if g.Account == user.ID && !g.Stop && g.End == "" && g.State != "failed" {
				add(g.ID, g.Service+" · "+g.ID)
			}
		}
	case "switch", "double":
		if op.Kind == "create-template" {
			v.Prompt = "是否启用入口计量？"
		}
		add("on", "开启")
		add("off", "关闭")
	case "rule", "port", "source", "template", "protocol", "destination", "proxy":
		if a.Admin || a.Account == "" {
			return v, problem(403, "仅普通账户适用")
		}
		cur, e := current(tx)
		if e != nil {
			return v, e
		}
		rec, e := selfLoad(tx, a.Account)
		if e != nil {
			return v, e
		}
		src := rec.sourceHandle(a.Account, field("source"))
		switch v.Field {
		case "rule":
			for _, rule := range cur.Catalog.Services {
				if rec.owns(a.Account, rule) && (rule.Self == nil || !rule.Self.Managed) {
					add(ruleHandle(a.Account, rule.ID), fmt.Sprintf("%s · %d", rule.Name, rule.Port))
				}
			}
		case "source":
			prior := ""
			if ref := field("rule"); ref != "" {
				r, e := chatOwned(cur, a.Account, rec, ref)
				if e != nil {
					return v, e
				}
				prior = selfSourceID(r)
			}
			for _, x := range chatSources(rec, cur) {
				if prior == "" || prior == x.ID {
					add(x.handle(a.Account), fmt.Sprintf("%s · %d–%d", x.Label, x.Grant.First, x.Grant.Last))
				}
			}
		default:
			if !src.usable(cur.Catalog) {
				return v, problem(403, "此授权不可用或已到期")
			}
			g := src.Grant
			switch v.Field {
			case "template":
				for _, x := range g.Templates {
					add(selfHandle(a.Account, "t", x.ID), x.Label)
				}
			case "port":
				if g.Auto {
					add("auto", "自动分配")
				}
				if g.manual() {
					v.Prompt += fmt.Sprintf(" %d–%d", g.First, g.Last)
				} else {
					v.Prompt = "该授权只允许自动分配。"
				}
			case "destination":
				if g.mode() != "custom" {
					for _, x := range g.Destinations {
						add("#"+selfHandle(a.Account, "d", x.ID), x.Label)
					}
				}
				if g.mode() == "fixed" {
					v.Prompt = "此授权仅可选择固定落地。"
				} else if g.mode() == "custom" {
					v.Prompt = "请填写获准的目标主机:端口，IPv6 用 [地址]:端口。"
				}
			case "protocol":
				id := selfFind(g.Templates, a.Account, "t", field("template"))
				if id == "" {
					return v, problem(403, "请选择该授权的模板")
				}
				for _, x := range g.protocols(selfTemplateByID(cur.Catalog, id)) {
					add(x, strings.ToUpper(x))
				}
			case "proxy":
				add("inherit", "继承")
				if g.AllowProxy && field("protocol") == "tcp" {
					add("off", "关闭")
					add("v1", "v1")
					add("v2", "v2")
				}
			}
		}
	case "account":
		rows, e := tx.Query("SELECT id,email,enabled,cents FROM commerce_accounts ORDER BY id LIMIT ? OFFSET ?", width+1, page*width)
		if e != nil {
			return v, e
		}
		defer rows.Close()
		for rows.Next() {
			var x chatAccount
			if e = rows.Scan(&x.ID, &x.Email, &x.Enabled, &x.Cents); e != nil {
				return v, e
			}
			label := x.ID
			if a.web() {
				label = x.Email + " · " + x.ID
			}
			add(x.ID, label)
		}
		if e = rows.Err(); e != nil {
			return v, e
		}
	case "plan":
		rows, e := tx.Query("SELECT id,body,enabled FROM commerce_plans ORDER BY id LIMIT ? OFFSET ?", width+1, page*width)
		if e != nil {
			return v, e
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var body []byte
			var enabled bool
			var p commercePlan
			if e = rows.Scan(&id, &body, &enabled); e != nil {
				return v, e
			}
			if e = json.Unmarshal(body, &p); e != nil {
				return v, e
			}
			add(id, p.Name+" · "+id)
		}
		if e = rows.Err(); e != nil {
			return v, e
		}
	case "subscription":
		user, e := accountRef(tx, field("account"))
		if e != nil {
			return v, e
		}
		rows, e := tx.Query("SELECT account,plan,service,expires FROM commerce_subscriptions WHERE ?='' OR account=? ORDER BY expires DESC", user.ID, user.ID)
		if e != nil {
			return v, e
		}
		defer rows.Close()
		for rows.Next() {
			var u, id, service string
			var expires int64
			if e = rows.Scan(&u, &id, &service, &expires); e != nil {
				return v, e
			}
			if u == user.ID && expires > 0 {
				add(id, id+" · "+time.Unix(expires, 0).UTC().Format(time.DateOnly)+" UTC")
			}
		}
		if e = rows.Err(); e != nil {
			return v, e
		}
	case "node", "group", "tunnel", "entry", "members", "target", "line", "metered":
		cur, e := current(tx)
		if e != nil {
			return v, e
		}
		switch v.Field {
		case "target":
			for _, x := range cur.Catalog.Destinations {
				add(x.ID, x.Name+" · "+x.ID)
			}
		case "line":
			for _, x := range cur.Catalog.Services {
				if meteredEligible(cur.Catalog, x) {
					add(x.ID, x.Name+" · "+x.ID)
				}
			}
		case "metered":
			for _, x := range cur.Catalog.Templates {
				if x.Meter {
					add(x.ID, x.Name+" · "+x.ID)
				}
			}
		case "node", "members":
			for _, x := range cur.Catalog.Nodes {
				add(x.ID, x.Name+" · "+x.ID)
			}
		case "group":
			for _, x := range cur.Catalog.EntryGroups {
				add("in/"+x.ID, "入口 · "+x.Name)
			}
			for _, x := range cur.Catalog.ExitGroups {
				add("out/"+x.ID, "出口 · "+x.Name)
			}
		case "tunnel":
			for _, x := range cur.Catalog.Templates {
				add(x.ID, x.Name+" · "+x.ID)
			}
		case "entry":
			for _, x := range cur.Catalog.Templates {
				if x.ID == strings.TrimPrefix(field("tunnel"), "#") {
					for _, p := range x.Paths {
						add(p.Entry, p.Entry)
					}
				}
			}
		}
	case "notice":
		b, e := loadBulletins(tx)
		if e != nil {
			return v, e
		}
		for _, x := range b.Items {
			if !x.ended(time.Now().Unix()) {
				add(x.ID, x.Title)
			}
		}
	}
	if len(options) == 0 && slices.Contains([]string{"account", "rule", "source", "plan", "subscription", "template", "entry", "tunnel", "node", "group", "notice"}, v.Field) {
		v.Prompt += " 当前没有可选项。"
	}
	first := 0
	if v.Field != "account" && v.Field != "plan" {
		first = min(page*width, len(options))
	}
	v.More = len(options) > first+width
	v.Options = options[first:min(first+width, len(options))]
	return v, nil
}
func (s *Server) guideDecision(tx *sql.Tx, a chatActor, p botPolicy, step *guideStep) (guideDecision, error) {
	op, ok := assistant.OperationFor(step.Input.Kind)
	if !ok || !s.guideAllowed(a, p, op) || missingField(op, step) != -1 {
		return guideDecision{}, problem(403, "尚未获得该操作授权")
	}
	if op.Scope == assistant.Personal {
		rec, e := selfLoad(tx, a.Account)
		if e != nil {
			return guideDecision{}, e
		}
		cur, e := current(tx)
		if e != nil {
			return guideDecision{}, e
		}
		cmd, e := chatRuleCommand(a.Account, rec, cur, op.Kind, step.Input.Values, step.Key)
		if e != nil {
			return guideDecision{}, e
		}
		preview, e := s.selfExternal(tx, a.Account, cmd, false)
		if e != nil {
			return guideDecision{}, e
		}
		return guideDecision{ruleReview(cmd, preview, !a.web()), memberHash([]any{cmd, preview}), func() (guideReceipt, error) {
			if _, e := s.selfExternal(tx, a.Account, cmd, true); e != nil {
				return guideReceipt{}, e
			}
			record, e := selfLoad(tx, a.Account)
			if e == nil && record.Job == "" {
				return guideReceipt{}, problem(409, "缺少变更回执")
			}
			return guideReceipt{Job: record.Job}, e
		}}, nil
	}
	if slices.Contains([]string{"routes", "hosts", "templates", "groups", "chains"}, op.Scope) {
		return guideNetwork(tx, a, step)
	}
	return s.guideBusiness(tx, a, p, step)
}
func stringValue(s string) string { return strings.TrimPrefix(s, "#") }
func nodeByID(c spec.Catalog, id string) int {
	return slices.IndexFunc(c.Nodes, func(x spec.Node) bool { return x.ID == stringValue(id) })
}
