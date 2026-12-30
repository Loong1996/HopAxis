package control

import (
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

type mergeAccount struct {
	From, Original, To, Email     string
	Sponsor                       sql.NullString
	OriginalCents, Created, Cents int64
	New                           bool
}
type mergeIdentityRef struct {
	Account, Provider, Subject string
}

func (p *mergePlan) people() error {
	if p.src.db == nil {
		return nil
	}
	source := []*mergeAccount{}
	if e := p.readSource("SELECT id,email,enabled,sponsor,cents,created FROM commerce_accounts ORDER BY rowid", func(rows *sql.Rows) error {
		u := &mergeAccount{}
		var enabled bool
		if e := rows.Scan(&u.From, &u.Original, &enabled, &u.Sponsor, &u.OriginalCents, &u.Created); e != nil {
			return e
		}
		email, e := commerceEmail(u.Original)
		if e != nil || u.OriginalCents < 0 || u.OriginalCents > commerceMaxCents || !commerceKey.MatchString(u.From) || p.accounts[u.From] != nil || u.Created < 0 {
			return problem(422, "来源客户编号、邮箱或余额不合法")
		}
		u.Email = email
		p.accounts[u.From] = u
		source = append(source, u)
		return nil
	}); e != nil {
		return e
	}
	targets := map[string]mergeAccount{}
	emails := map[string]string{}
	rows, e := p.tx.Query("SELECT id,email,enabled,sponsor,cents,created FROM commerce_accounts ORDER BY rowid")
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var u mergeAccount
		var enabled bool
		if e = rows.Scan(&u.To, &u.Email, &enabled, &u.Sponsor, &u.Cents, &u.Created); e != nil {
			return e
		}
		targets[u.To] = u
		emails[strings.ToLower(u.Email)] = u.To
	}
	if e = rows.Err(); e != nil {
		return e
	}
	identities := map[string][]mergeIdentityRef{}
	if e = p.readSource("SELECT provider,subject,account FROM external_links ORDER BY provider,subject", func(rows *sql.Rows) error {
		var link mergeIdentityRef
		if e := rows.Scan(&link.Provider, &link.Subject, &link.Account); e != nil {
			return e
		}
		if p.accounts[link.Account] == nil || link.Subject == "" || !commerceText(link.Provider, 64) {
			return problem(422, "来源第三方身份归属无效")
		}
		identities[link.Account] = append(identities[link.Account], link)
		return nil
	}); e != nil {
		return e
	}
	duplicated := map[string]string{}
	payments, e := p.readPayments()
	if e != nil {
		return e
	}
	for _, row := range payments {
		if _, seen, e := p.find("payment", row.ID); e != nil {
			return e
		} else if seen {
			continue
		}
		other, e := p.receiptCollision(row)
		if e != nil {
			return e
		}
		if other.ID != "" {
			duplicated[row.Account] = other.Account
		}
	}
	used := map[string]string{}
	for _, u := range source {
		from := u.From
		prior, exists, e := p.find("account", from)
		if e != nil {
			return e
		}
		targetID := p.name("account", from)
		if prior, ok, e := p.find("self-grant", from+"/"+manualSelfSource); e != nil {
			return e
		} else if ok {
			p.alias("self-grant", from+"/"+manualSelfSource, prior.Target)
		}
		matched := ""
		ambiguous := false
		for _, link := range identities[from] {
			var member string
			e := p.tx.QueryRow("SELECT account FROM external_links WHERE provider=? AND subject=?", link.Provider, link.Subject).Scan(&member)
			if e != nil && !errors.Is(e, sql.ErrNoRows) {
				return e
			}
			if member != "" && matched != "" && matched != member {
				ambiguous = true
			}
			if member != "" {
				matched = member
			}
		}
		if other := duplicated[from]; other != "" {
			options := []string{"omit"}
			if matched == other && !ambiguous || exists && prior.Target == other {
				options = append(options, "verify")
			}
			decision := p.conflict("payment-owner", from, other, "同渠道交易号已存在，需核实独立身份并逐笔核对，否则跳过来源账户及业务", options...)
			if decision.Action != "verify" {
				p.skipped[from] = true
				p.note("account", from, "", "omit", "存在重复收款")
				continue
			}
		}
		linked := false
		if exists {
			targetID = prior.Target
			if _, ok := targets[targetID]; !ok {
				return problem(409, "已映射的目标账户不存在，禁止按同名邮箱重新绑定")
			}
		} else {
			clash := emails[u.Email]
			if clash == "" {
				if _, ok := targets[from]; ok {
					clash = from
				}
			}
			if matched != "" && clash == "" {
				clash = matched
			}
			if clash != "" {
				options := []string{"separate", "omit"}
				reason := "账号编号或邮箱已被使用。请以新邮箱隔离创建，或跳过该账户及其业务"
				if matched != "" && !ambiguous {
					options = append(options, "link")
					clash = matched
					reason = "存在同一第三方身份引用。仍须线下核实所有权并明确选择目标账户，或另建隔离账户"
				}
				choice := p.conflict("account", from, clash, reason, options...)
				switch choice.Action {
				case "link":
					if matched == "" || matched != choice.Target || ambiguous {
						return problem(409, "缺少单一且已核实的外部身份匹配，不可关联到该账户")
					}
					targetID = matched
					linked = true
					p.risk("关联已有账号会合并明确获批的余额与历史记录。合并后撤销该客户旧会话，目标凭据和邀请关系不变。")
				case "omit":
					p.skipped[from] = true
					p.note("account", from, "", "omit", "已按裁决跳过该账户及归属记录")
					continue
				case "separate":
					email, e := commerceEmail(choice.Target)
					if e != nil || emails[email] != "" {
						return problem(409, "独立导入需填写未被使用的目标邮箱")
					}
					u.Email = email
				default:
					p.skipped[from] = true
					p.note("account", from, "", "omit", "等待独立身份裁决")
					continue
				}
			}
		}
		if used[targetID] != "" && used[targetID] != from {
			return problem(409, "同一批次不能将不同来源账户映射为同一目标账号")
		}
		used[targetID] = from
		u.To = targetID
		p.alias("account", from, targetID)
		u.New = !exists && !linked
		state, detail := "reuse", "目标身份保持不变"
		if u.New {
			if _, ok := targets[targetID]; ok {
				return problem(409, "来源稳定账号编号与现有记录冲突")
			}
			emails[u.Email] = targetID
			state, detail = "new", "停用新账号，重新核实邮箱及设置密码后方可登录"
		} else {
			u.Email = targets[targetID].Email
			u.Cents = targets[targetID].Cents
			if linked {
				detail = "已核对独立身份引用并批准关联，原账号凭据保留"
			}
		}
		_, fresh, e := p.claim("account", from, targetID, []any{u.Original, u.Sponsor, u.Created})
		if e != nil {
			return e
		}
		p.trace([]any{from, targetID, u.Email, u.Cents, u.OriginalCents})
		p.note("account", from, targetID, state, detail)
		if fresh && linked {
			p.stage(func() error {
				if _, e := p.tx.Exec("DELETE FROM commerce_sessions WHERE account=?", targetID); e != nil {
					return e
				}
				return bumpSecurity(p.tx, targetID)
			})
		}
		for _, ref := range identities[from] {
			// Only a non-login reference is retained. No OAuth credentials, subject
			// strings, one-time material, email-verification state or TOTP is copied.
			tag := p.stable("identity", ref.Provider+"/"+ref.Subject)
			if add, e := p.once("identity", tag, targetID, []string{targetID, ref.Provider, tag}, true); e != nil {
				return e
			} else if add {
				p.hold("identity", tag, map[string]string{"account": targetID, "provider": ref.Provider, "digest": tag})
			}
		}
	}
	// Sponsor references must point to an earlier insert in the same transaction.
	// Reconstruct the order rather than assuming a physical source row order.
	visited := map[string]bool{}
	unresolved := slices.Clone(source)
	for len(unresolved) > 0 {
		pending := []*mergeAccount{}
		for _, u := range unresolved {
			if !u.New {
				visited[u.From] = true
				continue
			}
			var sponsor any
			if u.Sponsor.Valid && !p.skipped[u.Sponsor.String] {
				origin := p.accounts[u.Sponsor.String]
				if origin == nil || origin.To == "" {
					return problem(409, "邀请人引用缺失")
				}
				if !visited[origin.From] && origin.New {
					pending = append(pending, u)
					continue
				}
				sponsor = origin.To
			}
			visited[u.From] = true
			p.stage(func() error {
				// Deliberately not a bcrypt hash. Even an accidental enable requires
				// a new credential. Old public invite codes are never reissued.
				marker := []byte("!import/" + p.stable("disabled", u.From))
				invite := "M-" + identity.Random()
				_, e := p.tx.Exec("INSERT INTO commerce_accounts(id,email,password,enabled,invite,sponsor,created) VALUES(?,?,?,0,?,?,?)", u.To, u.Email, marker, invite, sponsor, u.Created)
				return e
			})
		}
		if len(pending) == len(unresolved) {
			return problem(409, "邀请人关系存在循环")
		}
		unresolved = pending
	}
	return nil
}
func (p *mergePlan) owner(account string) (string, error) {
	if p.skipped[account] {
		return "", nil
	}
	member := p.accounts[account]
	if member == nil || member.To == "" {
		return "", problem(409, "业务记录缺少可核对的客户归属")
	}
	return member.To, nil
}
