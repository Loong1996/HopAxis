package control

import (
	"database/sql"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

type mergeMessage struct {
	Seq                 int64
	Ticket, Actor, Body string
	At                  int64
}
type mergeTicket struct {
	ID, Owner, Subject, State string
	Updated                   int64
	Messages                  []mergeMessage
}
type mergeThreadHead struct {
	Revision, State string
	Count           int
}

func (p *mergePlan) tickets() error {
	if p.src.db == nil {
		return nil
	}
	source := []*mergeTicket{}
	tickets := map[string]*mergeTicket{}
	if e := p.readSource("SELECT id,account,subject,state,updated FROM commerce_tickets ORDER BY id", func(rows *sql.Rows) error {
		var t mergeTicket
		if e := rows.Scan(&t.ID, &t.Owner, &t.Subject, &t.State, &t.Updated); e != nil {
			return e
		}
		if t.ID == "" || !commerceText(t.Subject, 100) || t.State != "open" && t.State != "answered" && t.State != "processing" && !ticketFinished(t.State) {
			return problem(422, "来源工单主题或状态异常")
		}
		source = append(source, &t)
		tickets[t.ID] = &t
		return nil
	}); e != nil {
		return e
	}
	if e := p.readSource("SELECT seq,ticket,actor,body,at FROM commerce_replies ORDER BY seq", func(rows *sql.Rows) error {
		var m mergeMessage
		if e := rows.Scan(&m.Seq, &m.Ticket, &m.Actor, &m.Body, &m.At); e != nil {
			return e
		}
		t := tickets[m.Ticket]
		if t == nil || m.Actor != "admin" && m.Actor != t.Owner || m.Seq < 1 || !commerceText(m.Body, 4000) || len(t.Messages) >= 100 {
			return problem(422, "工单消息超过上限或发件人归属有误")
		}
		t.Messages = append(t.Messages, m)
		return nil
	}); e != nil {
		return e
	}
	var policy ticketPolicy
	if e := ticketLoad(p.tx, "ticket-files/v1", &policy); e != nil {
		return e
	}
	limits := policy.limits()
	used := map[string]int{}
	for _, t := range source {
		if len(t.Messages) == 0 {
			return problem(422, "工单缺少客户消息")
		}
		user, e := p.owner(t.Owner)
		if e != nil {
			return e
		}
		if user == "" {
			p.note("ticket", "", "", "omit", "")
			continue
		}
		name := p.name("ticket", t.ID)
		add, e := p.once("ticket", t.ID, name, []any{t.Owner, t.Subject}, false)
		if e != nil {
			return e
		}
		var meta ticketMeta
		if e = tgLoad(p.src.db, "ticket/v1/"+t.ID, &meta); e != nil {
			return e
		}
		if len(meta.Files)+len(meta.InternalFiles) > limits.Count || len(meta.History) > 100 || meta.Rating < 0 || meta.Rating > 5 || len(meta.Notes) > 32 || meta.SeenUser < 0 || meta.SeenAdmin < 0 || meta.SeenUser > len(t.Messages) || meta.SeenAdmin > len(t.Messages) {
			return problem(422, "工单附件、备注或已读游标异常")
		}
		for _, rating := range meta.History {
			if rating.Rating < 1 || rating.Rating > 5 || rating.Comment != "" && !commerceText(rating.Comment, 500) {
				return problem(422, "历史工单评价异常")
			}
		}
		if meta.Category == "" {
			meta.Category = "general"
		}
		if meta.Priority == "" {
			meta.Priority = "normal"
		}
		anchor := p.key("thread/" + name)
		var last mergeThreadHead
		if !add {
			if e = persist.Load(p.tx, anchor, &last); e != nil {
				return e
			}
			var who, state string
			if e = p.tx.QueryRow("SELECT account,state FROM commerce_tickets WHERE id=?", name).Scan(&who, &state); e != nil || who != user {
				return problem(409, "目标工单的归属已变化")
			}
			existing, n, e := ticketInfo(p.tx, name)
			if e != nil {
				return e
			}
			if !strings.EqualFold(existing.Revision, last.Revision) || state != last.State || n != last.Count {
				if len(t.Messages) != last.Count || t.State != last.State {
					p.conflict("thread", t.ID, name, "目标工单已有独立修改，请确认保留现有讨论，不向其中追加变化", "keep")
				}
				continue
			}
			if len(t.Messages) < n {
				return problem(409, "来源工单历史已缩短，不能覆盖目标消息")
			}
			meta.SeenAdmin, meta.SeenUser = existing.SeenAdmin, existing.SeenUser
		} else {
			var count int
			if e = p.tx.QueryRow("SELECT count(*) FROM commerce_tickets WHERE id=?", name).Scan(&count); e != nil {
				return e
			}
			if count > 0 {
				return problem(409, "目标工单编号已占用")
			}
			p.stage(func() error {
				_, e := p.tx.Exec("INSERT INTO commerce_tickets(id,account,subject,state,updated) VALUES(?,?,?,?,?)", name, user, t.Subject, t.State, t.Updated)
				return e
			})
		}
		for _, m := range t.Messages {
			seq := strconv.FormatInt(m.Seq, 10)
			fresh, e := p.once("reply", seq, name, m, false)
			if e != nil {
				return e
			}
			if !fresh {
				continue
			}
			actor := user
			if m.Actor == "admin" {
				actor = "admin"
			}
			p.stage(func() error {
				_, e := p.tx.Exec("INSERT INTO commerce_replies(ticket,actor,body,at) VALUES(?,?,?,?)", name, actor, m.Body, m.At)
				return e
			})
		}
		if _, ok := used[user]; !ok {
			var n int
			if e = ticketLoad(p.tx, "ticket-bytes/v1/"+user, &n); e != nil {
				return e
			}
			used[user] = n
		}
		total := 0
		ids := map[string]bool{}
		for i, attachment := range meta.fileIndex(true) {
			if ids[attachment.ID] {
				return problem(422, "工单附件编号重复")
			}
			ids[attachment.ID] = true
			public := i < len(meta.Files) && attachment.Note == 0 && attachment.Reply >= 1 && attachment.Reply <= len(t.Messages)
			internal := i >= len(meta.Files) && attachment.Reply == 0 && attachment.Note >= 1 && attachment.Note <= len(meta.Notes)
			var data []byte
			if e = persist.Load(p.src.db, "ticket-file/v1/"+t.ID+"/"+attachment.ID, &data); e != nil {
				return problem(422, "工单缺少所引用的附件")
			}
			total += len(data)
			if attachment.ID == "" || attachment.Size != len(data) || (!public && !internal) || total > limits.Ticket<<20 || !validTicketFile(ticketUpload{Name: attachment.Name, Data: data}) {
				return problem(422, "工单附件归属、大小或类型未通过安全检查")
			}
			id := p.stable("attachment", t.ID+"/"+attachment.ID)[:32]
			if public {
				meta.Files[i].ID = id
			} else {
				meta.InternalFiles[i-len(meta.Files)].ID = id
			}
			fresh, e := p.once("attachment", t.ID+"/"+attachment.ID, id, []any{attachment, identity.Hash(string(data))}, false)
			if e != nil {
				return e
			}
			if !fresh {
				continue
			}
			used[user] += len(data)
			policy.Bytes += len(data)
			if used[user] > limits.Account<<20 || policy.Bytes > limits.Site<<20 {
				return problem(409, "合并后附件将超过账号或控制器容量")
			}
			p.report.AttachmentBytes += int64(len(data))
			p.save("ticket-file/v1/"+name+"/"+id, data)
			p.save("ticket-bytes/v1/"+user, used[user])
		}
		// Do not inherit a staff assignment, diagnostic receipt or the original
		// permission token. Internal notes remain internal to the ticket tools.
		meta.Assignee = ""
		if meta.Resource != "" {
			meta.Resource = p.stable("stale-resource", meta.Resource)
		}
		meta.Diagnosis = ""
		if meta.Plan != "" {
			meta.Plan = p.name("plan", meta.Plan)
		}
		meta.Revision = p.stable("thread", paymentFingerprint([]any{t.State, t.Messages, meta.Revision}))
		if add || meta.Revision != last.Revision {
			if !add {
				p.stage(func() error {
					_, e := p.tx.Exec("UPDATE commerce_tickets SET state=?,updated=? WHERE id=?", t.State, t.Updated, name)
					return e
				})
			}
			p.save("ticket/v1/"+name, meta)
			p.save(anchor, mergeThreadHead{Revision: meta.Revision, State: t.State, Count: len(t.Messages)})
			p.mark("ticket", t.ID, mergeMarker{Target: name, Digest: paymentFingerprint([]any{t.Owner, t.Subject})})
		}
	}
	if p.report.AttachmentBytes != 0 {
		p.save("ticket-files/v1", policy)
		if !policy.Enabled {
			p.risk("目标关闭了附件，文件归属和大小仍会核对，下载功能保持关闭。")
		}
	}
	return nil
}
