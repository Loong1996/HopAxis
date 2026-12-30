package control

import (
	"database/sql"
	"fmt"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Only called from the authenticated admin branch after checking the exact
// ticket version. Never expand a filter into a server-side deletion.
func ticketDelete(tx *sql.Tx, c ticketCommand, p *ticketPolicy, owner, state string, m ticketMeta) (any, error) {
	if c.Confirm != "永久删除" || len(c.Tickets) > 0 {
		return nil, problem(422, "请核对所选工单并输入“永久删除”")
	}
	if state != "closed" {
		return nil, problem(409, "只能永久删除已关闭工单")
	}
	released := 0
	for _, f := range m.fileIndex(true) {
		if f.ID == "" || f.Size < 1 || f.Size > ticketFileLimit {
			return nil, problem(409, "附件记录异常，请先核对归档")
		}
		r, err := tx.Exec("DELETE FROM kv WHERE k=?", "ticket-file/v1/"+c.ID+"/"+f.ID)
		if err != nil {
			return nil, err
		}
		if n, err := r.RowsAffected(); err != nil || n != 1 {
			return nil, problem(409, "附件缺失或重复，请先核对归档")
		}
		released += f.Size
	}
	if released > 0 {
		quota := "ticket-bytes/v1/" + owner
		var used int
		if err := ticketLoad(tx, quota, &used); err != nil {
			return nil, err
		}
		if used < released || p.Bytes < released {
			return nil, problem(409, "附件容量记录异常，请先核对归档")
		}
		if err := persist.Save(tx, quota, used-released); err != nil {
			return nil, err
		}
		p.Bytes -= released
		if err := persist.Save(tx, "ticket-files/v1", p); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec("DELETE FROM kv WHERE k=?", "ticket/v1/"+c.ID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec("DELETE FROM commerce_replies WHERE ticket=?", c.ID); err != nil {
		return nil, err
	}
	r, err := tx.Exec("DELETE FROM commerce_tickets WHERE id=? AND state='closed'", c.ID)
	if err != nil {
		return nil, err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return nil, problem(409, "工单阶段已变化，请核对归档")
	}
	return map[string]int{"deleted": 1, "released_bytes": released}, audit(tx, "admin", "ticket_delete", fmt.Sprintf("%s files=%d bytes=%d", c.ID, len(m.Files)+len(m.InternalFiles), released))
}
