package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The encrypted record contains typed intent and reconciliation references.
// Raw chat conversations, session cookies, model text and confirmation
// tokens have no place in the restartable state.
type guideStep struct {
	Input   assistant.Intent
	Key     string
	Receipt guideReceipt
}
type guideReceipt struct{ Job, Order, Result string }
type guideSequence struct {
	ID, Principal, Stage           string
	Revision, Created              int64
	Index                          int
	Steps                          []guideStep
	Scope, Token, Proof, Challenge string
	Expires                        int64
	AnswerPage                     int
}
type guideRequest struct {
	Account  string `json:"account,omitempty"`
	ID       string `json:"id,omitempty"`
	Revision int64  `json:"revision,omitempty"`
	Action   string `json:"action"`
	Text     string `json:"text,omitempty"`
	Token    string `json:"token,omitempty"`
}
type guideOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}
type guideResponse struct {
	Account  string                `json:"account,omitempty"`
	ID       string                `json:"id,omitempty"`
	Revision int64                 `json:"revision"`
	Stage    string                `json:"stage"`
	Index    int                   `json:"index"`
	Steps    []string              `json:"steps,omitempty"`
	Receipts []string              `json:"receipts,omitempty"`
	Prompt   string                `json:"prompt,omitempty"`
	Field    string                `json:"field,omitempty"`
	Options  []guideOption         `json:"options,omitempty"`
	More     bool                  `json:"more,omitempty"`
	Page     int                   `json:"page,omitempty"`
	Summary  string                `json:"summary,omitempty"`
	Token    string                `json:"token,omitempty"`
	Expires  int64                 `json:"expires,omitempty"`
	Actions  []assistant.Operation `json:"actions,omitempty"`
}
type guideDecision struct {
	Text, Proof string
	apply       func() (guideReceipt, error)
}

func (a chatActor) web() bool { return a.Channel == "web" || a.Channel == "portal" }
func (a chatActor) guidePrincipal() string {
	return memberHash([]any{a.Channel, a.Admin, a.Subject, a.Account, a.Generation, a.Security})
}
func (a chatActor) guideKey() string { return "assistant/sequence/v1/" + identity.Hash(a.label()) }
func (s *Server) readSequence(tx *sql.Tx, a chatActor) (guideSequence, error) {
	var seq guideSequence
	var value string
	if err := persist.Load(tx, a.guideKey(), &value); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return seq, nil
		}
		return seq, err
	}
	if value == "" {
		return seq, nil
	}
	raw, e := identity.OpenMaterial(s.auth.Root.Key, a.guideKey(), value)
	if e != nil || json.Unmarshal([]byte(raw), &seq) != nil || len(seq.Steps) == 0 || len(seq.Steps) > 12 || seq.Index < 0 || seq.Index >= len(seq.Steps) {
		return guideSequence{}, problem(409, "待办记录无法核验，请先对账")
	}
	if seq.Principal != a.guidePrincipal() || time.Now().Unix() >= seq.Created+86400 {
		return guideSequence{}, persist.Save(tx, a.guideKey(), "")
	}
	return seq, nil
}
func (s *Server) saveSequence(tx *sql.Tx, a chatActor, q *guideSequence) error {
	raw, e := json.Marshal(q)
	if e != nil {
		return e
	}
	sealed, e := identity.SealMaterial(s.auth.Root.Key, a.guideKey(), string(raw))
	if e != nil {
		return e
	}
	return persist.Save(tx, a.guideKey(), sealed)
}
func (q guideSequence) done() bool {
	return q.Stage == "completed" || q.Stage == "canceled" || q.Stage == "failed"
}
func (q *guideSequence) clear() {
	q.Scope = ""
	q.Proof = ""
	q.Token = ""
	q.Expires = 0
	q.Challenge = ""
	q.AnswerPage = 0
}
func (q *guideSequence) accepted() {
	q.clear()
	if q.Index == len(q.Steps)-1 {
		q.Stage = "completed"
	} else {
		q.Stage = "ready"
	}
}
func (q *guideSequence) reconcile(tx *sql.Tx) error {
	if q.Stage != "waiting" {
		return nil
	}
	r := &q.Steps[q.Index].Receipt
	var label string
	switch {
	case r.Job != "":
		job, e := read[spec.Job](tx, "SELECT body FROM jobs WHERE id=?", r.Job)
		if e != nil {
			return problem(409, "变更结果待核实。请先对账，不要重复执行。")
		}
		label = job.Status
	case r.Order != "":
		order, _, e := commerceLookupOrder(tx, r.Order)
		if e != nil {
			return problem(409, "订单结果待核实。请先对账，不要重复执行。")
		}
		label = order.State
	default:
		return problem(409, "缺少回执，不能继续")
	}
	switch label {
	case "completed", "succeeded":
		r.Result = "已完成"
		q.accepted()
	case "failed", "refunded", "canceled":
		r.Result = "执行失败或已补偿，请核对业务记录"
		q.Stage = "failed"
		q.clear()
	case "pending", "awaiting", "rolling_back":
		r.Result = botState(label)
	default:
		r.Result = "结果待核实，后续步骤未执行"
	}
	return nil
}
func (q guideSequence) render(a chatActor, ops []assistant.Operation) guideResponse {
	v := guideResponse{Account: a.Account, ID: q.ID, Revision: q.Revision, Stage: q.Stage, Index: q.Index, Actions: ops}
	if v.Stage == "" {
		v.Stage = "idle"
		return v
	}
	for _, s := range q.Steps {
		op, exists := assistant.OperationFor(s.Input.Kind)
		if !exists || !slices.ContainsFunc(ops, func(allowed assistant.Operation) bool { return allowed.Kind == op.Kind }) {
			// Keep the cursor usable for cancellation without displaying a
			// historical financial receipt outside the operator's current scope.
			v.Steps = append(v.Steps, "步骤权限已撤销")
			v.Receipts = append(v.Receipts, "")
			continue
		}
		v.Steps = append(v.Steps, op.Label)
		v.Receipts = append(v.Receipts, s.Receipt.Result)
	}
	v.Expires = q.Expires
	return v
}
func (s *Server) guideAllowed(a chatActor, p botPolicy, op assistant.Operation) bool {
	if !s.appEnabled("assistant") {
		return false
	}
	if !a.Admin {
		return p.UserGuide && s.appEnabled("commerce") && op.Scope == assistant.Personal
	}
	if !p.AdminGuide || !slices.Contains(p.Scopes, op.Scope) || op.Scope == assistant.Personal {
		return false
	}
	switch op.Kind {
	case "create-template", "create-group", "create-plan", "plan-price", "meter-policy", "meter-grant", "meter-stop", "resource-grant", "resource-revoke":
		if a.Channel != "web" {
			return false
		}
		if strings.HasPrefix(op.Kind, "meter-") && (!slices.Contains(p.Scopes, "plans") || !slices.Contains(p.Scopes, "grants")) {
			return false
		}
	}
	if op.Scope == "bulletins" {
		return s.appEnabled("bulletins")
	}
	if slices.Contains([]string{"accounts", "grants", "plans", "subscriptions", "ledger", "adjust", "settings"}, op.Scope) {
		return s.appEnabled("commerce")
	}
	return true
}

// The same caller-owned transaction covers the selected step, its mutation,
// the receipt and the audit trail. The next step always needs a new review.
func (s *Server) advanceGuide(tx *sql.Tx, a chatActor, p botPolicy, req guideRequest) (guideResponse, error) {
	var none guideResponse
	ops := slices.DeleteFunc(assistant.Operations(a.Admin, p.Scopes), func(op assistant.Operation) bool { return !s.guideAllowed(a, p, op) })
	if len(ops) == 0 {
		return none, problem(403, "当前账号没有分步助手权限")
	}
	q, e := s.readSequence(tx, a)
	if e != nil {
		return none, e
	}
	oldStage := q.Stage
	if e = q.reconcile(tx); e != nil {
		return none, e
	}
	if req.Action == "status" {
		if oldStage != q.Stage {
			q.Revision++
			if e = s.saveSequence(tx, a, &q); e != nil {
				return none, e
			}
		}
		return q.render(a, ops), nil
	}
	if !slices.Contains([]string{"begin", "resume", "answer", "choice", "more", "cancel", "confirm", "next", "back"}, req.Action) {
		return none, problem(422, "请选择有效步骤")
	}
	if req.Action == "begin" {
		if q.ID != "" && !q.done() {
			return none, problem(409, "已有未完成计划，请先继续或取消")
		}
		parsed, e := assistant.ParseIntents(req.Text, a.Admin)
		if e != nil {
			return none, problem(422, e.Error())
		}
		q = guideSequence{ID: identity.Random(), Created: time.Now().Unix(), Principal: a.guidePrincipal(), Stage: "asking"}
		for _, input := range parsed {
			op, ok := assistant.OperationFor(input.Kind)
			if !ok || !s.guideAllowed(a, p, op) {
				return none, problem(403, "请求包含未授权步骤，整份请求未创建")
			}
			q.Steps = append(q.Steps, guideStep{Key: identity.Random(), Input: input})
		}
	} else {
		if q.ID == "" {
			return none, problem(404, "当前没有可继续的计划")
		}
		if req.ID != q.ID || req.Revision != q.Revision {
			return none, problem(409, "步骤已更新，请先核对最新回执")
		}
	}
	save := func(v guideResponse) (guideResponse, error) {
		q.Revision++
		v.Revision = q.Revision
		if e := s.saveSequence(tx, a, &q); e != nil {
			return none, e
		}
		detail := fmt.Sprintf("%s/%d/%s/%s", q.ID, q.Index+1, q.Steps[q.Index].Input.Kind, q.Stage)
		if e := audit(tx, a.label(), "assistant_step_"+req.Action, detail); e != nil {
			return none, e
		}
		return v, nil
	}
	if q.done() {
		if req.Action == "confirm" {
			return none, problem(409, "此步骤已结束，请核对回执")
		}
		return save(q.render(a, ops))
	}
	if req.Action == "cancel" {
		// Cancellation never attempts to undo a committed operation. A pending
		// operation stays in the regular ledger and job list for reconciliation.
		if q.Stage == "waiting" {
			q.Steps[q.Index].Receipt.Result = "已提交，取消后续步骤，当前业务请在原页面核对"
		}
		q.Stage = "canceled"
		q.clear()
		return save(q.render(a, ops))
	}
	if q.Stage == "waiting" {
		if req.Action == "confirm" {
			return none, problem(409, "确认已提交，请核对回执")
		}
		return save(q.render(a, ops))
	}
	if q.Stage == "ready" {
		if req.Action != "next" {
			if req.Action == "confirm" {
				return none, problem(409, "请勿重复确认")
			}
			return save(q.render(a, ops))
		}
		q.Index++
		q.Stage = "asking"
	} else if req.Action == "next" {
		return none, problem(409, "当前步骤尚未完成")
	}
	step := &q.Steps[q.Index]
	op, ok := assistant.OperationFor(step.Input.Kind)
	if !ok || !s.guideAllowed(a, p, op) {
		return none, problem(403, "此步骤已撤权")
	}
	currentScope := memberHash([]any{a.binding(), p.Version, s.apps.value.Load().Revision, step.Key})
	if req.Action == "confirm" {
		now := time.Now().Unix()
		if q.Stage != "review" || q.Expires <= now || q.Scope != currentScope || req.Token == "" || !identity.Matches(q.Token, identity.Hash(req.Token)) {
			return none, problem(409, "确认过期或权限已变化，请重新预览")
		}
		decision, e := s.guideDecision(tx, a, p, step)
		if e != nil {
			return none, e
		}
		if decision.Proof == "" || decision.Proof != q.Proof || time.Now().Unix() >= q.Expires {
			return none, problem(409, "当前版本、金额或授权已变化，请重新核对")
		}
		r, e := decision.apply()
		if e != nil {
			return none, e
		}
		if time.Now().Unix() >= q.Expires {
			return none, problem(409, "确认已过期，本次变更未提交")
		}
		step.Receipt = r
		q.clear()
		if r.Job != "" || r.Order != "" {
			q.Stage = "waiting"
			if e = q.reconcile(tx); e != nil {
				return none, e
			}
		} else {
			q.accepted()
		}
		return save(q.render(a, ops))
	}
	if req.Action == "back" {
		step.Input.Route = nil
		step.Input.Values = nil
		q.Stage = "asking"
		q.clear()
	}
	if len(step.Input.Values) > 0 && step.Input.Values[0] == "$last-account" {
		if q.Index == 0 || len(q.Steps[q.Index-1].Input.Values) == 0 {
			return none, problem(409, "需要重新指定账户")
		}
		step.Input.Values[0] = q.Steps[q.Index-1].Input.Values[0]
	}
	if req.Action == "answer" || req.Action == "choice" || req.Action == "more" {
		if q.Stage != "asking" || q.Challenge == "" || req.Token == "" || !identity.Matches(q.Challenge, req.Token) || currentScope != q.Scope || time.Now().Unix() >= q.Expires {
			return none, problem(409, "问题已失效，请重新读取")
		}
		if req.Action == "more" {
			if req.Text == "prev" {
				q.AnswerPage = max(0, q.AnswerPage-1)
			} else {
				q.AnswerPage = min(5000, q.AnswerPage+1)
			}
		} else {
			value := strings.TrimSpace(req.Text)
			if req.Action == "choice" {
				question, e := guideQuestion(tx, a, op, step, q.AnswerPage)
				if e != nil {
					return none, e
				}
				i, e := strconv.Atoi(value)
				if e != nil || i < 0 || i >= len(question.Options) || memberHash(question.Options) != q.Proof {
					return none, problem(409, "选项已变化，请重新选择")
				}
				value = question.Options[i].Value
			}
			if value == "" || len(value) > 1000 || !textOps(value, 840) || strings.HasPrefix(value, "$") {
				return none, problem(422, "请填写有效的单项内容")
			}
			if e := guideAnswer(op, step, value); e != nil {
				return none, e
			}
			q.AnswerPage = 0
		}
	}
	question, e := guideQuestion(tx, a, op, step, q.AnswerPage)
	if e != nil {
		return none, e
	}
	q.Scope = currentScope
	q.Expires = min(time.Now().Unix()+180, q.Created+86400)
	if question.Field != "" {
		q.Stage = "asking"
		q.Token = ""
		q.Challenge = identity.Random()
		q.Proof = memberHash(question.Options)
		v := q.render(a, ops)
		v.Field, v.Prompt, v.Options, v.More, v.Page, v.Token = question.Field, question.Prompt, question.Options, question.More, question.Page, q.Challenge
		return save(v)
	}
	decision, e := s.guideDecision(tx, a, p, step)
	if e != nil {
		return none, e
	}
	token := identity.Random()
	q.Stage = "review"
	q.Token = identity.Hash(token)
	q.Challenge = ""
	q.Proof = decision.Proof
	v := q.render(a, ops)
	v.Summary = decision.Text
	v.Token = token
	return save(v)
}
func (s *Server) guideHTTP(r *http.Request, admin bool) (any, error) {
	var cmd guideRequest
	if err := decode(r, &cmd); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var v guideResponse
	err := s.db.Update(func(tx *sql.Tx) error {
		p, e := loadBotPolicy(tx)
		if e != nil {
			return e
		}
		a := chatActor{Admin: admin}
		if admin {
			a.Channel = "web"
			a.Subject = "admin"
			a.Security = identity.Hash(string(s.auth.PasswordHash))
			a.Session = browserHash(r, cookieName)
			if a.Session == "" || !time.Now().Before(s.sessions[a.Session]) {
				return problem(401, "请重新登录")
			}
		} else {
			if supportMode(r) != nil || r.Header.Get(supportHeader) != "" {
				return problem(403, "代看会话不能使用个人助手")
			}
			account, e := commercePrincipal(tx, r)
			if e != nil || account != cmd.Account {
				return problem(401, "请核对当前账户")
			}
			a.Channel = "portal"
			a.Subject = account
			a.Account = account
			a.Session = browserHash(r, commerceCookie)
			_, a.Security, e = portalSecurity(tx, a.Account)
			if e != nil {
				return e
			}
		}
		v, e = s.advanceGuide(tx, a, p, cmd)
		if e == nil {
			e = r.Context().Err()
		}
		return e
	})
	return v, err
}
func init() {
	register(module{App: "assistant", Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "POST /assistant/steps", func(r *http.Request) (any, error) { return s.guideHTTP(r, true) })
		m.HandleFunc("POST /api/v2/portal/assistant/steps", func(w http.ResponseWriter, r *http.Request) {
			if _, e := commercePrincipal(s.db, r); e != nil {
				write(w, nil, e)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
			if kind, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(kind) != "application/json" {
				write(w, nil, problem(415, "请使用 JSON"))
				return
			}
			v, e := s.guideHTTP(r, false)
			write(w, v, e)
		})
	}})
}
