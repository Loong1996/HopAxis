package control

import (
	"database/sql"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

// Guidance is never an input to advanceGuide. Even a compromised provider
// response is display-only text, scoped to a single current review.
func (s *Server) explainStep(r *http.Request, provider assistant.Provider) (any, error) {
	var in struct {
		ID       string `json:"id"`
		Revision int64  `json:"revision"`
		Binding  string `json:"binding"`
		Confirm  bool   `json:"confirm"`
	}
	if e := decode(r, &in); e != nil {
		return nil, e
	}
	if !in.Confirm || provider.Binding() == "" || provider.Binding() != in.Binding {
		return nil, problem(409, "请确认本次模型和允许发送的操作名称")
	}
	session := browserHash(r, cookieName)
	if !s.portalAuth.allow("guide-advice/"+session, 8, time.Minute) {
		return nil, problem(429, "请稍等再分析")
	}
	var kinds []string
	var index int
	verify := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if session == "" || !time.Now().Before(s.sessions[session]) {
			return problem(401, "请重新登录")
		}
		if enabled, e := s.assistantEnabled(provider); e != nil || !enabled {
			return problem(403, "模型授权未开启")
		}
		a := chatActor{Admin: true, Channel: "web", Subject: "admin", Security: identity.Hash(string(s.auth.PasswordHash)), Session: session}
		return s.db.Update(func(tx *sql.Tx) error {
			p, e := loadBotPolicy(tx)
			if e != nil {
				return e
			}
			q, e := s.readSequence(tx, a)
			if e != nil {
				return e
			}
			if q.Stage != "review" || q.ID != in.ID || q.Revision != in.Revision || q.Expires <= time.Now().Unix() {
				return problem(409, "当前步骤已变化或过期")
			}
			kinds = nil
			index = q.Index
			for _, step := range q.Steps {
				op, ok := assistant.OperationFor(step.Input.Kind)
				if !ok || !s.guideAllowed(a, p, op) {
					return problem(403, "步骤权限已变化")
				}
				kinds = append(kinds, op.Kind)
			}
			return nil
		})
	}
	if e := verify(); e != nil {
		return nil, e
	}
	text, e := provider.ExplainStep(r.Context(), kinds, index)
	if e != nil {
		return nil, problem(502, "模型暂不可用，仍可手动核对")
	}
	if e = verify(); e != nil {
		return nil, e
	}
	return map[string]string{"advice": text}, nil
}
