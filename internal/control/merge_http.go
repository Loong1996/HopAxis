package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const mergeHistoryKey = "merge/v1/history"

var mergeSlots = make(chan struct{}, 1)

type mergeReceipt struct {
	Session, Request string
	Report           MergeReport
}
type mergeBatchInfo struct {
	ID       string `json:"id"`
	At       int64  `json:"at"`
	Source   string `json:"source"`
	Status   string `json:"status"`
	Revision int64  `json:"revision"`
	Backup   string `json:"backup"`
}

func mergeReceiptKey(id string) string { return "merge/v1/receipt/" + id }
func mergeMapKey(id string, page int) string {
	return "merge/v1/mapping/" + id + "/" + strconv.Itoa(page)
}
func mergeReplayKey(token string) string { return "merge/v1/replay/" + identity.Hash(token) }

func mergeRequestParts(ctx context.Context, s *Server, r *http.Request) (MergeRequest, *mergeSource, error) {
	var input MergeRequest
	parts, e := r.MultipartReader()
	if e != nil {
		return input, nil, problem(415, "请上传来源清单和备份文件")
	}
	first, e := parts.NextPart()
	if e != nil || first.FormName() != "manifest" {
		return input, nil, problem(400, "请先提交来源清单")
	}
	limited := &io.LimitedReader{R: first, N: maxMergeManifest + 1}
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	if e = decoder.Decode(&input); e != nil || decoder.Decode(new(any)) != io.EOF || limited.N <= 0 {
		return input, nil, problem(400, "来源清单有未知字段、格式错误或超过 1 MiB")
	}
	second, e := parts.NextPart()
	if e != nil || second.FormName() != "source" {
		return input, nil, problem(400, "缺少来源文件")
	}
	src, e := s.openMergeSource(ctx, second, input)
	input.Passphrase = ""
	if e != nil {
		return input, nil, e
	}
	if _, e = parts.NextPart(); e != io.EOF {
		src.close()
		return input, nil, problem(422, "一次只允许一份来源文件")
	}
	return input, src, nil
}
func (s *Server) mergeAuthorize(r *http.Request) (string, error) {
	if r.TLS == nil || r.Header.Get("Authorization") != "" || supportMode(r) != nil || r.Header.Get(supportHeader) != "" {
		return "", problem(403, "仅允许安全连接上的主管理员会话执行合并")
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return "", problem(403, "需要同源请求")
	}
	if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, "https://"+r.Host) {
		return "", problem(403, "需要同源请求")
	}
	p, ok := s.authenticate(r)
	if !ok {
		return "", problem(401, "管理员会话已失效")
	}
	if p.scope != "admin" || p.staff != nil {
		return "", problem(403, "只有主管理员可执行合并")
	}
	cookie, e := r.Cookie(cookieName)
	if e != nil {
		return "", problem(401, "缺少管理员会话")
	}
	return identity.Hash(cookie.Value), nil
}

func (s *Server) mergeReview(ctx context.Context, src *mergeSource, request MergeRequest, session string, commit bool) (MergeReport, error) {
	var out MergeReport
	if request.MappingPage < 0 || commit && (request.MappingPage > 1 || !mergeDigest.MatchString(request.Confirm) || !commerceKey.MatchString(request.Preview)) || !commit && (request.Confirm != "" || request.Preview != "") {
		return out, problem(400, "请按同一来源和裁决完成预览，再确认预览摘要")
	}
	request.Passphrase = ""
	requestHash := paymentFingerprint([]any{request, src.origin.SHA256})
	s.mu.Lock()
	defer s.mu.Unlock()
	if !time.Now().Before(s.sessions[session]) {
		return out, problem(401, "管理员会话已失效")
	}
	proofKey := "merge/" + identity.Hash(request.Preview)
	if commit {
		var previous string
		if e := persist.Load(s.db, mergeReplayKey(request.Preview), &previous); e == nil {
			var receipt mergeReceipt
			if e = persist.Load(s.db, mergeReceiptKey(previous), &receipt); e != nil {
				return out, e
			}
			if receipt.Session != identity.Hash("merge-session/"+session) || receipt.Request != requestHash {
				return out, problem(409, "原确认请求已用于其他合并")
			}
			return receipt.Report, nil
		} else if !errors.Is(e, sql.ErrNoRows) {
			return out, e
		}
		proof, ok := s.portalAuth.lookup(proofKey, false)
		if !ok || proof.Browser != session || proof.Purpose != "merge" || proof.Digest != request.Confirm || proof.Binding != src.origin.SHA256 {
			return out, problem(409, "预览已失效、来源改变或当前会话无权确认")
		}
	}
	err := s.withMergeBackup(ctx, func(tx *sql.Tx, backup MergeBackup) error {
		plan, e := s.buildMerge(ctx, tx, src, request, backup, commit)
		if e != nil {
			return e
		}
		out = plan.report
		if !time.Now().Before(s.sessions[session]) {
			return problem(401, "管理员会话已失效")
		}
		if !commit {
			// Additional mapping pages show the same digest without minting
			// extra approvals or extending the original approval window.
			if out.Status == "blocked" || out.MappingPage > 1 {
				return nil
			}
			out.Preview = identity.Random() + identity.Random()
			out.Expires = time.Now().Add(15 * time.Minute).Unix()
			return s.portalAuth.issue("merge/"+identity.Hash(out.Preview), portalProof{Purpose: "merge", Browser: session, Digest: out.Digest, Binding: out.Origin.SHA256, Expires: out.Expires})
		}
		proof, ok := s.portalAuth.lookup(proofKey, false)
		if !ok || proof.Digest != out.Digest || out.Status == "blocked" || !identity.Matches(out.Digest, request.Confirm) {
			return problem(409, "目标记录、来源或冲突裁决已变化，请重新预览")
		}
		plan.report.ID = identity.Random()
		if e = plan.execute(); e != nil {
			return e
		}
		if !time.Now().Before(s.sessions[session]) {
			return problem(401, "管理员会话已失效，已撤销本次写入")
		}
		out = plan.report
		page := 2
		for rows := range slices.Chunk(plan.extraMappings, mergeMappingPageSize) {
			if e = persist.Save(tx, mergeMapKey(out.ID, page), rows); e != nil {
				return e
			}
			page++
		}
		receipt := mergeReceipt{Session: identity.Hash("merge-session/" + session), Request: requestHash, Report: out}
		if e = persist.Save(tx, mergeReceiptKey(out.ID), receipt); e != nil {
			return e
		}
		if e = persist.Save(tx, mergeReplayKey(request.Preview), out.ID); e != nil {
			return e
		}
		var history []mergeBatchInfo
		if e = ticketLoad(tx, mergeHistoryKey, &history); e != nil {
			return e
		}
		item := mergeBatchInfo{ID: out.ID, At: time.Now().Unix(), Source: out.Origin.Namespace, Status: out.Status, Revision: out.Next, Backup: out.Backup.Name}
		history = append([]mergeBatchInfo{item}, history[:min(len(history), 63)]...)
		return persist.Save(tx, mergeHistoryKey, history)
	})
	if err == nil && commit {
		s.portalAuth.lookup(proofKey, true)
	}
	return out, err
}

func (s *Server) handleMerge(w http.ResponseWriter, r *http.Request, commit bool) {
	session, e := s.mergeAuthorize(r)
	if e != nil {
		write(w, nil, e)
		return
	}
	if commit {
		if err := s.requireRecent(r); err != nil {
			write(w, nil, err)
			return
		}
	}
	if !s.portalAuth.allow("merge-upload/"+session, 30, time.Minute) {
		write(w, nil, problem(429, "合并核对过于频繁，请稍后再试"))
		return
	}
	select {
	case mergeSlots <- struct{}{}:
		defer func() { <-mergeSlots }()
	default:
		write(w, nil, problem(409, "另一份合并正在检查，请稍后重试"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxMergeUpload+maxMergeManifest+(64<<10))
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(6 * time.Minute))
	_ = controller.SetWriteDeadline(time.Now().Add(11 * time.Minute))
	req, source, e := mergeRequestParts(ctx, s, r)
	if e != nil {
		var expected *fail
		if !errors.As(e, &expected) {
			e = problem(422, "备份读取或来源校验失败，请检查文件和本机私有存储")
		}
		write(w, nil, e)
		return
	}
	defer source.close()
	result, e := s.mergeReview(ctx, source, req, session, commit)
	if e != nil {
		var expected *fail
		if !errors.As(e, &expected) {
			e = problem(409, "合并预检或事务写入失败，未完成的事务不会提交。请核对目标备份和历史回执")
		}
	}
	write(w, result, e)
}
func (s *Server) mergeHistory(r *http.Request) (any, error) {
	if _, e := s.mergeAuthorize(r); e != nil {
		return nil, e
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		var history []mergeBatchInfo
		if e := tgLoad(s.db, mergeHistoryKey, &history); e != nil {
			return nil, e
		}
		return map[string]any{"batches": history, "target": s.fingerprint, "external": s.db.External()}, nil
	}
	if !commerceKey.MatchString(id) {
		return nil, problem(400, "无效的合并批次")
	}
	var prior mergeReceipt
	if e := persist.Load(s.db, mergeReceiptKey(id), &prior); e != nil {
		return nil, e
	}
	kind, source := r.URL.Query().Get("kind"), r.URL.Query().Get("source")
	if kind == "" {
		if raw := r.URL.Query().Get("page"); raw != "" {
			n, e := strconv.Atoi(raw)
			if e != nil || n < 1 || n > max(1, (prior.Report.Mapped+mergeMappingPageSize-1)/mergeMappingPageSize) {
				return nil, problem(422, "无效的映射页码")
			}
			if n > 1 {
				var rows []MergeMapping
				if e = persist.Load(s.db, mergeMapKey(id, n), &rows); e != nil {
					return nil, e
				}
				prior.Report.Mapping = rows
				prior.Report.MappingPage = n
				prior.Report.More = max(0, prior.Report.Mapped-n*mergeMappingPageSize)
			}
		}
		return prior.Report, nil
	}
	if !slices.Contains([]string{"schedule", "tunnel", "metered", "reserved", "renewal", "payment", "order", "grant"}, kind) || source == "" || len(source) > 180 {
		return nil, problem(422, "请选择有效的待复核资源")
	}
	base := "merge/v1/" + prior.Report.Origin.Namespace + "/"
	var out json.RawMessage
	if e := persist.Load(s.db, base+"held/"+kind+"/"+identity.Hash(base+kind+"/"+source), &out); e != nil {
		return nil, e
	}
	return out, nil
}
func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /merge", s.mergeHistory)
		m.HandleFunc("POST /api/v2/merge/preview", func(w http.ResponseWriter, r *http.Request) { s.handleMerge(w, r, false) })
		m.HandleFunc("POST /api/v2/merge/apply", func(w http.ResponseWriter, r *http.Request) { s.handleMerge(w, r, true) })
	}})
}
