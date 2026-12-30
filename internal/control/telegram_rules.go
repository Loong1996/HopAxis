package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func tgRules(tx *sql.Tx, uid string, link tgLink, op, arg string, now int64, writes bool) (string, error) {
	if op != "/rules" && (!writes || (op != "/enable" && op != "/disable")) {
		return "", nil
	}
	cur, err := current(tx)
	if err != nil {
		return "", err
	}
	rec, err := selfLoad(tx, uid)
	if err != nil {
		return "", err
	}
	page := 1
	if op == "/rules" && arg != "" {
		page, _ = strconv.Atoi(arg)
	}
	const size = 12
	var rows []string
	var chosen spec.Service
	count := 0
	for _, v := range cur.Catalog.Services {
		if !rec.owns(uid, v) {
			continue
		}
		handle := selfHandle(uid, "telegram", v.ID)[:12]
		if op != "/rules" && handle == arg {
			if chosen.ID != "" {
				return "", nil
			}
			chosen = v
		}
		count++
		if count > (page-1)*size && count <= page*size {
			status := "已启用"
			if v.Disabled {
				status = "已停用"
			}
			rows = append(rows, fmt.Sprintf("%s · 端口 %d · %s", handle, v.Port, status))
		}
	}
	if op == "/rules" {
		if len(rows) == 0 {
			return "本页没有自助规则。", nil
		}
		if count > size*page {
			rows = append(rows, fmt.Sprintf("下一页 /rules %d", page+1))
		}
		if writes {
			rows = append(rows, "发送 /enable 编号 或 /disable 编号 发起确认。")
		}
		return strings.Join(rows, "\n"), nil
	}
	if chosen.ID == "" {
		return "", nil
	}
	if chosen.Disabled != (op == "/enable") {
		return "规则已处于该状态。", nil
	}
	cmd := selfCommand{Account: uid, ID: chosen.ID, Version: rec.Version, Revision: cur.Revision, Action: "stop"}
	label := "停用并中断连接"
	if op == "/enable" {
		cmd.Action = "start"
		label = "启用并开放入口"
	}
	if _, _, err = cmd.catalog(cur, rec, false); err != nil {
		return "自助授权不可用，请在用户中心核对。", nil
	}
	token := identity.Random()
	link.Pending = &tgConfirmation{Hash: identity.Hash(token), Generation: link.Generation, Expires: now + 60, Command: cmd}
	if err = persist.Save(tx, tgAccountKey+uid, link); err != nil {
		return "", err
	}
	return fmt.Sprintf("规则 %s · 入口端口 %d，将%s。确认请在 60 秒内发送以下命令，否则忽略。\n/confirm %s", arg, chosen.Port, label, token), nil
}

// Telegram never creates a portal session. Check the live binding and account
// inside the same writer transaction as the restricted self-service change.
func (s *Server) tgApply(ctx context.Context, chat string, p tgConfirmation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cmd := p.Command
	denied := errors.New("Telegram 规则确认已失效")
	if cmd.Action != "start" && cmd.Action != "stop" {
		return denied
	}
	policy, e := loadBotPolicy(tx)
	if e != nil || policy.Telegram.Paused || policy.Version > 0 && !policy.Telegram.Writes || !s.appEnabled("bots") {
		return denied
	}
	var link tgLink
	if err = tgLoad(tx, tgAccountKey+cmd.Account, &link); err != nil {
		return err
	}
	if link.Chat != chat || link.Generation != p.Generation || p.Expires <= time.Now().Unix() {
		return denied
	}
	enabled, err := tgEnabled(tx, cmd.Account)
	if err != nil || !enabled {
		return denied
	}
	if _, err = s.selfExternal(tx, cmd.Account, cmd, true); err != nil {
		return err
	}
	if p.Expires <= time.Now().Unix() {
		return denied
	}
	rec, err := selfLoad(tx, cmd.Account)
	if err != nil {
		return err
	}
	if err = audit(tx, "selfservice:portal:"+cmd.Account, "telegram_selfservice_"+cmd.Action, cmd.Account+"/"+cmd.ID+"/"+rec.Job); err != nil {
		return err
	}
	return tx.Commit()
}
