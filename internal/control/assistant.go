package control

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func init() {
	register(module{App: "assistant", Routes: (*Server).assistantRoutes})
}

const assistantBindingKey = "assistant-provider"
const assistantToolsKey = "assistant-mcp-tools"

func (s *Server) assistantTools() ([]string, error) {
	return assistantToolsFrom(s.db)
}
func assistantToolsFrom(db persist.DB) ([]string, error) {
	var names []string
	err := persist.Load(db, assistantToolsKey, &names)
	if errors.Is(err, sql.ErrNoRows) {
		return assistant.DefaultTools(), nil
	}
	selection, ok := assistant.ToolSelection(names)
	if err != nil || !ok || names == nil {
		return nil, problem(500, "无法读取 MCP 工具授权")
	}
	return selection, nil
}

func (s *Server) assistantEnabled(provider assistant.Provider) (bool, error) {
	if provider.Binding() == "" {
		return false, nil
	}
	var binding string
	err := persist.Load(s.db, assistantBindingKey, &binding)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return binding == provider.Binding(), err
}

func (s *Server) assistantRoutes(mux *http.ServeMux) {
	s.assistantPlanRoutes(mux)
	pool := assistant.EnvironmentProviders()
	currentProvider := s.modelRoutes(mux, pool)
	s.adminRoute(mux, "POST /assistant/steps/advice", func(r *http.Request) (any, error) {
		provider, e := currentProvider()
		if e != nil {
			return nil, e
		}
		return s.explainStep(r, provider)
	})
	mcp := assistant.NewMCP(s.assistantQuery)
	mcp.Selection = s.assistantTools
	mcp.Authorize = s.mcpAuthorize
	mcp.Details = s.mcpDetails
	s.adminRoute(mux, "GET /assistant/clients", s.mcpManagement)
	s.adminRoute(mux, "POST /assistant/clients", s.mcpManagement)
	mux.Handle("/api/v2/mcp", mcp)
	s.adminRoute(mux, "GET /assistant/config", func(r *http.Request) (any, error) {
		prefs, err := assistantPreferences(s.db)
		if err != nil {
			return nil, err
		}
		provider := pool[prefs.Selected]
		if g, ok := prefs.Profiles[prefs.Selected]; ok {
			provider = provider.Tune(g)
		}
		enabled, err := s.assistantEnabled(provider)
		if err != nil {
			return nil, err
		}
		selection, err := s.assistantTools()
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"providers": prefs.list(pool), "provider": prefs.Selected, "provider_version": prefs.Version, "enabled": enabled, "host": provider.Host(), "binding": provider.Binding(), "mcp": mcp.Enabled(),
			"keywords": assistant.Keywords, "mcp_tools": selection, "mcp_catalog": assistant.Catalog(),
		}, nil
	})
	s.adminRoute(mux, "POST /assistant/config", func(r *http.Request) (any, error) {
		var req struct {
			Enabled *bool    `json:"enabled"`
			Binding string   `json:"binding"`
			Tools   []string `json:"mcp_tools"`
		}
		r.Body = http.MaxBytesReader(nil, r.Body, 4096)
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if req.Enabled == nil && req.Tools == nil {
			return nil, problem(400, "请明确指定模型开关或 MCP 工具")
		}
		selection, ok := assistant.ToolSelection(req.Tools)
		if !ok {
			return nil, problem(422, "请勿选择重复或未知工具。启用概览须同时启用节点、线路、作业和流量。")
		}
		provider, e := currentProvider()
		if e != nil {
			return nil, e
		}
		value, action := "", "disable"
		if req.Enabled != nil && *req.Enabled {
			if provider.Binding() == "" || req.Binding != provider.Binding() {
				return nil, problem(409, "请先配置模型并刷新设置，核对目标后再启用")
			}
			value, action = provider.Binding(), "enable"
		}
		return nil, s.db.Update(func(tx *sql.Tx) error {
			if req.Tools != nil {
				if err := persist.Save(tx, assistantToolsKey, selection); err != nil {
					return err
				}
				if err := audit(tx, "admin", "assistant_mcp_tools", strings.Join(selection, ",")); err != nil {
					return err
				}
			}
			if req.Enabled == nil {
				return nil
			}
			if err := persist.Save(tx, assistantBindingKey, value); err != nil {
				return err
			}
			return audit(tx, "admin", "assistant", action)
		})
	})
	// Cap expensive work independently of the SQLite pool. A slow inference
	// provider cannot tie up a database connection or block local queries.
	slots := make(chan struct{}, 2)
	s.adminRoute(mux, "POST /assistant/chat", func(r *http.Request) (any, error) {
		var req struct {
			Question string           `json:"question"`
			Analyze  bool             `json:"analyze"`
			Context  *assistant.Query `json:"context"`
			Binding  *string          `json:"binding"`
		}
		r.Body = http.MaxBytesReader(nil, r.Body, 8192)
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if strings.TrimSpace(req.Question) == "" || len(req.Question) > 2048 {
			return nil, problem(422, "请输入 1 至 2048 字节的问题")
		}
		var previous assistant.Query
		if req.Context != nil {
			if !req.Context.Valid() {
				return nil, problem(422, "无效的追问主题或周期")
			}
			previous = *req.Context
		}
		q := assistant.Resolve(req.Question, previous)
		if req.Analyze && (q.Topic == assistant.Health || q.Topic == assistant.Quota) {
			return nil, problem(422, "健康定位和额度分析仅支持本地查询")
		}
		var locations assistantLocations
		result, err := s.assistantSnapshot(r.Context(), q, &locations)
		if err != nil {
			return nil, problem(500, "无法读取运维状态")
		}
		answer := map[string]any{
			"topic": q.Topic, "context": q, "summary": result.Summary(), "report": result,
			"checks": result.Checks(),
		}
		if len(locations.Nodes)+len(locations.Services) > 0 {
			answer["locations"] = locations
		}
		if u := result.Usage; u != nil && u.Rows > 0 {
			// Keep byte-level precision above Number.MAX_SAFE_INTEGER.
			answer["bytes"] = map[string]string{"rx": strconv.FormatUint(u.RX, 10), "tx": strconv.FormatUint(u.TX, 10)}
		}
		if !req.Analyze {
			return answer, nil
		}
		provider, e := currentProvider()
		if e != nil {
			return nil, e
		}
		enabled, err := s.assistantEnabled(provider)
		if err != nil {
			return nil, err
		}
		if req.Binding != nil && *req.Binding != provider.Binding() {
			return nil, problem(409, "模型配置已变化，请刷新后重新确认")
		}
		if !enabled {
			return nil, problem(409, "模型未启用，请使用本地查询")
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			answer["warning"] = "模型忙，请稍后重试。已显示本地结果。"
			return answer, nil
		}
		text, err := provider.Analyze(r.Context(), result)
		if err != nil {
			answer["warning"] = "模型分析失败，已显示本地结果。"
		} else {
			answer["analysis"] = text
		}
		return answer, nil
	})
}
