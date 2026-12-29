package control

import (
	"context"
	"database/sql"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const assistantBotFailure = "未生成草稿。请在控制台核对普通线路、变更内容和运行状态。"

// Only authenticated, explicitly opted-in admin DMs reach this entry point.
// In particular, never relay planner diagnostics, resolved names or endpoints
// to the messaging provider. A short identifier lets the admin match a draft
// in Recent plans, but cannot be used to retrieve it or authorize a change.
func (s *Server) assistantBotDraft(ctx context.Context, source, question string) string {
	if !s.appEnabled("assistant") || ctx.Err() != nil || source != "telegram" && source != "discord" {
		return assistantBotFailure
	}
	cmd, err := assistant.ParseChange(question)
	if err != nil {
		return "未生成草稿。请用一行中文描述一条普通线路的变更，如「启用线路 #s1」。"
	}
	cur, err := current(s.db)
	if err != nil {
		return assistantBotFailure
	}
	d, err := assistantResolve(cur, cmd)
	if err != nil {
		return assistantBotFailure
	}
	d.Summary.Source = source
	if _, err = s.assistantPlan(ctx, "bot_draft", "", "", d, cur); err != nil {
		return assistantBotFailure
	}
	return "已生成草稿 " + d.Summary.ID[:8] + "，尚未执行。请在控制台「AI 运维助手 → 最近计划」恢复并预览，核对后确认提交。"
}

func saveAssistantBotDraft(tx *sql.Tx, list assistantDrafts, d assistantDraft, now time.Time) error {
	// Incoming DMs must not push an active browser review out of history.
	if len(list) >= assistantHistoryLimit {
		old := list[assistantHistoryLimit-1]
		if old.valid(now) && old.Summary.Revision == d.Summary.Revision && old.Session != "" {
			return problem(409, "请先在控制台处理待确认的计划")
		}
	}
	if err := audit(tx, "bot:"+d.Summary.Source, "assistant_draft", "plan="+d.Summary.ID+" action="+d.Summary.Action); err != nil {
		return err
	}
	return persist.Save(tx, assistantPlansKey, list.prepend(d))
}
