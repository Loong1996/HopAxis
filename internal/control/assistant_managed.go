package control

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// The encrypted document includes the endpoint and display name. Never
// return it in a response, a preview, an audit record or a model request.
type managedModel struct {
	Name     string `json:"name"`
	Preset   string `json:"preset"`
	Endpoint string `json:"endpoint"`
	Key      string `json:"api_key"`
	Local    bool   `json:"local"`
	assistant.Generation
}
type modelInput struct {
	ID    string `json:"id"`
	Clear bool   `json:"clear_key"`
	managedModel
}
type modelChange struct {
	Action  string `json:"action"`
	Version int64  `json:"version"`
	Default bool   `json:"make_default"`
	MCP     *bool  `json:"mcp_enabled"`
	Legacy  *bool  `json:"legacy_enabled"`
	modelInput
	lifecycleApproval
}

type publicModel struct {
	assistant.Profile
	Source  string `json:"source"`
	Name    string `json:"name"`
	KeySet  bool   `json:"key_set"`
	Binding string `json:"binding"`
	Preset  string `json:"preset,omitempty"`
	Local   bool   `json:"local,omitempty"`
}

type resolvedModels struct {
	providers assistant.Providers
	entries   map[string]managedModel
}

func (c resolvedModels) list() []publicModel {
	list := []publicModel{}
	for id, p := range c.providers {
		item := publicModel{Profile: p.Profile(), Source: "environment", Name: id, KeySet: p.HasKey(), Binding: p.Binding()}
		item.ID = id
		if entry, ok := c.entries[id]; ok {
			item.Source = "panel"
			item.Name, item.Preset, item.Local = entry.Name, entry.Preset, entry.Local
			item.KeySet = entry.Key != ""
		}
		list = append(list, item)
	}
	slices.SortFunc(list, func(a, b publicModel) int { return strings.Compare(a.ID, b.ID) })
	return list
}

func (s *Server) resolveModels(v assistantSettings, env assistant.Providers) (resolvedModels, error) {
	c := resolvedModels{providers: assistant.Providers{}, entries: map[string]managedModel{}}
	var keys []string
	for id, cipher := range v.Web {
		var entry managedModel
		raw, e := identity.OpenMaterial(s.auth.Root.Key, "assistant/provider/"+id, cipher)
		if e != nil || !strings.HasPrefix(id, "web-") || json.Unmarshal([]byte(raw), &entry) != nil {
			return c, problem(500, "无法读取已加密的模型设置")
		}
		c.entries[id] = entry
		if entry.Key != "" {
			keys = append(keys, entry.Key)
		}
	}
	for id, p := range env {
		if g, ok := v.Profiles[id]; ok {
			p = p.Tune(g)
		}
		c.providers[id] = p.WithPrivate(keys)
	}
	for id, m := range c.entries {
		c.providers[id] = assistant.NewManaged(id, identity.Hash(v.Web[id]), m.Name, m.Endpoint, m.Key, m.Generation, m.Local, keys)
	}
	return c, nil
}

// A prior key may only be reused at the exact reviewed destination.
// Neither an environment record nor a browser-supplied ID can supply a key
// to a different endpoint. Clearing requires an explicit independent flag.
func (s *Server) prepareModel(in modelInput, c resolvedModels, discovery bool) (managedModel, assistant.Provider, error) {
	m := in.managedModel
	fail := func(msg string) (managedModel, assistant.Provider, error) {
		return managedModel{}, assistant.Provider{}, problem(422, msg)
	}
	current, exists := c.entries[in.ID]
	if in.ID != "" && !exists {
		return fail("只能修改在面板创建的供应商")
	}
	m.Name = strings.TrimSpace(m.Name)
	if discovery && m.Name == "" {
		m.Name = "Model"
	}
	if m.Name == "" || !textOps(m.Name, 64) {
		return fail("请填写 1 至 64 字的供应商名称")
	}
	if in.Clear && m.Key != "" {
		return fail("请只选择更换密钥或清除密钥")
	}
	m.Model = strings.TrimSpace(m.Model)
	if discovery && m.Model == "" {
		m.Model = "discovery"
	}
	if m.MaxTokens == 0 && discovery {
		m.MaxTokens = 512
	}
	if exists && m.Endpoint == "" && m.Preset == "" {
		m.Endpoint, m.Preset, m.Local = current.Endpoint, current.Preset, current.Local
	} else {
		endpoint, ok := assistant.ModelEndpoint(m.Preset, strings.TrimSpace(m.Endpoint), m.Local)
		if !ok {
			return fail("请填写受信任的 HTTPS 地址，或明确选择控制器本机的回环 IP 与端口")
		}
		m.Endpoint = endpoint
	}
	if current.Key != "" && !in.Clear && m.Key == "" {
		m.Key = current.Key
	}
	keys := []string{current.Key}
	for _, other := range c.entries {
		if m.Key != "" && m.Key == other.Key && m.Endpoint != other.Endpoint {
			return fail("目标地址改变时须提供独立的新密钥，或勾选清除密钥")
		}
		keys = append(keys, other.Key)
	}
	if m.Key != "" {
		for _, other := range c.entries {
			if strings.Contains(other.Name, m.Key) || strings.Contains(other.Model, m.Key) || strings.Contains(other.Endpoint, m.Key) {
				return fail("密钥与既有公开字段冲突")
			}
		}
		for _, p := range c.providers {
			if p.WithPrivate([]string{m.Key}).Binding() == "" && p.Binding() != "" {
				return fail("密钥与既有公开字段冲突")
			}
		}
	}
	candidate := assistant.NewManaged("web-preview", "preview", m.Name, m.Endpoint, m.Key, m.Generation, m.Local, keys)
	if candidate.Binding() == "" {
		return fail("请核对服务地址、模型 ID、温度、输出上限和独立密钥")
	}
	return m, candidate, nil
}

func (s *Server) changeModel(r *http.Request, env assistant.Providers) (any, error) {
	var cmd modelChange
	r.Body = http.MaxBytesReader(nil, r.Body, 16<<10)
	if e := decode(r, &cmd); e != nil {
		return nil, e
	}
	id := cmd.ID
	err := s.approveLifecycle(r, cmd.lifecycleApproval, func(tx *sql.Tx) error {
		v, e := assistantPreferences(tx)
		if e != nil {
			return e
		}
		if cmd.Version != v.Version {
			return problem(409, "模型设置已更新，请刷新后重试")
		}
		c, e := s.resolveModels(v, env)
		if e != nil {
			return e
		}
		reset := false
		switch cmd.Action {
		case "save":
			if cmd.Key != "" && (s.sameAdminPassword(cmd.Key) || cmd.Key == cmd.OTP) {
				return problem(422, "请使用独立的模型密钥")
			}
			m, _, e := s.prepareModel(cmd.modelInput, c, false)
			if e != nil {
				return e
			}
			if id == "" {
				if len(v.Web) >= 16 {
					return problem(422, "最多添加 16 个面板供应商")
				}
				id = "web-" + identity.Hash(identity.Random())[:16]
			}
			for key, other := range c.entries {
				if key != id && strings.EqualFold(m.Name, other.Name) {
					return problem(409, "供应商名称已存在")
				}
			}
			raw, _ := json.Marshal(m)
			sealed, e := identity.SealMaterial(s.auth.Root.Key, "assistant/provider/"+id, string(raw))
			if e != nil {
				return e
			}
			v.Web[id] = sealed
			if cmd.Default {
				v.Selected = id
			}
			reset = v.Selected == id
		case "select":
			if c.providers[id].Binding() == "" {
				return problem(409, "供应商不存在或配置无效")
			}
			v.Selected = id
			reset = true
		case "delete":
			if _, ok := v.Web[id]; !ok {
				return problem(409, "只能删除在面板创建的供应商")
			}
			delete(v.Web, id)
			if v.Selected == id {
				v.Selected = ""
				reset = true
			}
		case "mcp":
			if cmd.MCP == nil && cmd.Legacy == nil {
				return problem(422, "请明确指定 MCP 权限")
			}
			if cmd.MCP != nil {
				v.MCPDisabled = !*cmd.MCP
			}
			if cmd.Legacy != nil {
				v.LegacyDisabled = !*cmd.Legacy
			}
			id = "service"
			if v.MCPDisabled {
				id += "/stopped"
			} else {
				id += "/allowed"
			}
			if v.LegacyDisabled {
				id += "/legacy-off"
			}
		default:
			return problem(422, "请选择供应商操作")
		}
		if reset {
			if e = persist.Save(tx, assistantBindingKey, ""); e != nil {
				return e
			}
		}
		v.Version++
		if e = persist.Save(tx, assistantProfilesKey, v); e != nil {
			return e
		}
		return audit(tx, "admin", "assistant_"+cmd.Action, id)
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": id}, nil
}

func (s *Server) modelConfig(env assistant.Providers, legacy bool) (any, error) {
	v, e := assistantPreferences(s.db)
	if e != nil {
		return nil, e
	}
	c, e := s.resolveModels(v, env)
	if e != nil {
		return nil, e
	}
	p := c.providers[v.Selected]
	enabled, e := s.assistantEnabled(p)
	if e != nil {
		return nil, e
	}
	tools, e := s.assistantTools()
	if e != nil {
		return nil, e
	}
	clients, e := readMCP(s.db)
	if e != nil {
		return nil, e
	}
	configured := os.Getenv("HOPAXIS_AI_ENDPOINT") != "" || os.Getenv("HOPAXIS_AI_PROFILES") != "" || os.Getenv("HOPAXIS_AI_MODEL") != "" || os.Getenv("HOPAXIS_AI_API_KEY") != ""
	return map[string]any{
		"providers": c.list(), "provider": v.Selected, "provider_version": v.Version, "enabled": enabled, "host": p.Host(), "binding": p.Binding(),
		"environment": map[string]any{"configured": configured, "available": len(env)}, "web_providers": len(v.Web),
		"mcp": legacy, "mcp_enabled": !v.MCPDisabled, "legacy_enabled": !v.LegacyDisabled, "mcp_clients": len(clients.Clients),
		"keywords": assistant.Keywords, "mcp_tools": tools, "mcp_catalog": assistant.Catalog(),
	}, nil
}

type modelProbe struct {
	ID      string      `json:"id"`
	Host    string      `json:"host"`
	Version int64       `json:"version"`
	Binding string      `json:"binding"`
	Draft   *modelInput `json:"draft"`
	lifecycleApproval
}

func (s *Server) probeModel(r *http.Request, env assistant.Providers, discover bool, slots chan struct{}) (any, error) {
	var req modelProbe
	r.Body = http.MaxBytesReader(nil, r.Body, 16<<10)
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	if !req.Confirm || !s.primaryAdmin(r) {
		return nil, problem(409, "请核对模型服务主机并确认本次访问")
	}
	if !s.portalAuth.allow("assistant-model-list/"+browserHash(r, cookieName), 12, time.Minute) {
		return nil, problem(429, "模型请求过于频繁")
	}
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	default:
		return nil, problem(429, "请稍后重试")
	}
	var selected assistant.Provider
	action := "assistant_verify"
	if discover {
		action = "assistant_discover"
	}
	choose := func(tx *sql.Tx) error {
		v, e := assistantPreferences(tx)
		if e != nil {
			return e
		}
		c, e := s.resolveModels(v, env)
		if e != nil {
			return e
		}
		target := req.ID
		if req.Draft != nil {
			if req.Draft.Key != "" && (s.sameAdminPassword(req.Draft.Key) || req.Draft.Key == req.OTP) {
				return problem(422, "请使用独立的模型密钥")
			}
			if req.Version != v.Version {
				return problem(409, "模型设置已更新，请刷新后重试")
			}
			_, selected, e = s.prepareModel(*req.Draft, c, discover)
			if e != nil {
				return e
			}
			target = "draft"
		} else {
			selected = c.providers[req.ID]
			if selected.Managed() && (req.Version != v.Version || req.Binding != selected.Binding()) || selected.Host() != req.Host || selected.Binding() == "" {
				return problem(409, "请核对模型服务主机并确认本次访问")
			}
		}
		return audit(tx, "admin", action, target)
	}
	var err error
	if req.Draft != nil {
		err = s.approveLifecycle(r, req.lifecycleApproval, choose)
	} else {
		err = s.db.Update(choose)
	}
	if err != nil {
		return nil, err
	}
	// Release the transaction and all server locks before opening a connection.
	if discover {
		models, e := selected.Models(r.Context())
		if e != nil {
			return nil, problem(502, "模型列表不可用，请核对服务配置或手动填写模型 ID")
		}
		return map[string]any{"models": models}, nil
	}
	if e := selected.Probe(r.Context()); e != nil {
		return nil, problem(502, "模型验证失败，请核对服务地址、模型 ID 和密钥")
	}
	return map[string]bool{"verified": true}, nil
}
