package control

import (
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Public replies remain in commerce_replies. Internal notes and attachment
// bodies must never be selected by the legacy thread or notification APIs.
type ticketMeta struct {
	Resource                                     string `json:",omitempty"`
	Diagnosis                                    string `json:",omitempty"`
	Category, Priority, Plan, Assignee, Revision string
	UserEvent                                    int `json:",omitempty"`
	SeenAdmin, SeenUser, Rating                  int
	Comment                                      string
	RatedAt                                      int64          `json:",omitempty"`
	History                                      []ticketRating `json:",omitempty"`
	Notes                                        []ticketNote
	Files                                        []ticketFile
	// Keep private names and IDs out of the legacy public Files array.
	InternalFiles []ticketFile `json:",omitempty"`
}
type ticketRating struct {
	Rating  int    `json:"rating"`
	Comment string `json:"comment"`
	At      int64  `json:"at,omitempty"`
}

func (m *ticketMeta) archiveRating() {
	if m.Rating == 0 {
		return
	}
	m.History = append(m.History, ticketRating{m.Rating, m.Comment, m.RatedAt})
	m.Rating, m.Comment, m.RatedAt = 0, "", 0
}
func ticketFinished(state string) bool { return state == "resolved" || state == "closed" }

type ticketNote struct {
	Text string `json:"text"`
	At   int64  `json:"at"`
}
type ticketCommand struct {
	// New optional fields must encode to nothing on pre-upgrade receipt replays.
	Limits      *ticketLimits             `json:"limits,omitempty"`
	Confirm     string                    `json:"confirm,omitempty"`
	Preferences *ticketPush               `json:"preferences,omitempty"`
	Resource    string                    `json:"resource,omitempty"`
	Service     string                    `json:"service,omitempty"`
	Diagnosis   string                    `json:"diagnosis,omitempty"`
	Account     string                    `json:"account"`
	Action      string                    `json:"action"`
	Key         string                    `json:"key"`
	ID          string                    `json:"id"`
	Version     string                    `json:"version"`
	Subject     string                    `json:"subject"`
	Text        string                    `json:"text"`
	Plan        string                    `json:"plan"`
	Category    string                    `json:"category"`
	Priority    string                    `json:"priority"`
	Assignee    string                    `json:"assignee"`
	Rating      int                       `json:"rating"`
	File        *ticketUpload             `json:"file"`
	Files       ticketArray[ticketUpload] `json:"files"`
	Tickets     ticketArray[ticketTarget] `json:"tickets"`
	Snippets    ticketArray[string]       `json:"snippets"`
	Comment     string                    `json:"comment"`
	FileID      string                    `json:"file_id"`
	Enabled     *bool                     `json:"enabled"`
}

func init() { register(module{App: "tickets", Routes: (*Server).ticketRoutes}) }

func (s *Server) ticketRoutes(mux *http.ServeMux) {
	for _, method := range []string{"GET", "POST"} {
		s.adminRoute(mux, method+" /commerce/tickets", func(r *http.Request) (any, error) { return s.ticketAPI(r, true) })
		mux.HandleFunc(method+" /api/v2/portal/tickets", func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, ticketBodyLimit)
			result, err := s.ticketAPI(r, false)
			write(w, result, err)
		})
	}
}
func (s *Server) ticketAPI(r *http.Request, admin bool) (any, error) {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return nil, problem(403, "仅允许同源请求")
	}
	if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, "https://"+r.Host) {
		return nil, problem(403, "仅允许同源请求")
	}
	var cmd ticketCommand
	if r.Method == "POST" {
		typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if typ != "application/json" {
			return nil, problem(415, "需发送 application/json")
		}
		if r.ContentLength > ticketBodyLimit {
			return nil, problem(413, "工单请求过大")
		}
		if r.ContentLength < 0 || r.ContentLength > 128<<10 {
			if !admin {
				if _, err := commercePrincipal(s.db, r); err != nil {
					return nil, err
				}
			}
			select {
			case ticketTransfers <- struct{}{}:
				defer func() { <-ticketTransfers }()
			default:
				return nil, problem(429, "附件上传繁忙，请稍后重试")
			}
		}
		r.Body = http.MaxBytesReader(nil, r.Body, ticketBodyLimit)
		if err := decode(r, &cmd); err != nil {
			return nil, err
		}
	} else {
		cmd.Account = r.URL.Query().Get("account")
	}
	var result any
	err := s.db.Update(func(tx *sql.Tx) error {
		actor := "admin"
		if !admin {
			id, err := commercePrincipal(tx, r)
			if err != nil {
				return err
			}
			if id != cmd.Account || id == "admin" {
				return problem(401, "登录状态已变更，请重新登录")
			}
			actor = id
		}
		cfg, err := commerceConfig(tx)
		if err != nil {
			return err
		}
		if !cfg.Tickets {
			return problem(403, "工单未启用")
		}
		var policy ticketPolicy
		if err = ticketLoad(tx, "ticket-files/v1", &policy); err != nil {
			return err
		}
		if r.Method == "GET" {
			result, err = ticketList(tx, actor, policy, r.URL.Query())
			return err
		}
		if cmd.Action != "attachments" && (cmd.Limits != nil || cmd.Enabled != nil) || cmd.Confirm != "" && cmd.Action != "delete" && cmd.Action != "bulk_delete" {
			return problem(422, "请单独提交附件设置或删除确认")
		}
		if cmd.Action == "preferences" {
			if cmd.Key != "" || cmd.ID != "" || cmd.File != nil || len(cmd.Files) > 0 {
				return problem(400, "推送偏好请求无效")
			}
			result, err = s.ticketPreferences(tx, actor, cmd)
			return err
		}
		if cmd.Preferences != nil {
			return problem(400, "请单独设置工单推送偏好")
		}
		result, err = s.ticketSubmit(tx, actor, cmd, &policy)
		return err
	})
	return result, err
}
func ticketLoad(tx *sql.Tx, key string, value any) error {
	err := persist.Load(tx, key, value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}
func ticketStaff(tx *sql.Tx) ([]string, error) {
	staff, err := readStaff(tx)
	names := []string{"admin"}
	for name, u := range staff {
		if u.active(name, time.Now()) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, err
}
func ticketInfo(tx *sql.Tx, id string) (ticketMeta, int, error) {
	m := ticketMeta{Category: "general", Priority: "normal"}
	if err := ticketLoad(tx, "ticket/v1/"+id, &m); err != nil {
		return m, 0, err
	}
	var n int
	err := tx.QueryRow("SELECT count(*) FROM commerce_replies WHERE ticket=?", id).Scan(&n)
	return m, n, err
}
func (s *Server) ticketChange(tx *sql.Tx, actor string, c ticketCommand, policy *ticketPolicy) (any, error) {
	admin := actor == "admin"
	if c.Action == "resources" {
		if c.File != nil || len(c.Files) > 0 {
			return nil, problem(422, "查询资源不能提交附件")
		}
		return ticketResourceView(tx, actor, c)
	}
	if c.Service != "" || c.Action != "create" && (c.Resource != "" || c.Diagnosis != "") || c.Resource != "" && c.Plan != "" {
		return nil, problem(422, "仅新工单可选择一个资源和对应的自测结果")
	}
	if c.File != nil {
		if len(c.Files) > 0 {
			return nil, problem(422, "请勿同时传入 file 和 files")
		}
		c.Files = append(c.Files, *c.File)
	}
	if len(c.Files) > 0 && c.Action != "create" && c.Action != "reply" && c.Action != "note" {
		return nil, problem(422, "仅新工单、公开回复或内部备注可添加附件")
	}
	switch c.Action {
	case "bulk_close", "bulk_resolve", "bulk_delete", "snippets", "attachments", "start", "resolve", "delete", "note", "assign":
		if !admin {
			return nil, problem(403, "需要主管理员权限")
		}
	}
	switch c.Action {
	case "bulk_close", "bulk_resolve", "bulk_delete":
		return s.ticketBatch(tx, c, policy)
	case "snippets":
		return ticketSaveSnippets(tx, c)
	case "attachments":
		return policy.configure(tx, c)
	}
	if c.Action == "create" {
		if admin || c.ID != "" {
			return nil, problem(403, "仅用户可新建工单")
		}
		if _, err := authorizedTicketRef(tx, actor, c.Resource, c.Diagnosis, true); err != nil {
			return nil, err
		}
		if c.Plan != "" {
			sid, until, _, err := readSubscription(tx, actor, c.Plan)
			if err != nil {
				return nil, err
			}
			if sid == "" || until <= time.Now().Unix() {
				return nil, problem(404, "未找到关联订阅")
			}
		}
		created, err := s.commerceTickets(tx, actor, "", c.Subject, c.Text, "create")
		if err != nil {
			return nil, err
		}
		c.ID = created.(map[string]string)["id"]
	}
	var owner, state string
	err := tx.QueryRow("SELECT account,state FROM commerce_tickets WHERE id=?", c.ID).Scan(&owner, &state)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !admin && actor != owner {
		return nil, problem(404, "未找到工单")
	}
	if err != nil {
		return nil, err
	}
	m, n, err := ticketInfo(tx, c.ID)
	if err != nil {
		return nil, err
	}
	// Older releases left the previous score on an already reopened ticket.
	if !ticketFinished(state) {
		m.archiveRating()
	}
	key := "ticket/v1/" + c.ID
	version := ticketVersion(c.ID, m, state, n)
	if c.Action == "open" {
		replies, err := commerceRows(tx, "SELECT actor,body,at FROM commerce_replies WHERE ticket=? ORDER BY seq", c.ID)
		if err != nil {
			return nil, err
		}
		out := map[string]any{"id": c.ID, "account": owner, "version": version, "messages": replies, "state": state, "rating": m.Rating, "comment": m.Comment, "history": m.History, "rated_at": m.RatedAt}
		policy.describe(out, admin)
		out["category"], out["priority"] = m.Category, m.Priority
		if m.Resource != "" {
			out["resource"], err = authorizedTicketRef(tx, owner, m.Resource, m.Diagnosis, false)
			if err != nil {
				return nil, err
			}
		}
		if policy.Enabled {
			files := []ticketFile{}
			for _, f := range m.fileIndex(admin) {
				if f.visible(*policy, admin) {
					files = append(files, f)
				}
			}
			out["files"] = files
		}
		seen := &m.SeenUser
		if admin {
			seen = &m.SeenAdmin
			m.attachmentUsage(out)
			out["notes"] = m.Notes
			out["assignee"] = m.Assignee
		}
		if *seen == n {
			return out, nil
		}
		*seen = n
		return out, persist.Save(tx, key, m)
	}
	if c.Action == "download" {
		return ticketDownload(tx, c, policy, m, actor)
	}
	if c.Action != "create" && c.Version != version {
		return nil, problem(409, "工单已更新，请重新打开后操作")
	}
	if c.Action == "delete" {
		return ticketDelete(tx, c, policy, owner, state, m)
	}
	publicChanged := c.Action == "assign" && (c.Category != m.Category || c.Priority != m.Priority)
	if c.Action == "create" || c.Action == "assign" {
		if !slices.Contains([]string{"general", "billing", "service", "account"}, c.Category) || !slices.Contains([]string{"low", "normal", "high"}, c.Priority) {
			return nil, problem(422, "请检查分类和优先级")
		}
		m.Category, m.Priority = c.Category, c.Priority
	}
	switch c.Action {
	case "create", "reply", "close":
		if c.Action == "create" {
			m.Plan, m.Resource, m.Diagnosis = c.Plan, c.Resource, c.Diagnosis
		} else {
			if state == "closed" || state == "resolved" && c.Action == "reply" {
				return nil, problem(409, "工单已结束，请先重开")
			}
			if _, err = s.commerceTickets(tx, actor, c.ID, "", c.Text, c.Action); err != nil {
				return nil, err
			}
			if c.Action == "reply" {
				n++
			}
		}
		if admin {
			m.SeenAdmin = n
		} else {
			m.SeenUser = n
		}
		if len(c.Files) > 0 {
			if err := ticketAttach(tx, c, policy, &m, owner, n); err != nil {
				return nil, err
			}
		}
	case "reopen", "start", "resolve":
		next := "open"
		if c.Action == "reopen" {
			if !ticketFinished(state) || n >= 100 || m.Rating != 0 && len(m.History) >= 100 {
				return nil, problem(409, "仅可重开消息和历史评价均未满 100 条的已解决或已关闭工单")
			}
			m.archiveRating()
		} else {
			if ticketFinished(state) || c.Action == "start" && state == "processing" {
				return nil, problem(409, "当前工单阶段不支持此操作")
			}
			next = "processing"
			if c.Action == "resolve" {
				next = "resolved"
			}
		}
		if _, err = tx.Exec("UPDATE commerce_tickets SET state=?,updated=? WHERE id=?", next, time.Now().Unix(), c.ID); err != nil {
			return nil, err
		}
		if admin {
			m.SeenAdmin = n
		} else {
			m.SeenUser = n
		}
	case "assign":
		staff, err := ticketStaff(tx)
		if err != nil {
			return nil, err
		}
		if c.Assignee != "" && !slices.Contains(staff, c.Assignee) {
			return nil, problem(422, "请选择可用负责人")
		}
		m.Assignee = c.Assignee
	case "note":
		if !commerceText(c.Text, 1000) || len(m.Notes) >= 32 {
			return nil, problem(422, "每张工单最多 32 条备注，每条 1–1000 字")
		}
		m.Notes = append(m.Notes, ticketNote{c.Text, time.Now().Unix()})
		if len(c.Files) > 0 {
			if err := ticketAttach(tx, c, policy, &m, owner, n); err != nil {
				return nil, err
			}
		}
	case "rate":
		if admin || !ticketFinished(state) || m.Rating != 0 || c.Rating < 1 || c.Rating > 5 {
			return nil, problem(409, "仅工单本人可在每轮解决或关闭后评价一次，分值为 1–5")
		}
		if c.Comment != "" && !commerceText(c.Comment, 500) {
			return nil, problem(422, "评价文字最多 500 字，不能只含空白")
		}
		m.Rating, m.Comment, m.RatedAt = c.Rating, strings.TrimSpace(c.Comment), time.Now().Unix()
	default:
		return nil, problem(400, "不支持的工单操作")
	}
	m.Revision = identity.Random()
	if publicChanged || c.Action == "reopen" || c.Action == "start" || c.Action == "resolve" || c.Action == "close" {
		if admin {
			m.SeenUser = min(m.SeenUser, max(0, n-1))
			m.UserEvent = n
		} else {
			m.SeenAdmin = min(m.SeenAdmin, max(0, n-1))
		}
		if c.Action != "close" {
			action := "update"
			if !publicChanged {
				action = c.Action
			}
			if e := s.ticketPublicEvent(tx, actor, owner, c.ID, action, m.Revision); e != nil {
				return nil, e
			}
		}
	}
	if err := persist.Save(tx, key, m); err != nil {
		return nil, err
	}
	return map[string]string{"id": c.ID}, audit(tx, actor, "ticket_"+c.Action, c.ID)
}
