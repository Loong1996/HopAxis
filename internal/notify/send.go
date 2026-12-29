// Package notify sends operator-configured notifications. No credentials are logged.
package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Target struct {
	Kind      string `json:"kind"`
	Server    string `json:"server"`
	User      string `json:"user"`
	Recipient string `json:"recipient"`
	Secret    string `json:"secret"`
}

var bot = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]{12,120}$`)

func (t Target) Validate() error {
	if len(t.Secret) > 2048 || strings.ContainsAny(t.Server+t.User+t.Recipient+t.Secret, "\n\r\x00") {
		return errors.New("通知配置格式错误")
	}
	switch t.Kind {
	case "telegram":
		if t.Recipient == "" || !bot.MatchString(t.Secret) {
			return errors.New("请填写 Telegram Bot Token 和会话 ID")
		}
	case "discord", "webhook":
		u, e := url.Parse(t.Secret)
		if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			return errors.New("请使用 HTTPS Webhook URL")
		}
		if t.Kind == "discord" && (u.Hostname() != "discord.com" || !strings.HasPrefix(u.Path, "/api/webhooks/")) {
			return errors.New("Discord Webhook 地址无效")
		}
	case "smtp":
		if _, _, e := net.SplitHostPort(t.Server); e != nil {
			return errors.New("SMTP 服务器应含端口")
		}
		for _, x := range []string{t.User, t.Recipient} {
			a, e := mail.ParseAddress(x)
			if e != nil || a.Address != x {
				return errors.New("发信和收信地址须为有效邮箱")
			}
		}
		if t.Secret == "" {
			return errors.New("请填写 SMTP 授权码")
		}
	default:
		return errors.New("请选择通知渠道")
	}
	return nil
}
func (t Target) Send(ctx context.Context, msg string) error {
	if e := t.Validate(); e != nil {
		return e
	}
	if len([]rune(msg)) > 1900 {
		msg = string([]rune(msg)[:1890]) + "…"
	}
	if t.Kind == "smtp" {
		if e := t.smtp(ctx, msg); e != nil {
			return errors.New("SMTP 投递失败，请检查 TLS、授权码与收件人")
		}
		return nil
	}
	address := t.Secret
	payload := map[string]any{"text": msg}
	if t.Kind == "telegram" {
		address = "https://api.telegram.org/bot" + t.Secret + "/sendMessage"
		payload["chat_id"] = t.Recipient
	} else if t.Kind == "discord" {
		payload = map[string]any{"content": msg, "allowed_mentions": map[string]any{"parse": []string{}}}
	}
	b, e := json.Marshal(payload)
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", address, bytes.NewReader(b))
	if e != nil {
		return errors.New("通知请求无效")
	}
	req.Header.Set("Content-Type", "application/json")
	c := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := c.Do(req)
	if e != nil {
		return errors.New("无法连接通知服务")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("通知服务返回 HTTP %d", res.StatusCode)
	}
	return nil
}
func (t Target) smtp(ctx context.Context, msg string) error {
	host, port, _ := net.SplitHostPort(t.Server)
	conn, e := (&net.Dialer{Timeout: 6 * time.Second}).DialContext(ctx, "tcp", t.Server)
	if e != nil {
		return e
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	cfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if port == "465" {
		conn = tls.Client(conn, cfg)
	}
	c, e := smtp.NewClient(conn, host)
	if e != nil {
		return e
	}
	defer c.Close()
	if port != "465" {
		if e = c.StartTLS(cfg); e != nil {
			return e
		}
	}
	if e = c.Auth(smtp.PlainAuth("", t.User, t.Secret, host)); e != nil {
		return e
	}
	if e = c.Mail(t.User); e != nil {
		return e
	}
	if e = c.Rcpt(t.Recipient); e != nil {
		return e
	}
	w, e := c.Data()
	if e != nil {
		return e
	}
	_, e = fmt.Fprintf(w, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n", t.User, t.Recipient, mime.BEncoding.Encode("UTF-8", "HopAxis 运维通知"), msg)
	if e != nil {
		return e
	}
	if e = w.Close(); e != nil {
		return e
	}
	return c.Quit()
}
