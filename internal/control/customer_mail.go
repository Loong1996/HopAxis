package control

import (
	"database/sql"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const customerMailKey = "customer/mail/"

type customerMailCommand struct {
	Account  string `json:"account"`
	Revision string `json:"revision"`
	Key      string `json:"key"`
	Title    string `json:"title"`
	Text     string `json:"text"`
	Confirm  bool   `json:"confirm"`
}

type customerMailReceipt struct {
	Digest string
	At     int64
	State  string
}
type customerMailHistory map[string]customerMailReceipt

// Record intent before leaving the transaction. SMTP errors may occur even
// after acceptance, so retries with an ambiguous outcome never resend mail.
func (s *Server) customerMail(r *http.Request) (any, error) {
	var in customerMailCommand
	r.Body = http.MaxBytesReader(nil, r.Body, 16<<10)
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	in.Title = strings.TrimSpace(in.Title)
	in.Text = strings.TrimSpace(strings.ReplaceAll(in.Text, "\r\n", "\n"))
	if !in.Confirm || !commerceKey.MatchString(in.Account) || !commerceKey.MatchString(in.Key) || in.Title == "" || !profileText(in.Title, 80) || in.Text == "" || utf8.RuneCountInString(in.Text) > 1700 || strings.ContainsFunc(in.Text, func(c rune) bool { return c != '\n' && c != '\t' && unicode.IsControl(c) }) {
		return nil, problem(422, "请确认收件人并填写纯文本标题（80 字内）和正文（1700 字内）")
	}
	if !s.authMailAvailable() {
		return nil, problem(409, "请先配置并启用 SMTP 通道")
	}
	if !s.portalAuth.allow("customer/mail/"+sshSession(r), 12, time.Minute) {
		return nil, problem(429, "邮件操作过于频繁")
	}
	key := customerMailKey + in.Account
	token := identity.Hash(in.Key)
	ref := in.Account + " " + token[:16]
	var recipient string
	now := time.Now().Unix()
	err := s.db.Update(func(tx *sql.Tx) error {
		v, e := reviewedCustomer(tx, in.Account)
		if e != nil {
			return e
		}
		if !identity.Matches(v.Revision, in.Revision) || !v.Enabled || !v.Verified {
			return problem(409, "客户信息已变化，或当前没有已验证的可用邮箱")
		}
		recipient, e = commerceEmail(v.Email)
		if e != nil || recipient != v.Email {
			return problem(422, "收件邮箱无效")
		}
		digest := identity.Hash(recipient + "\x00" + in.Title + "\x00" + in.Text)
		history := customerMailHistory{}
		if e = tgLoad(tx, key, &history); e != nil {
			return e
		}
		if history == nil {
			return problem(409, "邮件回执异常，请先核对审计")
		}
		for k, h := range history {
			if h.At <= now-86400 {
				delete(history, k)
				continue
			}
			if k == token || h.Digest == digest {
				return problem(409, "24 小时内已有相同请求或内容，请先核对投递审计")
			}
		}
		if len(history) >= 10 {
			return problem(429, "此客户 24 小时内邮件已达上限")
		}
		history[token] = customerMailReceipt{Digest: digest, At: now, State: "pending"}
		if e = persist.Save(tx, key, history); e != nil {
			return e
		}
		return audit(tx, "admin", "customer_mail_pending", ref+staffSource(r))
	})
	if err != nil {
		return nil, err
	}
	state := "sent"
	// The existing SMTP target owns headers, sender, TLS policy and timeouts.
	if s.sendPortalCode(r.Context(), "email", recipient, in.Title+"\n\n"+in.Text) != nil {
		state = "uncertain"
	}
	err = s.db.Update(func(tx *sql.Tx) error {
		var history customerMailHistory
		if e := persist.Load(tx, key, &history); e != nil {
			return e
		}
		h, ok := history[token]
		if !ok || h.State != "pending" {
			return problem(409, "投递回执已变化，请核对审计")
		}
		h.State = state
		history[token] = h
		if e := persist.Save(tx, key, history); e != nil {
			return e
		}
		return audit(tx, "admin", "customer_mail_"+state, ref)
	})
	if err != nil {
		return nil, problem(500, "无法保存投递结果，请先核对 SMTP 回执，切勿重复发送")
	}
	if state != "sent" {
		return nil, problem(502, "SMTP 投递结果不确定，请核对通道日志，切勿重复发送")
	}
	return map[string]string{"state": state, "receipt": token[:16]}, nil
}
