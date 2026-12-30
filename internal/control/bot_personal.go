package control

import (
	"database/sql"
	"fmt"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const privatePage = 5

func chatSources(rec selfRecord, cur snapshot) []selfSource {
	rows := []selfSource{}
	if manual := rec.source(""); manual.usable(cur.Catalog) {
		rows = append(rows, manual)
	}
	for _, v := range rec.Sources {
		if v.usable(cur.Catalog) {
			rows = append(rows, v)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	return rows
}
func ruleHandle(uid, id string) string { return selfHandle(uid, "dm-rule", id)[:12] }
func chatOwned(cur snapshot, uid string, rec selfRecord, ref string) (spec.Service, error) {
	var match spec.Service
	for _, v := range cur.Catalog.Services {
		if rec.owns(uid, v) && ruleHandle(uid, v.ID) == ref {
			if match.ID != "" {
				return spec.Service{}, problem(409, "规则编号不唯一")
			}
			match = v
		}
	}
	if match.ID == "" {
		return match, problem(403, "规则不存在或不属于当前账户")
	}
	return match, nil
}
func chatList(tx *sql.Tx, uid string, rec selfRecord, cur snapshot, op string, page int, writes bool) (botReply, error) {
	var rows []string
	var buttons []botButton
	start := (page - 1) * privatePage
	if op == "grants" {
		for _, source := range chatSources(rec, cur) {
			g := source.Grant
			ref := source.handle(uid)
			rows = append(rows, fmt.Sprintf("授权 %s · %s · %d–%d", ref, botText(source.Label, 28), g.First, g.Last))
			for _, t := range g.Templates {
				via := selfTemplateByID(cur.Catalog, t.ID)
				rows = append(rows, fmt.Sprintf("模板 %s %s · %s", selfHandle(uid, "t", t.ID), botText(t.Label, 30), strings.Join(g.protocols(via), "/")))
			}
			for _, d := range g.Destinations {
				rows = append(rows, "固定 #"+selfHandle(uid, "d", d.ID)+" "+botText(d.Label, 30))
			}
			if g.mode() != "fixed" {
				rows = append(rows, "可自填目标，按该授权核对端口及范围。")
			}
		}
	} else {
		for _, v := range cur.Catalog.Services {
			if !rec.owns(uid, v) {
				continue
			}
			ref := ruleHandle(uid, v.ID)
			state := "已配置"
			if v.Disabled {
				state = "已停用"
			}
			if v.Self != nil && v.Self.Managed {
				state += " · 只读"
			} else if writes && len(rows) >= start && len(rows) < start+privatePage {
				verb, label := "stop", "停用 "
				if v.Disabled {
					verb, label = "start", "启用 "
				}
				buttons = append(buttons, botButton{label + strconv.Itoa(v.Port), "hx " + verb + " " + ref})
			}
			rows = append(rows, fmt.Sprintf("%s · %s · 端口 %d · %s", ref, botText(v.Name, 30), v.Port, state))
		}
	}
	if start >= len(rows) {
		return message("本页没有可用内容。", botButton{"菜单", "hx help"}), nil
	}
	buttons = append(buttons, botPages("hx "+op, page, start+privatePage < len(rows))...)
	return message(strings.Join(rows[start:min(len(rows), start+privatePage)], "\n"), buttons...), nil
}
func parsePort(value string) (int, error) {
	n, e := strconv.Atoi(value)
	if e != nil || n <= 0 || n > 65535 || strconv.Itoa(n) != value {
		return 0, problem(422, "请输入有效端口")
	}
	return n, nil
}

// Only supported, typed fields reach the self-service executor. Short rule
// references resolve again in the acting account, never in a global catalog.
func chatRuleCommand(uid string, rec selfRecord, cur snapshot, op string, args []string, key string) (selfCommand, error) {
	cmd := selfCommand{Account: uid, Action: op, Key: key, Revision: cur.Revision, Version: rec.Version}
	bad := problem(422, "请核对操作所需参数")
	if op != "create" {
		if len(args) == 0 {
			return cmd, bad
		}
		v, e := chatOwned(cur, uid, rec, args[0])
		if e != nil {
			return cmd, e
		}
		if v.Self != nil && v.Self.Managed {
			return cmd, problem(403, "规则只读")
		}
		cmd.ID = v.ID
		args = args[1:]
	}
	if op != "create" && op != "update" && op != "copy" {
		if len(args) != 0 || !slices.Contains([]string{"start", "stop", "restart", "delete"}, op) {
			return cmd, bad
		}
		return cmd, nil
	}
	if len(args) < 6 || len(args) > 7 {
		return cmd, bad
	}
	cmd.Name, cmd.Source, cmd.Template = args[0], args[1], args[2]
	if args[3] == "auto" {
		cmd.Auto = true
	} else {
		port, e := parsePort(args[3])
		if e != nil {
			return cmd, e
		}
		cmd.Port = port
	}
	if dst, ok := strings.CutPrefix(args[4], "#"); ok {
		cmd.DestinationMode = "fixed"
		cmd.Destination = dst
	} else {
		h, p, e := net.SplitHostPort(args[4])
		if e != nil {
			return cmd, bad
		}
		n, e := parsePort(p)
		if e != nil {
			return cmd, e
		}
		cmd.DestinationMode, cmd.TargetHost, cmd.TargetPort = "custom", h, n
	}
	cmd.Protocol = args[5]
	if len(args) == 7 {
		cmd.Proxy = args[6]
	}
	return cmd, nil
}
func ruleReview(cmd selfCommand, v any, remote bool) string {
	label := map[string]string{"create": "新建", "update": "修改", "copy": "复制", "start": "启用", "stop": "停用", "restart": "重启", "delete": "删除"}[cmd.Action]
	info, _ := v.(map[string]any)
	port, _ := info["port"].(int)
	text := label + "自助规则"
	if cmd.ID != "" {
		text += " " + ruleHandle(cmd.Account, cmd.ID)
	}
	if port > 0 {
		text += " · 入口端口 " + strconv.Itoa(port)
	}
	if cmd.Name != "" {
		text += " · " + botText(cmd.Name, 36) + " · " + cmd.Protocol
		if cmd.Destination != "" {
			text += " · 固定 #" + cmd.Destination
		} else {
			address := net.JoinHostPort(cmd.TargetHost, strconv.Itoa(cmd.TargetPort))
			if remote {
				address = "目标指纹 " + identity.Hash(address)[:10] + " · 端口 " + strconv.Itoa(cmd.TargetPort)
			}
			text += " · " + address
		}
		proxy := cmd.Proxy
		if proxy == "" {
			proxy = "inherit"
		}
		text += " · PROXY " + proxy
	}
	if cmd.Action != "create" && cmd.Action != "copy" {
		text += "。现有连接可能中断。"
	}
	return text
}
func (s *Server) chatPersonal(tx *sql.Tx, a chatActor, p botPolicy, op string, args []string) (botReply, error) {
	v := p.channel(a.Channel)
	writes := v.Writes && s.botLimits(a.Channel).Writes
	x := chatPending{Kind: op, Key: identity.Random()}
	uid := a.Account
	switch op {
	case "unlink":
		if len(args) == 0 {
			return pendingChat(tx, a, x, "确认解绑本渠道，旧凭据和通知将失效。")
		}
	case "mobile":
		if len(args) == 1 && v.Login && s.botLimits(a.Channel).Login && loginChatEnabled(tx, a) {
			f, ok := s.portalAuth.lookup("mobile/"+identity.Hash(args[0]), false)
			if ok && f.Channel == a.Channel && f.Version == p.Version && !f.Ready {
				x.Proof = identity.Hash(args[0])
				return pendingChat(tx, a, x, "确认本人正在 "+s.botPortal()+" 发起的手机登录？配对码末尾 "+args[0][len(args[0])-6:]+"。不要确认他人提供的命令。")
			}
		}
		return message("请从登录页重新申请配对码并核对授权。"), nil
	case "login":
		if len(args) == 0 && v.Login && s.botPortal() != "" && loginChatEnabled(tx, a) {
			return pendingChat(tx, a, x, "为本人签发一次性网页登录链接。请勿分享。")
		}
		return message("登录需在相应渠道启用后，重新从门户确认绑定。"), nil
	case "redeem":
		if !writes || len(args) != 1 {
			return message("兑换需独立写入权限和一个兑换码。"), nil
		}
		if !s.portalAuth.allow("redeem-submit/"+uid, 30, time.Minute) {
			return botReply{}, problem(429, "请稍候")
		}
		rv, e := previewVoucher(tx, uid, args[0])
		if e != nil {
			return message("兑换码无效、已使用或不适用于当前账户。"), nil
		}
		x.Proof = memberHash(rv)
		x.Secret, e = identity.SealMaterial(s.auth.Root.Key, chatKey(a)+"/"+x.Key, args[0])
		if e != nil {
			return botReply{}, e
		}
		label := fmt.Sprintf("兑换余额 %d 分", rv.Amount)
		if rv.Kind == "subscription" {
			label = fmt.Sprintf("兑换套餐 %s，%d 天。", botText(rv.Plan, 48), rv.Days)
		}
		return pendingChat(tx, a, x, label)
	}
	cur, e := current(tx)
	if e != nil {
		return botReply{}, e
	}
	rec, e := selfLoad(tx, uid)
	if e != nil {
		return botReply{}, e
	}
	switch op {
	case "usage":
		if len(args) != 0 {
			return message("用量只可查询本人。"), nil
		}
		counts, e := readSelfUsage(tx, rec, time.Now().UTC())
		if e != nil {
			return botReply{}, e
		}
		var total selfUsage
		for _, rule := range cur.Catalog.Services {
			if rec.owns(uid, rule) {
				u := counts.Visible[rule.ID]
				total = total.add(u.RX, u.TX, u.Incomplete)
			}
		}
		subscriptions, e := tgSummary(tx, uid, "/usage", time.Now().Unix())
		if e != nil {
			return botReply{}, e
		}
		gap := ""
		if total.Incomplete {
			gap = "（含缺口）"
		}
		return message(fmt.Sprintf("我的自助规则展示用量%s，入口上传 %d B，下载 %d B。\n%s", gap, total.RX, total.TX, subscriptions)), nil
	case "grants", "rules":
		n, e := botPage(args)
		if e != nil {
			return botReply{}, e
		}
		return chatList(tx, uid, rec, cur, op, n, writes)
	case "start", "stop", "restart", "copy", "update", "create", "delete":
		if !writes {
			return message("此通道只读，不能修改规则。"), nil
		}
		x.Kind = "rule"
		x.Rule, e = chatRuleCommand(uid, rec, cur, op, args, x.Key)
		if e != nil {
			return botReply{}, e
		}
		review, e := s.selfExternal(tx, uid, x.Rule, false)
		if e != nil {
			return botReply{}, e
		}
		x.Proof = memberHash(review)
		return pendingChat(tx, a, x, ruleReview(x.Rule, review, true))
	default:
		return botMenu(false, v), nil
	}
}
func loginChatEnabled(tx *sql.Tx, a chatActor) bool {
	if a.Channel == "telegram" {
		var link tgLink
		return tgLoad(tx, tgAccountKey+a.Account, &link) == nil && link.Chat == a.Subject && link.Generation == a.Generation && link.Login
	}
	links, e := discordLinks(tx, time.Now().Unix())
	return e == nil && links[a.Account].User == a.Subject && links[a.Account].Generation == a.Generation && links[a.Account].Login
}
