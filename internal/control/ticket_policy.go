package control

import (
	"database/sql"
	"fmt"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// Enabled and Bytes retain their original JSON keys. Existing controllers
// keep their original quota until an administrator explicitly changes it.
type ticketPolicy struct {
	Enabled bool
	Bytes   int
	Limits  *ticketLimits
	Version string
}

type ticketLimits struct {
	Count   int  `json:"count"`
	Ticket  int  `json:"ticket_mib"`
	Account int  `json:"account_mib"`
	Site    int  `json:"site_mib"`
	Notes   bool `json:"notes"`
}

func (p ticketPolicy) limits() ticketLimits {
	if p.Limits == nil {
		return ticketLimits{Count: 6, Ticket: 8, Account: 16, Site: 32}
	}
	return *p.Limits
}
func (p ticketPolicy) version() string {
	if p.Version == "" {
		return "initial"
	}
	return p.Version
}
func (p ticketPolicy) describe(out map[string]any, admin bool) {
	l := p.limits()
	out["attachments"] = p.Enabled
	if admin {
		out["limits"] = l
		out["limits_version"] = p.version()
		out["site_bytes"] = p.Bytes
	} else {
		out["limits"] = map[string]int{"count": l.Count, "ticket_mib": l.Ticket}
	}
}

func (p *ticketPolicy) configure(tx *sql.Tx, c ticketCommand) (any, error) {
	if c.Enabled == nil {
		return nil, problem(422, "请选择是否开启附件")
	}
	// Old clients can only toggle the master switch. Never overwrite quotas
	// or accounting with values supplied by a client.
	if (c.Limits != nil || c.Version != "") && c.Version != p.version() {
		return nil, problem(409, "附件设置已更新，请刷新后重试")
	}
	if l := c.Limits; l != nil {
		if l.Count < 1 || l.Count > 20 || l.Ticket < 1 || l.Ticket > 20 || l.Account < l.Ticket || l.Account > 64 || l.Site < l.Account || l.Site > 128 {
			return nil, problem(422, "每张工单限 1–20 件、1–20 MiB，账户上限 64 MiB，控制器上限 128 MiB，容量须逐级不减")
		}
		p.Limits = l
	}
	p.Enabled = *c.Enabled
	p.Version = identity.Random()
	if err := persist.Save(tx, "ticket-files/v1", p); err != nil {
		return nil, err
	}
	l := p.limits()
	return p.Enabled, audit(tx, "admin", "ticket_attachments", fmt.Sprintf("enabled=%t notes=%t count=%d MiB=%d/%d/%d", p.Enabled, l.Notes, l.Count, l.Ticket, l.Account, l.Site))
}
