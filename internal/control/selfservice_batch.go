package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// An import contains portal commands, never raw catalog services. A customer
// cannot introduce a credential, meter, ownership or topology field.
type selfBatch struct {
	Background bool           `json:"background,omitempty"`
	Version    int            `json:"version"`
	Rows       []selfBatchRow `json:"rows"`
	Ports      string         `json:"ports,omitempty"`
	Fill       bool           `json:"auto_fill,omitempty"`
	Ticket     string         `json:"ticket,omitempty"`
}
type selfBatchRow struct {
	Line   int             `json:"line"`
	Rule   json.RawMessage `json:"rule"`
	Groups []string        `json:"groups,omitempty"`
	Paused bool            `json:"paused,omitempty"`
}
type selfBatchResult struct {
	Input   json.RawMessage `json:"input,omitempty"`
	Line    int             `json:"line"`
	State   string          `json:"state"`
	Message string          `json:"message,omitempty"`
	ID      string          `json:"id,omitempty"`
	Port    int             `json:"port,omitempty"`
}
type selfBatchTicket struct {
	Ports         []int
	Digest, Token string
	Expires       int64
}

func selfPortList(text string) ([]int, error) {
	if text == "" {
		return nil, nil
	}
	if len(text) > 4096 {
		return nil, problem(422, "端口列表过长")
	}
	out := []int{}
	for part := range strings.SplitSeq(text, ",") {
		if strings.TrimSpace(part) == "*" && len(out) < 500 {
			out = append(out, 0)
			continue
		}
		left, right, ranged := strings.Cut(strings.TrimSpace(part), "-")
		if !ranged {
			right = left
		}
		a, e := strconv.Atoi(left)
		b, f := strconv.Atoi(right)
		if e != nil || f != nil || a < 1 || b > 65535 || a > b || strconv.Itoa(a) != left || strconv.Itoa(b) != right || len(out)+b-a+1 > 500 {
			return nil, problem(422, "请填写单值、列表或范围，每批最多 500 个端口")
		}
		for port := a; port <= b; port++ {
			out = append(out, port)
		}
	}
	return out, nil
}

func (row selfBatchRow) command(parent selfCommand) (selfCommand, error) {
	var item selfCommand
	var fields map[string]json.RawMessage
	if json.Unmarshal(row.Rule, &fields) != nil {
		return item, problem(400, "规则行必须是 JSON 对象")
	}
	for _, key := range []string{"account", "version", "revision", "managed", "grant", "key", "preview", "layout", "batch", "group", "metered"} {
		if fields[key] != nil {
			return item, problem(403, "包含不允许的授权、账户或管理字段")
		}
	}
	d := json.NewDecoder(bytes.NewReader(row.Rule))
	d.DisallowUnknownFields()
	if d.Decode(&item) != nil {
		return item, problem(400, "行类型错误或包含不可导入字段")
	}
	if item.Action == "star" || item.Action == "unstar" {
		if parent.Batch == nil || !parent.Batch.Background || item.ID == "" || len(fields) != 2 || len(row.Groups) != 0 || row.Paused {
			return item, problem(400, "收藏仅支持后台按线路操作")
		}
		item.Account = parent.Account
		return item, nil
	}
	if !slices.Contains([]string{"create", "copy", "update", "restart", "start", "stop", "delete"}, item.Action) {
		return item, problem(400, "行类型错误或包含不可导入字段")
	}
	if e := selfFields(item, fields); e != nil {
		return item, e
	}
	if (row.Paused || len(row.Groups) > 0) && item.Action != "create" && item.Action != "copy" {
		return item, problem(400, "只允许为新规则指定初始状态或分组")
	}
	item.Account = parent.Account
	item.Revision = parent.Revision
	item.Version = parent.Version
	item.Preview = true
	return item, nil
}

func (s *Server) selfBatchAction(tx *sql.Tx, r *http.Request, cmd selfCommand, cur snapshot, rec selfRecord, admin bool) (any, error) {
	b := cmd.Batch
	if b == nil || b.Version != 1 || len(b.Rows) < 1 || len(b.Rows) > 500 || !commerceKey.MatchString(cmd.Key) {
		return nil, problem(422, "批量操作须提供请求标识与版本 1 的 1 至 500 行规则")
	}
	if len(b.Rows)*(len(cur.Catalog.Services)+len(b.Rows)) > 3000000 {
		return nil, problem(422, "本批展开规模过大，请拆分后分别导入")
	}
	ports, e := selfPortList(b.Ports)
	if e != nil {
		return nil, e
	}
	scope, e := s.selfScope(tx, cur, r)
	if e != nil {
		return nil, e
	}
	actor := "selfservice:portal:" + cmd.Account
	if admin {
		actor = "selfservice:admin:" + cmd.Account
	}
	var session string
	if r == nil {
		return nil, problem(403, "批量写入需要当前会话")
	}
	if admin {
		session = sshSession(r)
	} else if c, e := r.Cookie(commerceCookie); e == nil {
		session = identity.Hash(c.Value)
	}
	if session == "" {
		return nil, problem(401, "登录已失效")
	}
	key := "selfservice-batch-ticket/" + identity.Hash(actor)
	var approval selfBatchTicket
	if !cmd.Preview {
		if persist.Load(tx, key, &approval) != nil || approval.Expires <= time.Now().Unix() || !identity.Matches(approval.Token, identity.Hash(b.Ticket)) || len(approval.Ports) != len(b.Rows) {
			return nil, problem(409, "预览过期，请重新核对")
		}
	}
	pins := make([]int, len(b.Rows))
	result := make([]selfBatchResult, len(b.Rows))
	items := make([]selfCommand, len(b.Rows))
	seen, services := map[int]bool{}, map[string]bool{}
	var fixed, auto []int
	for i, row := range b.Rows {
		if row.Line < 1 || row.Line > 1_000_000 || seen[row.Line] {
			return nil, problem(400, "原始行号必须有效且唯一")
		}
		seen[row.Line] = true
		item, e := row.command(cmd)
		res := selfBatchResult{Line: row.Line, State: "failed"}
		result[i] = res
		if e != nil {
			result[i].Message = e.Error()
			continue
		}
		if item.ID != "" && item.Action != "copy" {
			if services[item.ID] {
				result[i].Message = "同一规则只能修改一次"
				continue
			}
			services[item.ID] = true
		}
		if item.Action == "copy" && item.Source != "" {
			prior, ok := meteredService(cur.Catalog, item.ID)
			if !ok || !rec.owns(cmd.Account, prior) || rec.sourceHandle(cmd.Account, item.Source).ID != selfSourceID(prior) {
				result[i].Message = "切换授权请使用单条预览"
				continue
			}
		}
		if item.Action == "create" || item.Action == "copy" || item.Action == "update" {
			if item.Ticket != "" {
				result[i].Message = "单条预览凭据不能用于批量操作"
				continue
			}
			if item.Port == 0 && !item.Auto && !item.Random {
				switch {
				case len(ports) > 0:
					item.Port = ports[0]
					item.Random = item.Port == 0
					ports = ports[1:]
				case b.Fill:
					item.Auto = true
				default:
					result[i].Message = "未指定入口端口，且未授权自动补齐"
					continue
				}
			}
		}
		items[i] = item
		if item.Auto || item.Random {
			auto = append(auto, i)
		} else {
			fixed = append(fixed, i)
		}
	}
	rec.cleanGroups(cur.Catalog, cmd.Account)
	if rec.Owned == nil {
		rec.Owned = map[string]bool{}
	}
	var refs map[string]string
	work := cur
	accepted := 0
	for _, i := range append(fixed, auto...) {
		item := items[i]
		if err := r.Context().Err(); err != nil {
			return nil, problem(409, "请求中断，批量变更未提交")
		}
		if item.Action == "star" || item.Action == "unstar" {
			if refs == nil {
				refs, e = directoryRefs(tx, cur, cmd.Account, rec)
				if e != nil {
					return nil, e
				}
			}
			if refs[item.ID] == "" {
				result[i].Message = "请核对线路归属"
				continue
			}
			result[i].State = "ready"
			accepted++
			continue
		}
		scope.review = &selfPortReview{}
		if !cmd.Preview {
			scope.review.Port = approval.Ports[i]
			if scope.review.Port != 0 {
				item.Preview = false
			}
		}
		next, id, e := item.change(work, rec, admin, scope)
		if e != nil {
			result[i].Message = e.Error()
			continue
		}
		if reflect.DeepEqual(work.Catalog.Services, next.Services) {
			result[i].State = "skipped"
			result[i].Message = "规则没有变化"
			continue
		}
		next, e = planner.ResolveCatalog(next)
		if e != nil {
			result[i].Message = "模板或落地已变更"
			continue
		}
		if e = checkAccountCatalog(tx, cmd.Account, work.Catalog, next); e != nil {
			result[i].Message = e.Error()
			continue
		}
		plan, e := planner.Build(next, work.Plan)
		if e != nil {
			result[i].Message = "端口占用、入口映射冲突或模板不支持"
			continue
		}
		pos := slices.IndexFunc(next.Services, func(v spec.Service) bool { return v.ID == id })
		if pos >= 0 {
			v := next.Services[pos]
			check := rec
			check.Grant = rec.source(selfSourceID(v)).Grant
			if e = selfCheckRoutes(work.Plan, plan, check, id); e != nil {
				result[i].Message = e.Error()
				continue
			}
			if e = checkSelfSelection(tx, item, rec, work, v); e != nil {
				result[i].Message = e.Error()
				continue
			}
			if !v.Disabled {
				if e = checkAccountEntries(tx, cmd.Account, id, plan); e != nil {
					result[i].Message = "账户限制与模板不兼容"
					continue
				}
			}
			result[i].Port = v.Port
			if row := b.Rows[i]; row.Paused {
				selfPause(&next.Services[pos], "user", true)
				plan, e = planner.Build(next, work.Plan)
				if e != nil {
					result[i].Message = "停用状态与预留端口冲突"
					continue
				}
			}
		}
		item.Preview = true
		if e = selfMeterChanged(tx, rec, item, work, next, plan); e != nil {
			result[i].Message = e.Error()
			continue
		}
		if e = guardTargetPolicy(tx, work.Catalog, next); e != nil {
			result[i].Message = "目标被全局策略拦截"
			continue
		}
		if _, e = required(tx, work.Plan, plan); e != nil {
			result[i].Message = "入口未就绪或缺少所需能力"
			continue
		}
		if e := rec.groupsForImport(b.Rows[i].Groups, id); e != nil {
			result[i].Message = e.Error()
			continue
		}
		if item.Action == "create" || item.Action == "copy" {
			rec.Owned[id] = true
		}
		work.Catalog, work.Plan = next, plan
		pins[i] = result[i].Port
		accepted++
		result[i].State = "ready"
		if !cmd.Preview {
			result[i].ID = id
		}
	}
	// A changed conflict set is not a silent substitute for the approved one.
	// Exclude the fresh random IDs generated while validating new rows.
	for i := range result {
		if result[i].State != "ready" {
			if result[i].State == "failed" && items[i].Action != "" {
				rule, e := selfTaskRule(items[i])
				if e != nil {
					return nil, e
				}
				result[i].Input = rule
			}
			result[i].Port = 0
		}
	}
	proof := slices.Clone(result)
	for i := range proof {
		proof[i].ID = ""
	}
	review := memberHash([]any{session, cmd.Account, cmd.Revision, cmd.Version, cmd.Key, b.Version, b.Rows, b.Ports, b.Fill, b.Background, proof})
	if cmd.Preview {
		ticket := identity.Random()
		if err := persist.Save(tx, key, selfBatchTicket{Ports: pins, Digest: review, Token: identity.Hash(ticket), Expires: time.Now().Add(5 * time.Minute).Unix()}); err != nil {
			return nil, err
		}
		return map[string]any{"status": "preview", "ticket": ticket, "rows": result, "accepted": accepted}, nil
	}
	if approval.Digest != review {
		return nil, problem(409, "内容或端口已变化，请重新核对")
	}
	if b.Background {
		if admin {
			return nil, problem(403, "请使用客户本人会话提交后台任务")
		}
		if e = persist.Save(tx, key, selfBatchTicket{}); e != nil {
			return nil, e
		}
		return enqueueSelf(tx, cmd, cur, rec, scope, result, items, append(fixed, auto...))
	}
	if accepted == 0 {
		return nil, problem(409, "没有可以提交的规则")
	}
	rec.LastBatch = result
	_, e = selfDeploy(tx, actor, cmd, cur, rec, work.Catalog, "", admin)
	if e != nil {
		return nil, e
	}
	if e = persist.Save(tx, key, selfBatchTicket{}); e != nil {
		return nil, e
	}
	ret, err := selfLoad(tx, cmd.Account)
	if err != nil {
		return nil, err
	}
	job, e := read[spec.Job](tx, "SELECT body FROM jobs WHERE id=?", ret.Job)
	if e != nil {
		return nil, e
	}
	return selfBatchReply(result, job.Status), nil
}

func selfBatchReply(rows []selfBatchResult, status string) map[string]any {
	out := slices.Clone(rows)
	n := 0
	for i, row := range out {
		if row.State == "ready" {
			n++
			switch status {
			case "succeeded":
				out[i].State = "succeeded"
			case "failed":
				out[i].State = "failed"
				out[i].Message = "节点回退，该行未生效"
			default:
				out[i].State = status
			}
		}
	}
	return map[string]any{"status": status, "accepted": n, "rows": out}
}
