package control

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type chatActor struct {
	Channel, Subject, Account, Generation, Security, Session string
	Admin                                                    bool
}

func (a chatActor) label() string {
	if a.Admin {
		return "admin:" + a.Channel
	}
	return "portal:" + a.Account + ":" + a.Channel
}
func (a chatActor) binding() string { return memberHash(a) }
func (s *Server) botSubject(channel, id string) string {
	if channel == "discord" {
		return identity.Hash(s.discordAppID() + "/" + id)
	}
	return identity.Hash("telegram/" + id)
}

type botButton struct{ Label, Data string }
type botReply struct {
	Text        string
	Buttons     []botButton
	switchPanel *updateIntent
	erase       int
}

func message(text string, buttons ...botButton) botReply {
	return botReply{Text: text, Buttons: buttons}
}
func botText(input string, limit int) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune("@<>[]_*~|`", r) {
			return '·'
		}
		return r
	}, input)
	if utf8.RuneCountInString(cleaned) <= limit {
		return cleaned
	}
	return string([]rune(cleaned)[:limit]) + "…"
}
func botPage(fields []string) (int, error) {
	if len(fields) == 0 {
		return 1, nil
	}
	if len(fields) == 1 {
		if n, e := strconv.Atoi(fields[0]); e == nil && n >= 1 && n <= 5000 {
			return n, nil
		}
	}
	return 0, problem(400, "页码无效")
}
func botPages(prefix string, page int, more bool) []botButton {
	var buttons []botButton
	if page > 1 {
		buttons = append(buttons, botButton{"上一页", prefix + " " + strconv.Itoa(page-1)})
	}
	if more {
		buttons = append(buttons, botButton{"下一页", prefix + " " + strconv.Itoa(page+1)})
	}
	return buttons
}
func botMenu(admin bool, mode botChannel) botReply {
	if admin {
		text := "管理员私聊 · /ops\nusers [页码] 用户列表\nuser 账号 额度与订阅\nrenew 账号 套餐编号 赠送一期\nreset 账号 display 重置自助统计\nreset 账号 grant 授权编号 或 rule 规则编号 重置共享额度\nreceipts 更新回执"
		if mode.Updates {
			text += "\nupgrade panel 或节点编号 v2.x.y 发起升级\nrollback 节点编号 申请回退\nupdate 确认码 核准网页指定的更新"
		}
		if mode.Guide {
			text += "\nai 需求 分步助手"
		}
		return message(text, botButton{"用户列表", "ops users"}, botButton{"更新回执", "ops receipts"})
	}
	text := "我的服务 · /hx\nusage 本月用量\nrules [页码] 自助规则\ngrants [页码] 可用授权\nresult 最近变更\nunlink 解绑"
	buttons := []botButton{{"自助规则", "hx rules"}, {"可用授权", "hx grants"}, {"本人用量", "hx usage"}}
	if mode.Login {
		buttons = append(buttons, botButton{"网页登录", "hx login"})
		text += "\nlogin 签发限时网页登录链接\nmobile 配对码 确认本人手机登录"
	}
	if mode.Writes {
		text += "\nredeem 兑换码 充值或兑换套餐\nstart / stop / restart / delete 后跟规则编号\ncreate 名称 授权 模板 入口 目标 协议 [PROXY]\nupdate 或 copy 后加原规则编号，再填同一组字段。入口可填 auto，目标可填 #别名编号 或 主机:端口。"
		if mode.Guide {
			text += "\n/ai 需求 进入分步助手"
		}
	}
	return message(text, buttons...)
}
func (s *Server) botIdentity(tx *sql.Tx, channel, id string, admin bool, p botPolicy) (chatActor, error) {
	a := chatActor{Channel: channel, Subject: s.botSubject(channel, id), Admin: admin}
	v := p.channel(channel)
	denied := problem(403, "通道尚未授权，或私聊绑定已变化")
	if !s.appEnabled("bots") || !s.appEnabled("commerce") || v.Paused || !discordID(id) {
		return a, denied
	}
	if admin {
		if !v.Operations || s.botAdminID(channel) != id {
			return a, denied
		}
		a.Security = identity.Hash(string(s.auth.PasswordHash))
	} else {
		if !v.Personal {
			return a, denied
		}
		if channel == "telegram" {
			if e := tgLoad(tx, tgChatKey+a.Subject, &a.Account); e != nil {
				return a, e
			}
			var link tgLink
			if a.Account == "" || tgLoad(tx, tgAccountKey+a.Account, &link) != nil || link.Chat != a.Subject {
				return a, denied
			}
			a.Generation = link.Generation
		} else {
			links, e := discordLinks(tx, time.Now().Unix())
			if e != nil {
				return a, e
			}
			for key, l := range links {
				if l.User == a.Subject {
					if a.Account != "" {
						return a, denied
					}
					a.Account = key
					a.Generation = l.Generation
				}
			}
		}
		if a.Account == "" || a.Account == "admin" || a.Generation == "" {
			return a, denied
		}
		_, val, e := portalSecurity(tx, a.Account)
		if e != nil {
			return a, denied
		}
		a.Security = val
	}
	a.Session = memberHash([]any{a.Channel, a.Subject, p.Version, s.apps.value.Load().Revision, a.Generation, a.Security})
	return a, nil
}
func (s *Server) unlinkChat(tx *sql.Tx, a chatActor) error {
	if a.Admin || a.Account == "" {
		return problem(403, "未绑定个人账号")
	}
	if a.Channel == "telegram" {
		if e := persist.Save(tx, tgChatKey+a.Subject, ""); e != nil {
			return e
		}
		if e := persist.Save(tx, tgAccountKey+a.Account, tgLink{}); e != nil {
			return e
		}
	} else {
		links, e := discordLinks(tx, time.Now().Unix())
		if e != nil {
			return e
		}
		delete(links, a.Account)
		if e = persist.Save(tx, discordLinksKey, links); e != nil {
			return e
		}
	}
	return audit(tx, a.label(), "bot_unlink", a.Account)
}

type chatPending struct {
	Key, Kind, Token, Principal, Proof, Secret string
	Expires                                    int64
	Rule                                       selfCommand
	User, Plan                                 string
}

func chatKey(a chatActor) string { return "bots/review-v1/" + identity.Hash(a.label()) }
func pendingChat(tx *sql.Tx, a chatActor, x chatPending, summary string) (botReply, error) {
	code := identity.Random()
	x.Principal = a.binding()
	x.Expires = time.Now().Unix() + 90
	x.Token = identity.Hash(code)
	if e := persist.Save(tx, chatKey(a), x); e != nil {
		return botReply{}, e
	}
	if e := audit(tx, a.label(), "bot_preview", x.Kind+"/"+x.Key[:8]); e != nil {
		return botReply{}, e
	}
	command := "hx"
	if a.Admin {
		command = "ops"
	}
	ok := command + " ok " + code
	return message(summary+"\n90 秒内确认。也可发送 /"+ok, botButton{"确认", ok}, botButton{"取消", command + " cancel " + code}), nil
}

func botResult(tx *sql.Tx, a chatActor, body string, job, order string) (botReply, error) {
	r := chatResult{body, job, order, time.Now().Unix()}
	if e := persist.Save(tx, chatKey(a)+"/last", r); e != nil {
		return botReply{}, e
	}
	return r.show(tx, a)
}

type chatResult struct {
	Body, Job, Order string
	At               int64
}

func (r chatResult) show(tx *sql.Tx, a chatActor) (botReply, error) {
	if r.At == 0 {
		return message("尚无变更记录。"), nil
	}
	body := r.Body
	if r.Job != "" {
		j, e := read[spec.Job](tx, "SELECT body FROM jobs WHERE id=?", r.Job)
		if e != nil {
			return botReply{}, e
		}
		body += "\n节点回执 " + botState(j.Status)
	}
	if r.Order != "" {
		o, _, e := commerceLookupOrder(tx, r.Order)
		if e != nil || !a.Admin && o.Account != a.Account {
			return botReply{}, problem(409, "请在门户核对结果")
		}
		body += "\n订单 " + botState(o.State)
	}
	prefix := "hx"
	if a.Admin {
		prefix = "ops"
	}
	return message(body, botButton{"核对结果", prefix + " result"}, botButton{"菜单", prefix + " help"}), nil
}
func botState(label string) string {
	if v, ok := map[string]string{"proposed": "待网页复核", "pending": "等待确认", "awaiting": "待核对", "queued": "已排队", "failed": "失败或已补偿", "refunded": "已退回", "completed": "已完成", "succeeded": "已完成", "settled": "已结算", "rolling_back": "正在回退", "waiting": "等待确认", "expired": "已过期", "revoked": "已撤销", "paid": "已支付", "ready": "已就绪", "upgraded": "已更新", "rolled_back": "已回退", "success": "成功", "canceled": "已取消"}[label]; ok {
		return v
	}
	return "待核实"
}
func (s *Server) chatConfirm(tx *sql.Tx, a chatActor, p botPolicy, action, code string) (botReply, error) {
	var x chatPending
	key := chatKey(a)
	if e := tgLoad(tx, key, &x); e != nil {
		return botReply{}, e
	}
	expired := message("操作已处理、失效或过期。请核对结果后再发起。")
	if x.Expires <= time.Now().Unix() || x.Principal != a.binding() || !identity.Matches(x.Token, identity.Hash(code)) {
		return expired, nil
	}
	if e := persist.Save(tx, key, chatPending{}); e != nil {
		return botReply{}, e
	}
	if action == "cancel" {
		return message("已取消本次确认。"), nil
	}
	if e := audit(tx, a.label(), "bot_confirm", x.Kind+"/"+x.Key[:8]); e != nil {
		return botReply{}, e
	}
	cfg := p.channel(a.Channel)
	if a.Admin {
		switch x.Kind {
		case "renew":
			return chatRenew(tx, a, x, true)
		case "reset":
			return chatReset(tx, a, x, true)
		}
		return expired, nil
	}
	switch x.Kind {
	case "unlink":
		return message("个人账号已解绑。"), s.unlinkChat(tx, a)
	case "mobile":
		return s.approveMobile(tx, a, p, x.Proof)
	case "login":
		if !cfg.Login || !s.botLimits(a.Channel).Login || !loginChatEnabled(tx, a) {
			return expired, nil
		}
		code, e := s.commerceBotLogin(tx, a.Account, a.Channel, a.Generation)
		if e != nil {
			return botReply{}, e
		}
		link := s.botPortal() + "#one-time=" + code
		if a.Channel == "discord" {
			link = "<" + link + ">"
		}
		return message("一次性链接仅供本人使用，2 分钟内有效。仍需通过已启用的验证。请勿转发。\n" + link), nil
	}
	if !cfg.Writes || !s.botLimits(a.Channel).Writes {
		return expired, nil
	}
	switch x.Kind {
	case "redeem":
		raw, e := identity.OpenMaterial(s.auth.Root.Key, key+"/"+x.Key, x.Secret)
		if e != nil {
			return botReply{}, e
		}
		review, e := previewVoucher(tx, a.Account, raw)
		if e != nil || x.Proof != memberHash(review) {
			return expired, nil
		}
		result, err := s.commerceBotRedeem(tx, a.Account, raw, x.Key)
		if err != nil {
			return botReply{}, err
		}
		if order, ok := result.(commerceOrder); ok {
			return botResult(tx, a, "套餐兑换已受理。", "", order.ID)
		}
		return botResult(tx, a, "余额兑换成功。", "", "")
	case "rule":
		preview, e := s.selfExternal(tx, a.Account, x.Rule, false)
		if e != nil || memberHash(preview) != x.Proof {
			return message("授权、端口或规则已变化，请重新核对。"), nil
		}
		if _, e = s.selfExternal(tx, a.Account, x.Rule, true); e != nil {
			return botReply{}, e
		}
		rec, e := selfLoad(tx, a.Account)
		if e != nil {
			return botReply{}, e
		}
		return botResult(tx, a, "变更已提交。", rec.Job, "")
	}
	return expired, nil
}

type chatInput struct{ Namespace, Line string }

func (s *Server) chatCommand(tx *sql.Tx, a chatActor, p botPolicy, in chatInput) (botReply, error) {
	cfg := p.channel(a.Channel)
	if in.Namespace == "ai" || a.Admin && strings.HasPrefix(in.Line, "ai ") {
		if !cfg.Guide || !s.appEnabled("assistant") || !a.Admin && (!cfg.Writes || !s.botLimits(a.Channel).Writes) {
			return message("未授权分步助手。"), nil
		}
		out, e := chatGuided(s, tx, a, p, strings.TrimPrefix(in.Line, "ai "))
		out.erase = cfg.Recall
		return out, e
	}
	fields := strings.Fields(in.Line)
	if len(fields) == 0 || in.Line == "help" {
		return botMenu(a.Admin, cfg), nil
	}
	op, args := fields[0], fields[1:]
	if (op == "ok" || op == "cancel") && len(args) == 1 {
		return s.chatConfirm(tx, a, p, op, args[0])
	}
	if op == "result" && len(args) == 0 {
		var result chatResult
		if e := tgLoad(tx, chatKey(a)+"/last", &result); e != nil {
			return botReply{}, e
		}
		return result.show(tx, a)
	}
	if a.Admin {
		return s.chatAdmin(tx, a, op, args)
	}
	return s.chatPersonal(tx, a, p, op, args)
}

// Assistant plans have no dispatch path to the private update or sign-in commands.
func (s *Server) privateCommand(ctx context.Context, channel, id string, in chatInput) botReply {
	if !slices.Contains([]string{"hx", "ops", "ai"}, in.Namespace) || len(in.Line) > 3000 || !utf8.ValidString(in.Line) {
		return message("请先核对命令。")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return message("服务繁忙，请稍后重试。")
	}
	defer tx.Rollback()
	p, e := loadBotPolicy(tx)
	if e != nil {
		return message("无法读取授权。")
	}
	a, e := s.botIdentity(tx, channel, id, in.Namespace == "ops", p)
	if e != nil {
		return message("请核对当前私聊身份、绑定及通道授权。")
	}
	reply, e := s.chatCommand(tx, a, p, in)
	if e != nil {
		_ = tx.Rollback()
		_ = audit(s.db, a.label(), "bot_rejected", in.Namespace)
		var fail *fail
		if errors.As(e, &fail) {
			switch fail.code {
			case 429:
				return message("请求过于频繁，请稍后再试。")
			case 403:
				return message("当前身份、授权范围或只读规则不允许操作。")
			case 409:
				return message("状态或授权已变化，可能有待处理作业。请先核对结果。")
			}
		}
		return message("请求未完成。请核对命令、资源状态与权限。")
	}
	if ctx.Err() != nil || tx.Commit() != nil {
		return message("处理结果待核实。请检查回执，不要重复提交。")
	}
	if reply.switchPanel != nil && !s.submitBotUpdate(*reply.switchPanel) {
		return message("更新请求结果不明，请先检查更新中心。")
	}
	return reply
}

func botSubject(channel, id string) string { return (*Server)(nil).botSubject(channel, id) }
