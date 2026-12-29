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
	"github.com/Loong1996/HopAxis/v2/internal/planner"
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
	cur, err := current(tx)
	if err != nil {
		return err
	}
	rec, err := selfLoad(tx, cmd.Account)
	if err != nil {
		return err
	}
	d, err := active(tx)
	if err != nil {
		return err
	}
	if d.Job.ID != "" || cmd.Revision != cur.Revision || cmd.Version != rec.Version {
		return denied
	}
	catalog, id, err := cmd.catalog(cur, rec, false)
	if err != nil {
		return err
	}
	actor := "selfservice:portal:" + cmd.Account
	if err = authorizeRemoval(tx, actor, cur.Catalog, catalog); err != nil {
		return err
	}
	catalog, err = planner.ResolveCatalog(catalog)
	if err != nil {
		return err
	}
	plan, err := planner.Build(catalog, cur.Plan)
	if err != nil {
		return err
	}
	if err = authorizeRemoval(tx, actor, cur.Catalog, catalog); err != nil {
		return err
	}
	if err = selfCheckRoutes(cur.Plan, plan, rec, id); err != nil {
		return err
	}
	nodes, err := required(tx, cur.Plan, plan)
	if err != nil {
		return err
	}
	if len(nodes) == 0 || p.Expires <= time.Now().Unix() {
		return denied
	}
	job := spec.Job{ID: identity.Random(), Actor: actor, Changes: plan.Changes, Nodes: nodes, Status: "pending", CreatedAt: time.Now().UTC()}
	row, err := tx.Exec("INSERT INTO jobs(id,body) VALUES(?,?)", job.ID, "{}")
	if err != nil {
		return err
	}
	if job.Revision, err = row.LastInsertId(); err != nil {
		return err
	}
	d = deployment{Job: job, Previous: cur, Next: snapshot{Revision: job.Revision, Catalog: catalog, Plan: plan}}
	if err = audit(tx, actor, "telegram_selfservice_"+cmd.Action, cmd.Account+"/"+id+"/"+job.ID); err != nil {
		return err
	}
	if err = d.advance(tx); err != nil {
		return err
	}
	rec.Version++
	rec.Job = job.ID
	if err = persist.Save(tx, "selfservice/"+cmd.Account, rec); err != nil {
		return err
	}
	return tx.Commit()
}
