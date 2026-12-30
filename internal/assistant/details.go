package assistant

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"unicode"
)

const ClientPrefix = "hamcp_"

type Access struct {
	Owner string
	Tools []string
}

type Detail struct {
	Name                                               string
	ID, Search, Account, Node, Template, Period, Group string
	Limit, Offset                                      int
	Active                                             *bool
}

var details = []struct{ name, description, fields string }{
	{"hopaxis_account_stats", "账户总数、启用数、余额分及有效订阅数，account 可精确指定账户 ID", "account"},
	{"hopaxis_accounts", "按 ID、ID 片段或完整邮箱查账户，不返回邮箱", "id search active limit offset"},
	{"hopaxis_usage_rank", "按入口接收和发送字节之和降序，UTC 周期，默认按规则，可按账户汇总", "period group account id node limit offset"},
	{"hopaxis_rules", "可见规则的标识与启用状态，按 ID、名称、模板和计划节点筛选", "id search template node active limit offset"},
	{"hopaxis_hosts", "主机登记、在线与异常状态，无地址或错误原文", "id search active limit offset"},
	{"hopaxis_tunnels", "隧道模板协议、路径数、计量状态及引用数", "id search limit offset"},
	{"hopaxis_subscriptions", "按账户 ID、套餐 ID 和有效状态查订阅与到期时间", "account id active limit offset"},
	{"hopaxis_checkup", "按规则或计划节点检查监听和节点风险，无主动探测", "id node template active limit offset"},
}

func DetailTool(name string) bool {
	for _, v := range details {
		if v.name == name {
			return true
		}
	}
	return false
}
func detailSchema(fields string) object {
	result := object{}
	for _, key := range strings.Fields(fields) {
		switch key {
		case "period":
			result[key] = object{"type": "string", "enum": []string{"today", "week", "month", "recent"}}
		case "group":
			result[key] = object{"type": "string", "enum": []string{"rule", "account"}}
		case "limit":
			result[key] = object{"type": "integer", "minimum": 1, "maximum": 100}
		case "offset":
			result[key] = object{"type": "integer", "minimum": 0, "maximum": 10000000}
		case "active":
			result[key] = object{"type": "boolean"}
		default:
			result[key] = object{"type": "string", "maxLength": 128, "minLength": 1}
		}
	}
	return result
}

func detailQuery(params json.RawMessage) (Detail, bool) {
	var call struct {
		Name      string
		Arguments map[string]json.RawMessage
		Meta      object `json:"_meta"`
	}
	call.Arguments = map[string]json.RawMessage{}
	d := json.NewDecoder(bytes.NewReader(params))
	d.DisallowUnknownFields()
	if d.Decode(&call) != nil || call.Arguments == nil {
		return Detail{}, false
	}
	for _, v := range details {
		if call.Name != v.name {
			continue
		}
		q := Detail{Name: v.name, Limit: 20, Period: "month", Group: "rule"}
		schema := detailSchema(v.fields)
		for key, raw := range call.Arguments {
			if schema[key] == nil || string(raw) == "null" {
				return Detail{}, false
			}
			switch key {
			case "limit":
				if json.Unmarshal(raw, &q.Limit) != nil || q.Limit < 1 || q.Limit > 100 {
					return Detail{}, false
				}
			case "offset":
				if json.Unmarshal(raw, &q.Offset) != nil || q.Offset < 0 || q.Offset > 10000000 {
					return Detail{}, false
				}
			case "active":
				if json.Unmarshal(raw, &q.Active) != nil {
					return Detail{}, false
				}
			default:
				dst := map[string]*string{"search": &q.Search, "account": &q.Account, "id": &q.ID, "node": &q.Node, "template": &q.Template, "period": &q.Period, "group": &q.Group}[key]
				if dst == nil || json.Unmarshal(raw, dst) != nil || *dst == "" || len(*dst) > 128 || strings.IndexFunc(*dst, unicode.IsControl) >= 0 {
					return Detail{}, false
				}
			}
		}
		return q, slices.Contains([]string{"rule", "account"}, q.Group) && (Query{Topic: Traffic, Period: q.Period}).Valid()
	}
	return Detail{}, false
}
