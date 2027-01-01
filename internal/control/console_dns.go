package control

import (
	"database/sql"
	"maps"
	"net/http"
	"strings"
	"sync"

	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
)

// Web-managed destinations are full profiles. They cannot be used as
// templates for a less privileged edit that swaps a header or destination.
const webHookPrefix = "webhook/"

func init() {
	registerSettings(settingsSpec{
		ID: "dns-webhooks", Group: "connections", Name: "动态 DNS Webhook",
		Info:  "填写已授权的 HTTPS 地址。保存不会发起请求，在动态 DNS 记录中选用此配置并启用后才会同步。",
		Limit: 32, SecretBinding: []string{"name", "endpoint"}, lock: func(*Server) *sync.Mutex { return &dnsLock },
		Fields: []settingField{
			field("name", "配置名称", "text!", "1 至 48 字，供记录选择。"),
			field("method", "请求方式", "select:POST|PUT|PATCH", "默认 POST"),
			field("endpoint", "Webhook 地址", "secret!", "使用公网 HTTPS 域名。地址视为凭据，保存后不回显。"),
			field("token", "Bearer 令牌", "secret", "服务商需要时填写"),
			field("headers", "自定义请求头", "key", "每行一个 X- 开头的请求头和值，用英文冒号分隔。未填令牌时也可使用 Authorization。"),
		},
		parse: parseWebHooks,
		check: checkWebHooks,
	})
}

func parseWebHooks(rows []settingRow) (any, error) {
	out := map[string]dnsupdate.Credential{}
	for _, row := range rows {
		name := webHookPrefix + row["name"]
		if !dnsProfileName.MatchString(row["name"]) || out[name].Provider != "" {
			return nil, problem(422, "配置名称无效或重复")
		}
		if err := publicSettingsURL(row["endpoint"]); err != nil {
			return nil, err
		}
		c := dnsupdate.Credential{Provider: "webhook", Secret: row["endpoint"], Key: row["token"], Method: row["method"], Headers: map[string]string{}}
		for _, line := range strings.Split(row["headers"], "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			k, v, ok := strings.Cut(line, ":")
			k = http.CanonicalHeaderKey(strings.TrimSpace(k))
			v = strings.TrimSpace(v)
			if !ok || k == "" || v == "" || c.Headers[k] != "" {
				return nil, problem(422, "请核对 Webhook 请求头的名称、值和重复项")
			}
			c.Headers[k] = v
		}
		if e := c.Check(dnsupdate.Rule{}); e != nil {
			return nil, problem(422, e.Error())
		}
		out[name] = c.WithWebhookTransport(publicDownload())
	}
	return out, nil
}

func checkWebHooks(s *Server, tx *sql.Tx, old, next []settingRow) error {
	local, err := fileDNS()
	if err != nil {
		return problem(409, "无法读取部署时配置的 DNS 凭据")
	}
	previous := map[string]settingRow{}
	current := map[string]settingRow{}
	for _, row := range old {
		previous[webHookPrefix+row["name"]] = row
	}
	for _, row := range next {
		id := webHookPrefix + row["name"]
		if _, exists := local[id]; exists {
			return problem(409, "已有同名部署配置")
		}
		current[id] = row
	}
	tasks, err := list[dnsState](tx, "SELECT body FROM ddns")
	if err != nil {
		return err
	}
	for _, task := range tasks {
		n := task.Rule.Profile
		if previous[n] != nil && !maps.Equal(previous[n], current[n]) && (current[n] == nil || task.Rule.Enabled) {
			return problem(409, "请先停用引用任务，移除配置前还需解除引用")
		}
	}
	return nil
}
