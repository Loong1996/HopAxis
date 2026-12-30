package assistant

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Intent is the entire language accepted by the interactive assistant.
// No model output, generic tool calls, shell commands or SQL are parsed here.
type Intent struct {
	Kind   string   `json:"kind"`
	Values []string `json:"values,omitempty"`
	Route  *Change  `json:"route,omitempty"`
}
type Operation struct {
	Kind   string   `json:"kind"`
	Label  string   `json:"label"`
	Scope  string   `json:"scope"`
	Fields []string `json:"fields"`
}

const Personal = "personal"

var operations = []Operation{
	{"create", "新建自助规则", Personal, []string{"name", "source", "template", "port", "destination", "protocol", "proxy"}},
	{"update", "修改自助规则", Personal, []string{"rule", "name", "source", "template", "port", "destination", "protocol", "proxy"}},
	{"copy", "复制自助规则", Personal, []string{"rule", "name", "source", "template", "port", "destination", "protocol", "proxy"}},
	{"start", "启用自助规则", Personal, []string{"rule"}},
	{"stop", "停用自助规则", Personal, []string{"rule"}},
	{"restart", "重启自助规则", Personal, []string{"rule"}},
	{"delete", "删除自助规则", Personal, []string{"rule"}},
	{"route", "普通线路变更", "routes", []string{"change"}},
	{"enable-user", "启用账户", "accounts", []string{"account"}},
	{"disable-user", "停用账户", "accounts", []string{"account"}},
	{"grant", "授权套餐", "grants", []string{"account", "plan"}},
	{"revoke", "撤销套餐授权", "grants", []string{"account", "plan"}},
	{"host", "节点改名", "hosts", []string{"node", "name"}},
	{"host-rate", "节点限速", "hosts", []string{"node", "up", "down"}},
	{"create-template", "创建隧道", "templates", []string{"name", "node", "transport", "cidr", "switch"}},
	{"create-group", "创建分组", "groups", []string{"name", "side", "members"}},
	{"create-plan", "创建套餐", "plans", []string{"name", "tunnel", "target", "days", "price", "stock"}},
	{"plan-price", "修改套餐价格", "plans", []string{"plan", "price"}},
	{"meter-policy", "调整按量计费", "plans", []string{"metered", "stock", "limit", "double"}},
	{"meter-grant", "授权按量线路", "grants", []string{"account", "line", "unitPrice", "multiple"}},
	{"meter-stop", "停止按量授权", "grants", []string{"account", "meterGrant"}},
	{"resource-grant", "授权自助资源", "grants", []string{"account", "tunnel", "target", "first", "last", "limit", "expires"}},
	{"resource-revoke", "收回自助资源", "grants", []string{"account"}},
	{"template", "隧道改名", "templates", []string{"tunnel", "name"}},
	{"template-meter", "隧道入口计量", "templates", []string{"tunnel", "switch"}},
	{"group", "分组改名", "groups", []string{"group", "name"}},
	{"add-member", "添加组成员", "groups", []string{"group", "node"}},
	{"remove-member", "移除组成员", "groups", []string{"group", "node"}},
	{"chain", "变更中转链", "chains", []string{"tunnel", "entry", "hops"}},
	{"publish", "上架套餐", "plans", []string{"plan"}},
	{"unlist", "下架套餐", "plans", []string{"plan"}},
	{"renew", "续期", "subscriptions", []string{"account", "subscription"}},
	{"ledger", "查询账务", "ledger", []string{"account"}},
	{"adjust", "调账", "adjust", []string{"account", "cents", "reason"}},
	{"announce", "发布公告", "bulletins", []string{"title", "body"}},
	{"withdraw-notice", "撤回公告", "bulletins", []string{"notice"}},
	{"registration", "开放注册", "settings", []string{"switch"}},
	{"tickets", "工单开关", "settings", []string{"switch"}},
}

func OperationFor(kind string) (Operation, bool) {
	for _, op := range operations {
		if op.Kind == kind {
			return op, true
		}
	}
	return Operation{}, false
}
func Operations(admin bool, scopes []string) []Operation {
	var res []Operation
	for _, op := range operations {
		if (!admin && op.Scope == Personal) || (admin && op.Scope != Personal && slices.Contains(scopes, op.Scope)) {
			op.Fields = slices.Clone(op.Fields)
			res = append(res, op)
		}
	}
	return res
}

var (
	badIntent         = errors.New("请使用支持的操作名称。每行一项，一次最多 12 项")
	splitIntents      = regexp.MustCompile(`[\n;；]+`)
	accountAdjustment = regexp.MustCompile(`^(?:管理员)?(?:给|为) *([^ \t]+?) *调账(?: *([+-]?[0-9]+) *分)?(?: *[，,]? *原因 *(.+?))? *(?:并|然后|再) *续期(?: *([^ \t]+))?$`)
	ownAction         = regexp.MustCompile(`^(新建|创建|添加|修改|编辑|复制|启用|停用|暂停|重启|删除)(?:一条)?(?:我|自己)?的?(?:自助)?(?:转发)?(?:线路|规则)(?: +(.+))?$`)
)

func parseOne(raw string, admin bool) (Intent, error) {
	normalized := strings.TrimSpace(strings.TrimSuffix(raw, "。"))
	for _, lead := range []string{"请", "帮我"} {
		normalized = strings.TrimSpace(strings.TrimPrefix(normalized, lead))
	}
	if admin {
		if edit, e := ParseChange(normalized); e == nil {
			return Intent{Kind: "route", Route: &edit}, nil
		}
	} else if m := ownAction.FindStringSubmatch(normalized); m != nil {
		kind := map[string]string{"新建": "create", "添加": "create", "创建": "create", "编辑": "update", "修改": "update", "复制": "copy", "启用": "start", "停用": "stop", "暂停": "stop", "删除": "delete", "重启": "restart"}[m[1]]
		normalized = strings.TrimSpace(kind + " " + m[2])
	}
	words := strings.Fields(normalized)
	if len(words) == 0 {
		return Intent{}, badIntent
	}
	aliases := map[string]string{"创建模板": "create-template", "新建隧道": "create-template", "创建组": "create-group", "新建分组": "create-group", "新建套餐": "create-plan", "续费": "renew", "续订": "renew", "查账": "ledger", "查询余额": "ledger", "账户调账": "adjust", "创建自助规则": "create", "创建规则": "create", "新建规则": "create"}
	key := strings.ToLower(words[0])
	if v, ok := aliases[key]; ok {
		key = v
	}
	for _, op := range operations {
		if (op.Scope == Personal) == admin || key != op.Kind && key != op.Label {
			continue
		}
		if op.Kind == "route" && len(words) > 1 {
			change, e := ParseChange(strings.Join(words[1:], " "))
			if e != nil {
				return Intent{}, e
			}
			return Intent{Kind: op.Kind, Route: &change}, nil
		}
		values := words[1:]
		if len(values) > len(op.Fields) {
			last := len(op.Fields) - 1
			if !slices.Contains([]string{"name", "body", "reason"}, op.Fields[last]) {
				return Intent{}, badIntent
			}
			values = append(values[:last], strings.Join(values[last:], " "))
		}
		if op.Kind == "adjust" && len(values) > 1 {
			values[1] = strings.TrimSuffix(values[1], "分")
		}
		if op.Scope == Personal && len(values) == len(op.Fields)-1 && op.Fields[len(op.Fields)-1] == "proxy" && len(values) > 2 {
			values = append(values, "inherit")
		}
		return Intent{Kind: op.Kind, Values: values}, nil
	}
	return Intent{}, badIntent
}

// ParseIntents rejects a mixed request as a whole. A missing value is a
// question for the user. It is never inferred from another account's history.
func ParseIntents(text string, admin bool) ([]Intent, error) {
	if len(text) > 6000 || !utf8.ValidString(text) || strings.IndexFunc(text, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' || unicode.In(r, unicode.Cf)
	}) >= 0 {
		return nil, badIntent
	}
	var steps []Intent
	for _, line := range splitIntents.Split(text, -1) {
		raw := strings.TrimSpace(line)
		if raw == "" {
			continue
		}
		if len(raw) > 1200 {
			return nil, badIntent
		}
		if admin {
			if m := accountAdjustment.FindStringSubmatch(strings.TrimSuffix(strings.TrimPrefix(raw, "请"), "。")); m != nil {
				account := m[1]
				if slices.Contains([]string{"账号", "客户", "账户", "用户", "测试账号", "测试账户"}, account) {
					account = ""
				}
				steps = append(steps, Intent{Kind: "adjust", Values: []string{account, m[2], m[3]}}, Intent{Kind: "renew", Values: []string{"$last-account", m[4]}})
				continue
			}
		}
		step, e := parseOne(raw, admin)
		if e != nil {
			return nil, e
		}
		for _, v := range step.Values {
			if strings.HasPrefix(v, "$") {
				return nil, badIntent
			}
		}
		steps = append(steps, step)
	}
	if len(steps) == 0 || len(steps) > 12 {
		return nil, badIntent
	}
	return steps, nil
}
