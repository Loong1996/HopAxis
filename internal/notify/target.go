// Package notify sends operator-configured notifications. No credentials are logged.
package notify

import (
	"context"
	"errors"
	"net"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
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
func (t Target) Send(ctx context.Context, msg string) error { return t.Deliver(ctx, "", msg) }

type Delivery struct {
	Target           Target
	Subject, Message string
}
