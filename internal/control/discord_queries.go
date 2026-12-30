package control

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode"
)

// Render only short labels. Omit markup, links, controls and mention syntax.
func discordLabel(name string) string {
	var label []rune
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '-' || r == ' ' {
			label = append(label, r)
			if len(label) == 40 {
				break
			}
		}
	}
	if clean := strings.TrimSpace(string(label)); clean != "" {
		return clean
	}
	return "套餐"
}

func discordSize(n uint64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	amount := float64(n)
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		amount /= 1024
		if amount < 1024 {
			return fmt.Sprintf("%.2f %s", amount, unit)
		}
	}
	return fmt.Sprintf("%d B", n)
}

// Reuse the portal's exact registered SQL and ownership test. Do not call
// commerceAPI here: it can reconcile deployments as part of reading state.
func discordPlans(tx *sql.Tx, account string, traffic bool, now int64) (string, error) {
	const q = `SELECT account,plan,service,expires FROM commerce_subscriptions WHERE ?='' OR account=? ORDER BY expires DESC`
	rows, err := commerceRows(tx, q, account, account)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "暂无订阅。", nil
	}
	active := map[string]bool{}
	title := "我的套餐 · 到期时间（UTC）"
	if traffic {
		title = "有效套餐 · 本月已报入口流量（UTC）"
		cur, err := current(tx)
		if err != nil {
			return "", err
		}
		for _, svc := range cur.Catalog.Services {
			if !svc.Disabled && svc.Owner == "portal-"+account {
				active[svc.ID] = true
			}
		}
	}
	lines := []string{title}
	for _, row := range rows {
		if row["account"] != account {
			continue
		}
		sid, until := row["service"].(string), row["expires"].(int64)
		if traffic && (until <= now || !active[sid]) {
			continue
		}
		if len(lines) > 8 {
			lines = append(lines, "更多订阅请查看用户中心。")
			break
		}
		plan, err := read[commercePlan](tx, "SELECT body FROM commerce_plans WHERE id=?", row["plan"])
		if err != nil {
			return "", err
		}
		name := discordLabel(plan.Name)
		if traffic {
			var up, down uint64
			err = tx.QueryRow(`SELECT IFNULL(SUM(rx),0),IFNULL(SUM(tx),0) FROM usage WHERE role='entry' AND service=? AND day>=date('now','start of month')`, sid).Scan(&up, &down)
			if err != nil {
				return "", err
			}
			lines = append(lines, fmt.Sprintf("%s · 上传 %s，下载 %s", name, discordSize(up), discordSize(down)))
		} else {
			state := "有效"
			if until <= 0 {
				lines = append(lines, name+" · 已停用")
				continue
			}
			if until <= now {
				state = "已到期"
			}
			lines = append(lines, fmt.Sprintf("%s · %s · %s", name, state, time.Unix(until, 0).UTC().Format(time.DateTime)))
		}
	}
	if len(lines) == 1 {
		return "暂无可查询流量的有效订阅。", nil
	}
	return strings.Join(lines, "\n"), nil
}

func discordTickets(tx *sql.Tx, account string) (string, error) {
	settings, err := commerceConfig(tx)
	if err != nil {
		return "", err
	}
	if !settings.Tickets {
		return "工单功能未开启。", nil
	}
	rows, err := tx.Query(`SELECT id,account,subject,state,updated FROM commerce_tickets WHERE ?='' OR account=? ORDER BY updated DESC LIMIT 100`, account, account)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	labels := map[string]string{"open": "待回复", "processing": "处理中", "answered": "已回复", "resolved": "已解决", "closed": "已关闭"}
	lines := []string{"最近工单 · 更新时间（UTC）"}
	for rows.Next() {
		var id, owner, state string
		var at int64
		if err = rows.Scan(&id, &owner, new(string), &state, &at); err != nil {
			return "", err
		}
		if owner != account || labels[state] == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("#%s · %s · %s", discordLabel(id[:min(len(id), 8)]), labels[state], time.Unix(at, 0).UTC().Format(time.DateTime)))
		if len(lines) == 9 {
			break
		}
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	if len(lines) == 1 {
		return "暂无工单。", nil
	}
	return strings.Join(lines, "\n"), nil
}
