package control

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/market"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
)

// Only public publisher metadata is projected into the plugin transaction.
// Signed plugins must be checked against the very same key on every action.
const pluginRegistryKey = "console/plugin-publishers-v1"

func publicDownload() *http.Transport {
	return &http.Transport{DialContext: publicSettingsDial, DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10}
}

func init() {
	registerSettings(settingsSpec{
		ID: "theme-links", Group: "extensions", Name: "主题直链", Info: "登记可信主题包的固定地址和发布方提供的摘要。保存后在主题外观中预览和安装。", Local: []string{"THEME_LINKS"}, Limit: 32,
		Fields: []settingField{field("url", "主题 ZIP 地址", "url!", "仅限 HTTPS 的 .zip 文件"), field("sha256", "文件 SHA-256", "text!", "64 位十六进制摘要")},
		parse: func(rows []settingRow) (any, error) {
			var links []themeLink
			for _, r := range rows {
				links = append(links, themeLink{URL: r["url"], SHA256: strings.ToLower(r["sha256"])})
			}
			b, _ := json.Marshal(links)
			v, e := parseThemeLinks(string(b))
			if e != nil {
				return nil, problem(422, "请核对主题 ZIP 地址、摘要和是否重复")
			}
			return v, nil
		}, check: func(s *Server, tx *sql.Tx, old, next []settingRow) error {
			local, _ := trustedThemeLinks()
			for _, r := range next {
				if slices.ContainsFunc(local, func(l themeLink) bool { return l.URL == r["url"] }) {
					return problem(409, "该直链已有本机授权")
				}
			}
			return nil
		},
	})
	registerSettings(settingsSpec{
		ID: "catalogs", Group: "extensions", Name: "应用与插件签名来源", Info: "先核对发布者身份与 Ed25519 公钥，再到扩展目录或插件商店选择来源。仅保存不会下载、安装或启用代码。", Limit: 24,
		Local: []string{"MARKET_SOURCES", "MARKET_REGISTRY", "PLUGIN_CATALOGS", "PLUGIN_CATALOG_URL", "PLUGIN_CATALOG_SOURCE", "PLUGIN_CATALOG_KEY"},
		Fields: []settingField{
			field("kind", "内容类型", "select:market|plugins!", "market 为应用与主题，plugins 为功能插件"),
			field("id", "来源标识", "text!", "与签名目录中的来源标识一致"),
			field("key", "Ed25519 公钥", "text!", "填写 64 位十六进制公钥，不能填私钥"),
			field("url", "签名目录 HTTPS 地址", "url", "也可改填下面的 GitHub 信息。全部留空时只允许离线导入"),
			field("github", "GitHub 仓库", "url", "例如 https://github.com/owner/repo"),
			field("ref", "分支或标签", "text", "建议使用固定提交或标签"),
			field("path", "目录文件路径", "text", "例如 releases/catalog.json"),
			field("mirrors", "应用备用镜像", "textarea", "仅应用目录可用，每行一个 HTTPS 地址，合计最多 4 个"),
		}, parse: parseWebCatalogs, check: saveWebCatalogs,
	})
	registerSettings(settingsSpec{
		ID: "developer", Group: "messages", Name: "开发者公告来源", Info: "填写可信发布者公钥，可同时导入已签名的离线公告。不会向客户发送消息。",
		Local:  []string{"DEVELOPER_PUBLIC_KEY", "DEVELOPER_FEED_FILE"},
		Fields: []settingField{field("key", "Ed25519 公钥", "text!", "64 位十六进制公钥"), field("file", "签名公告文件", "file", "可选，选择发布方提供的 JSON 文件")},
		parse: func(rows []settingRow) (any, error) {
			k, e := hex.DecodeString(rows[0]["key"])
			if e != nil || len(k) != 32 || bytes.Equal(k, make([]byte, 32)) {
				return nil, problem(422, "请输入有效的公告公钥")
			}
			if raw := rows[0]["file"]; raw != "" {
				var v developerEnvelope
				if !developerParse([]byte(raw), &v) {
					return nil, problem(422, "请导入已签名的公告文件")
				}
				if _, e := verifyDeveloper(v, k); e != nil {
					return nil, e
				}
			}
			return k, nil
		},
	})
}

type webCatalog struct {
	market, plugins []market.Repository
	mirrors         map[string][]string
}

func parseWebCatalogs(rows []settingRow) (any, error) {
	set := webCatalog{mirrors: map[string][]string{}}
	data := make([]market.Repository, 0, len(rows))
	for _, r := range rows {
		x := market.Repository{Kind: r["kind"], ID: r["id"], Key: r["key"], URL: r["url"], Github: r["github"], Ref: r["ref"], Path: r["path"]}
		if x.URL != "" {
			if e := publicSettingsURL(x.URL); e != nil {
				return nil, e
			}
		}
		if r["mirrors"] != "" {
			urls := strings.Fields(r["mirrors"])
			if x.Kind != "market" || x.URL == "" || len(urls) > 3 {
				return nil, problem(422, "备用镜像仅适用于有 HTTPS 主地址的应用来源，最多 3 项")
			}
			for i, u := range urls {
				if publicSettingsURL(u) != nil || u == x.URL || slices.Contains(urls[:i], u) {
					return nil, problem(422, "请核对备用镜像地址，不能重复")
				}
			}
			set.mirrors[x.ID] = urls
		}
		data = append(data, x)
	}
	raw, _ := json.Marshal(data)
	var err error
	set.market, err = market.Repositories(string(raw), "market")
	if err != nil {
		return nil, problem(422, "请检查来源标识、签名公钥及 HTTPS 或 GitHub 地址")
	}
	set.plugins, err = market.Repositories(string(raw), "plugins")
	if err != nil {
		return nil, problem(422, "请检查插件来源标识、公钥和目录地址")
	}
	for _, r := range set.plugins {
		if _, e := plugins.NewVerifier(r.ID, r.Key); e != nil {
			return nil, problem(422, "插件来源标识或公钥无效")
		}
	}
	return set, nil
}
func saveWebCatalogs(s *Server, tx *sql.Tx, before, after []settingRow) error {
	value, e := parseWebCatalogs(after)
	if e != nil {
		return e
	}
	v := value.(webCatalog)
	local, err := market.Sources(os.Getenv("HOPAXIS_MARKET_SOURCES"))
	if err != nil {
		return problem(409, "本机目录记录无效")
	}
	repos, e := market.Repositories(os.Getenv("HOPAXIS_MARKET_REGISTRY"), "market")
	if e != nil {
		return problem(409, "本机信任目录无效")
	}
	for _, r := range v.market {
		if slices.ContainsFunc(repos, func(l market.Repository) bool { return l.ID == r.ID }) || slices.ContainsFunc(local, func(l market.Source) bool { return l.ID == r.ID }) {
			return problem(409, "与本机应用来源重名")
		}
	}
	cs := configuredPluginCatalogs()
	if cs.err != nil {
		return problem(409, "本机插件目录无效")
	}
	for _, r := range v.plugins {
		if cs.byID[r.ID] != nil {
			return problem(409, "与本机插件来源重名")
		}
	}
	m, e := loadMarket(tx)
	if e != nil {
		return e
	}
	p, e := loadRemotePlugins(tx)
	if e != nil {
		return e
	}
	for _, r := range before {
		if slices.ContainsFunc(after, func(n settingRow) bool { return equalRecord(n, r) }) {
			continue
		}
		if r["kind"] == "market" && m.Selected[r["id"]] != "" || r["kind"] == "plugins" && p.Selected[r["id"]] != "" {
			return problem(409, "请先在商店停用对应来源，再更改公钥、地址或移除")
		}
	}
	return persist.Save(tx, pluginRegistryKey, v.plugins)
}
func equalRecord(a, b settingRow) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
