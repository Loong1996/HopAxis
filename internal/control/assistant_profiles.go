package control

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const assistantProfilesKey = "assistant/profiles/v1"

type assistantSettings struct {
	Selected string
	Profiles map[string]assistant.Generation
	Version  int64
}

func assistantPreferences(db persist.DB) (assistantSettings, error) {
	var v assistantSettings
	e := persist.Load(db, assistantProfilesKey, &v)
	if errors.Is(e, sql.ErrNoRows) {
		return assistantSettings{"default", map[string]assistant.Generation{}, 0}, nil
	}
	if e != nil || v.Profiles == nil {
		return v, problem(500, "无法读取模型档案")
	}
	return v, nil
}
func (v assistantSettings) list(pool assistant.Providers) []assistant.Profile {
	list := []assistant.Profile{}
	for id, p := range pool {
		if g, ok := v.Profiles[id]; ok {
			if tuned := p.Tune(g); tuned.Binding() != "" {
				p = tuned
			}
		}
		list = append(list, p.Profile())
	}
	slices.SortFunc(list, func(a, b assistant.Profile) int { return strings.Compare(a.ID, b.ID) })
	return list
}
func (s *Server) modelRoutes(mux *http.ServeMux, pool assistant.Providers) func() (assistant.Provider, error) {
	slots := make(chan struct{}, 2)
	s.adminRoute(mux, "POST /assistant/models", func(r *http.Request) (any, error) {
		var req struct {
			ID, Host string
			Confirm  bool
		}
		r.Body = http.MaxBytesReader(nil, r.Body, 4096)
		if e := decode(r, &req); e != nil {
			return nil, e
		}
		p, ok := pool[req.ID]
		if !ok || p.Host() != req.Host || !req.Confirm {
			return nil, problem(409, "请核对模型服务主机并确认刷新")
		}
		if !s.portalAuth.allow("assistant-model-list/"+browserHash(r, cookieName), 12, time.Minute) {
			return nil, problem(429, "模型列表刷新过于频繁")
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			return nil, problem(429, "请稍后再刷新模型")
		}
		ids, e := p.Models(r.Context())
		if e != nil {
			return nil, problem(502, "模型列表不可用，请核对服务配置或手动填写模型 ID")
		}
		return map[string]any{"models": ids}, nil
	})
	s.adminRoute(mux, "POST /assistant/providers", func(r *http.Request) (any, error) {
		var req struct {
			assistant.Profile
			Version int64  `json:"version"`
			Confirm bool   `json:"confirm"`
			Ticket  string `json:"ticket"`
		}
		r.Body = http.MaxBytesReader(nil, r.Body, 4096)
		if e := decode(r, &req); e != nil {
			return nil, e
		}
		p, ok := pool[req.ID]
		if !ok || req.Host != p.Host() {
			return nil, problem(409, "请核对供应商及目标主机")
		}
		if p.Tune(req.Generation).Binding() == "" {
			return nil, problem(422, "请核对模型 ID、温度 0–2 和输出上限 1–8192")
		}
		session := browserHash(r, cookieName)
		s.mu.Lock()
		defer s.mu.Unlock()
		if session == "" || !time.Now().Before(s.sessions[session]) {
			return nil, problem(401, "请重新登录")
		}
		digest := memberHash([]any{req.Profile, req.Version, p.Tune(req.Generation).Binding()})
		if !req.Confirm {
			if !s.portalAuth.allow("assistant-profile/"+session, 30, time.Minute) {
				return nil, problem(429, "请稍后再预览")
			}
			ticket := identity.Random()
			e := s.portalAuth.issue("assistant-profile/"+ticket, portalProof{Purpose: "assistant-profile", Browser: session, Digest: digest, Expires: time.Now().Unix() + 180})
			return map[string]any{"profile": req.Profile, "ticket": ticket}, e
		}
		proof, valid := s.portalAuth.lookup("assistant-profile/"+req.Ticket, true)
		if !valid || proof.Purpose != "assistant-profile" || proof.Browser != session || proof.Digest != digest {
			return nil, problem(409, "请重新预览模型设置")
		}
		return nil, s.db.Update(func(tx *sql.Tx) error {
			v, e := assistantPreferences(tx)
			if e != nil {
				return e
			}
			if v.Version != req.Version {
				return problem(409, "模型设置已更新，请刷新后重试")
			}
			v.Selected = req.ID
			v.Profiles[req.ID] = req.Generation
			v.Version++
			if e = persist.Save(tx, assistantProfilesKey, v); e != nil {
				return e
			}
			if e = persist.Save(tx, assistantBindingKey, ""); e != nil {
				return e
			}
			return audit(tx, "admin", "assistant_provider", req.ID)
		})
	})
	return func() (assistant.Provider, error) {
		v, e := assistantPreferences(s.db)
		p := pool[v.Selected]
		if g, ok := v.Profiles[v.Selected]; ok {
			p = p.Tune(g)
		}
		return p, e
	}
}
