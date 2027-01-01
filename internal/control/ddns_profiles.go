package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// File-backed credentials stay read-only. A profile can inherit the exact
// URL pinned to a file entry. Web-managed destinations use a separate
// primary administrator approval and a restricted HTTP transport.
const dnsVaultKey = "dns/credentials-v1"
const dnsProfilePrefix = "panel/"

var dnsProfileName = regexp.MustCompile(`^[\pL\pN][\pL\pN._-]{0,47}$`)

type dnsVault struct {
	Version int64
	Secrets map[string]string
}
type dnsStored struct {
	Credential dnsupdate.Credential
	Base, Pin  string
}
type dnsProfileInput struct {
	Name        string               `json:"name"`
	Version     int64                `json:"version"`
	Credential  dnsupdate.Credential `json:"credential"`
	WebhookBase string               `json:"webhook_base"`
	Delete      bool                 `json:"delete"`
	Confirm     bool                 `json:"confirm"`
}

func loadDNSVault(db persist.DB) (dnsVault, error) {
	v := dnsVault{Secrets: map[string]string{}}
	if e := persist.Load(db, dnsVaultKey, &v); e != nil && !errors.Is(e, sql.ErrNoRows) {
		return dnsVault{}, e
	}
	return v, nil
}
func fileDNS() (map[string]dnsupdate.Credential, error) {
	if os.Getenv("HOPAXIS_DNS_FILE") == "" {
		return map[string]dnsupdate.Credential{}, nil
	}
	return dnsupdate.Profiles()
}
func dnsProfileScope(name string) string { return dnsVaultKey + "/" + name }
func (s *Server) dnsProfiles(db persist.DB) (map[string]dnsupdate.Credential, dnsVault, error) {
	m, err := fileDNS()
	if err != nil || m == nil {
		return nil, dnsVault{}, problem(409, "本机 DNS 凭据文件读取失败")
	}
	managed, _ := s.setting("dns-webhooks").parsed.(map[string]dnsupdate.Credential)
	for k, c := range managed {
		if _, exists := m[k]; exists {
			return nil, dnsVault{}, problem(409, "存在同名 DNS Webhook 配置")
		}
		m[k] = c
	}
	v, err := loadDNSVault(db)
	if err != nil {
		return nil, v, err
	}
	for name, blob := range v.Secrets {
		if _, exists := m[name]; exists {
			return nil, v, problem(409, "本机 DNS 凭据与面板中的配置重名")
		}
		raw, e := identity.OpenMaterial(s.auth.Root.Key, dnsProfileScope(name), blob)
		var item dnsStored
		if e != nil || json.Unmarshal([]byte(raw), &item) != nil {
			return nil, v, problem(409, "DNS 凭据无法解密，请核对控制器身份")
		}
		c := item.Credential
		if c.Provider == "webhook" {
			base := m[item.Base]
			if strings.HasPrefix(item.Base, dnsProfilePrefix) || managed[item.Base].Provider != "" || base.Provider != "webhook" || base.Secret == "" || identity.Hash(base.Secret) != item.Pin {
				continue
			}
			c.Secret = base.Secret
		}
		m[name] = c
	}
	return m, v, nil
}
func (s *Server) saveDNSProfile(r *http.Request) (any, error) {
	var q dnsProfileInput
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	if !q.Confirm || !dnsProfileName.MatchString(q.Name) {
		return nil, problem(422, "请核对 1 至 48 字的配置名称并确认")
	}
	name := dnsProfilePrefix + q.Name
	dnsLock.Lock()
	defer dnsLock.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !time.Now().Before(s.sessions[browserHash(r, cookieName)]) {
		return nil, problem(401, "请重新登录")
	}
	var version int64
	err := s.db.Update(func(tx *sql.Tx) error {
		m, v, err := s.dnsProfiles(tx)
		if err != nil {
			return err
		}
		if q.Version != v.Version {
			return problem(409, "配置已变更，请刷新后重试")
		}
		if _, exists := m[name]; exists && v.Secrets[name] == "" {
			return problem(409, "不可覆盖文件中的配置")
		}
		tasks, err := list[dnsState](tx, "SELECT body FROM ddns")
		if err != nil {
			return err
		}
		for _, d := range tasks {
			if d.Rule.Profile == name && (d.Rule.Enabled || q.Delete) {
				return problem(409, "请先停用引用任务，移除配置前还需解除引用")
			}
		}
		action := "dns_profile_save"
		if q.Delete {
			if v.Secrets[name] == "" {
				return problem(404, "未找到该配置")
			}
			delete(v.Secrets, name)
			action = "dns_profile_remove"
		} else {
			if len(v.Secrets) >= 64 && v.Secrets[name] == "" {
				return problem(422, "面板内最多保存 64 个 DNS 配置")
			}
			c := q.Credential
			sealed := dnsStored{Credential: c}
			if c.Provider == "webhook" {
				base := m[q.WebhookBase]
				if strings.HasPrefix(q.WebhookBase, dnsProfilePrefix) || strings.HasPrefix(q.WebhookBase, webHookPrefix) || base.Provider != "webhook" || base.Secret == "" || c.Secret != "" {
					return problem(422, "请选择本机预先授权的 Webhook 地址")
				}
				sealed.Base, sealed.Pin = q.WebhookBase, identity.Hash(base.Secret)
				c.Secret = base.Secret
			}
			if e := c.Check(dnsupdate.Rule{}); e != nil {
				return problem(422, e.Error())
			}
			raw, err := json.Marshal(sealed)
			if err != nil || len(raw) > 32768 {
				return problem(422, "DNS 配置过长")
			}
			enc, err := identity.SealMaterial(s.auth.Root.Key, dnsProfileScope(name), string(raw))
			if err != nil {
				return err
			}
			v.Secrets[name] = enc
		}
		v.Version++
		version = v.Version
		if err = persist.Save(tx, dnsVaultKey, v); err != nil {
			return err
		}
		return audit(tx, "admin", action, identity.Hash(name))
	})
	return map[string]any{"name": name, "version": version}, err
}
