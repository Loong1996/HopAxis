package control

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/federation"
)

func init() {
	registerSettings(settingsSpec{
		ID: "federation", Group: "accounts", Name: "第三方登录", Info: "填写用户门户的 HTTPS 根地址，按需接入 Google 或 Telegram。保存不自动开放新用户注册。切换客户端后需重新发起登录。",
		Local: []string{"FEDERATION_FILE"}, SecretBinding: []string{"origin", "google_id", "telegram_id"},
		Fields: []settingField{
			field("origin", "门户 HTTPS 根地址", "url!", "例如 https://panel.example.org"),
			field("google_id", "Google 客户端 ID", "", "回调路径 /api/v2/portal/federation/callback/google"),
			field("google_secret", "Google 客户端密钥", "secret", ""),
			field("telegram_id", "Telegram 客户端 ID", "", "回调路径 /api/v2/portal/federation/callback/telegram"),
			field("telegram_secret", "Telegram 客户端密钥", "secret", ""),
		}, parse: func(rows []settingRow) (any, error) {
			v := rows[0]
			c := map[string]any{"origin": v["origin"]}
			for _, key := range []string{"google", "telegram"} {
				id, secret := v[key+"_id"], v[key+"_secret"]
				if id != "" || secret != "" {
					c[key] = map[string]string{"client_id": id, "client_secret": secret}
				}
			}
			if len(c) == 1 {
				return nil, problem(422, "请至少配置一个登录平台")
			}
			raw, _ := json.Marshal(c)
			data, e := federation.Decode(bytes.NewReader(raw))
			if e != nil {
				return nil, problem(422, "请核对门户根地址、第三方客户端 ID 与密钥")
			}
			return data, nil
		},
	})
	registerSettings(settingsSpec{
		ID: "captcha", Group: "accounts", Name: "Cap 人机验证", Info: "接入独立的 Cap 站点，再到用户与套餐的账户安全策略中选择人机验证场景。", Local: []string{"CAP_FILE"}, SecretBinding: []string{"endpoint"},
		Fields: []settingField{field("endpoint", "Cap 验证地址", "url!", "例如 https://cap.example.org/site-id/"), field("secret", "站点密钥", "secret!", "至少 16 个字符")},
		parse: func(rows []settingRow) (any, error) {
			v := capSite{webConfigured: true, Endpoint: rows[0]["endpoint"], Secret: rows[0]["secret"]}
			if !capLocation.MatchString(v.Endpoint) || len(v.Secret) < 16 || strings.ContainsAny(v.Secret, "\t \n\r") {
				return nil, problem(422, "请核对 Cap 站点路径和密钥，地址须以斜线结尾")
			}
			if err := publicSettingsURL(v.Endpoint); err != nil {
				return nil, err
			}
			return v, nil
		}, check: func(s *Server, tx *sql.Tx, old, next []settingRow) error {
			if len(next) > 0 {
				return nil
			}
			p, e := accessPolicy(tx)
			if e != nil {
				return e
			}
			if p.Captcha == "cap" && (p.LoginThreshold > 0 || p.RegisterChallenge) {
				return problem(409, "请先在账户安全策略停用 Cap 或切换到图形验证码")
			}
			return nil
		},
	})
	registerSettings(settingsSpec{
		ID: "payout", Group: "accounts", Name: "提现收款信息加密", Info: "首次开通可由控制器生成密钥。迁移旧系统时导入原有 32 字节密钥。已有收款信息依赖原密钥，请保管好加密备份。", Local: []string{"COMMISSION_KEY_FILE"},
		Fields: []settingField{field("material", "导入原密钥", "private-file", "选择 32 字节的原始密钥文件，留空由系统生成。")},
		parse: func(rows []settingRow) (any, error) {
			text := rows[0]["material"]
			if text == "" {
				b := make([]byte, 32)
				if _, e := rand.Read(b); e != nil {
					return nil, e
				}
				text = base64.StdEncoding.EncodeToString(b)
				rows[0]["material"] = text
			}
			raw, e := base64.StdEncoding.Strict().DecodeString(text)
			if e != nil || len(raw) != 32 || bytes.Equal(raw, make([]byte, 32)) {
				return nil, problem(422, "请导入 32 字节有效的原始提现密钥")
			}
			return string(raw), nil
		},
		check: func(s *Server, tx *sql.Tx, old, next []settingRow) error {
			if len(old) > 0 {
				return problem(409, "为保证历史收款信息可读，不可直接替换或清除提现密钥")
			}
			if os.Getenv("HOPAXIS_COMMISSION_KEY_FILE") != "" {
				key := payoutMaterial()
				if key == "" || base64.StdEncoding.EncodeToString([]byte(key)) != next[0]["material"] {
					return problem(409, "本机已有提现密钥，请导入同一份文件")
				}
			}
			return nil
		},
	})
}

func (s *Server) capSettings() (capSite, error) {
	if v, ok := s.setting("captcha").parsed.(capSite); ok {
		return v, nil
	}
	return readCapSite()
}
func (s *Server) payoutKey() string {
	key, _ := s.setting("payout").parsed.(string)
	return key
}
func payoutConfigured(web []string) string {
	if len(web) > 0 && len(web[0]) == 32 {
		return web[0]
	}
	return payoutMaterial()
}
