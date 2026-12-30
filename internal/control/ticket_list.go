package control

import (
	"database/sql"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

// Filter before pagination, including legacy tickets that have no metadata.
// Keep attachment bodies and internal notes out of the query result.
const ticketListSQL = `SELECT t.id,t.account,t.subject,t.state,t.updated,a.email
FROM commerce_tickets t JOIN commerce_accounts a ON a.id=t.account LEFT JOIN kv ON k='ticket/v1/' || t.id
WHERE t.updated<? AND (?='' OR t.account=?)
AND (?='' OR lower(t.subject) LIKE lower(?) ESCAPE '!' OR lower(t.id) LIKE lower(?) ESCAPE '!' OR lower(a.email) LIKE lower(?) ESCAPE '!')
AND (?='' OR t.state=?)
AND (?='' OR COALESCE(json_extract(CAST(v AS TEXT),'$.Category'),'general')=?)
AND (?='' OR COALESCE(json_extract(CAST(v AS TEXT),'$.Priority'),'normal')=?)
AND (?='' OR COALESCE(json_extract(CAST(v AS TEXT),'$.Assignee'),'')=?)
AND (?=0 OR ((t.state<>? OR (t.state='open' AND json_extract(CAST(v AS TEXT),'$.UserEvent')=(SELECT count(*) FROM commerce_replies WHERE ticket=t.id))) AND (SELECT count(*) FROM commerce_replies WHERE ticket=t.id)>COALESCE(CASE WHEN ?=1 THEN json_extract(CAST(v AS TEXT),'$.SeenAdmin') ELSE json_extract(CAST(v AS TEXT),'$.SeenUser') END,0)))
ORDER BY t.updated DESC,t.id DESC LIMIT ? OFFSET ?`

func ticketVersion(id string, m ticketMeta, state string, n int) string {
	return identity.Hash(fmt.Sprintf("%s/%s/%s/%d", id, m.Revision, state, n))
}

func ticketList(tx *sql.Tx, actor string, policy ticketPolicy, params url.Values) (any, error) {
	admin := actor == "admin"
	owner, ownState := actor, "open"
	if admin {
		owner, ownState = "", "answered"
	}
	before := int64(1<<63 - 1)
	if v := params.Get("before"); v != "" {
		if !admin {
			return nil, problem(403, "仅主管理员可按更新时间筛选")
		}
		var err error
		before, err = strconv.ParseInt(v, 10, 64)
		if err != nil || before <= 0 {
			return nil, problem(422, "请检查更新时间上限")
		}
	}
	q := strings.TrimSpace(params.Get("q"))
	state, category, priority, assignee := params.Get("state"), params.Get("category"), params.Get("priority"), params.Get("assignee")
	if !admin && assignee != "" {
		return nil, problem(403, "仅管理员可筛选负责人")
	}
	page, limit := 1, 20
	if params.Has("page") {
		page, _ = strconv.Atoi(params.Get("page"))
	}
	if params.Has("limit") {
		limit, _ = strconv.Atoi(params.Get("limit"))
	}
	if page < 1 || page > 1000000 || limit < 1 || limit > 50 || (q != "" && !commerceText(q, 100)) || len(category)+len(priority)+len(state)+len(assignee) > 256 {
		return nil, problem(422, "请检查工单筛选条件、页码或每页数量")
	}
	unread := state == "unread"
	if unread {
		state = ""
	}
	pattern := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(q) + "%"
	assigned := assignee
	if assigned == "-" {
		assigned = ""
	}
	rows, err := commerceRows(tx, ticketListSQL, before, owner, owner, q, pattern, pattern, pattern, state, state, category, category, priority, priority, assignee, assigned, unread, ownState, admin, limit+1, (page-1)*limit)
	if err != nil {
		return nil, err
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	result := map[string]any{"resource_refs": true, "items": rows, "page": page, "limit": limit, "has_more": more}
	policy.describe(result, admin)
	if admin {
		names, err := ticketStaff(tx)
		if err != nil {
			return nil, err
		}
		result["staff"] = names
		snippets, err := ticketSnippets(tx)
		if err != nil {
			return nil, err
		}
		result["snippets"], result["snippets_version"] = snippets.Items, snippets.Version
	} else {
		result["account"] = actor
	}
	for _, row := range rows {
		id, state := row["id"].(string), row["state"].(string)
		m, n, err := ticketInfo(tx, id)
		if err != nil {
			return nil, err
		}
		if !ticketFinished(state) {
			m.archiveRating()
		}
		row["version"] = ticketVersion(id, m, state, n)
		row["category"], row["priority"], row["plan"], row["rating"] = m.Category, m.Priority, m.Plan, m.Rating
		seen := m.SeenUser
		if admin {
			m.attachmentUsage(row)
			row["assignee"] = m.Assignee
			seen = m.SeenAdmin
		} else {
			delete(row, "email")
		}
		row["unread"] = seen < n && (state != ownState || state == "open" && m.UserEvent == n)
	}
	return result, nil
}
