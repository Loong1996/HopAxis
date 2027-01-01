package control

import (
	"database/sql"
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
)

// A binding belongs to this purchase, including future ports. Publish changed
// bindings only after deployment succeeds, using the grant job's rollback path.
func selfIXFronts(tx *sql.Tx, cmd selfCommand, cur snapshot, rec selfRecord, admin bool) (any, error) {
	src := rec.sourceHandle(cmd.Account, cmd.Source)
	x := src.Grant.IX
	if src.Kind != "subscription" || x == nil || !src.usable(cur.Catalog) {
		return nil, problem(403, "请使用本人有效的纯 IX 订阅")
	}
	if !cmd.Preview && !commerceKey.MatchString(cmd.Key) {
		return nil, problem(400, "缺少请求标识")
	}
	if len(cmd.Fronts) == 0 || len(cmd.Fronts) > x.MaxIPs {
		return nil, problem(422, "至少绑定一个前置 IP，且不能超过套餐上限")
	}
	fronts := slices.Clone(cmd.Fronts)
	for i, v := range fronts {
		ip, e := netip.ParseAddr(v)
		if e != nil {
			return nil, problem(422, "前置白名单只接受单个 IP")
		}
		fronts[i] = ip.String()
	}
	slices.Sort(fronts)
	for _, o := range src.Grant.Templates {
		if _, e := planner.IXAllow(selfTemplateByID(cur.Catalog, o.ID), fronts); e != nil {
			return nil, problem(422, e.Error())
		}
	}
	now := time.Now().Unix()
	if slices.Equal(src.Fronts, fronts) {
		return nil, problem(409, "前置 IP 没有变化")
	}
	if src.FrontAt > 0 && now < src.FrontAt+int64(x.ChangeSeconds) {
		return nil, problem(429, "尚未到允许换绑的时间")
	}
	actor := "selfservice:portal:" + cmd.Account
	if admin {
		actor = "selfservice:admin:" + cmd.Account
	}
	c := cur.Catalog
	c.Services = slices.Clone(c.Services)
	count := 0
	for i, v := range c.Services {
		if !rec.owns(cmd.Account, v) || selfSourceID(v) != src.ID {
			continue
		}
		rule := selfCloneRule(v)
		rule.IX, rule.Fronts = true, fronts
		c.Services[i].Self = rule
		count++
	}
	if count > 0 {
		rec.Pending = &selfGrantTransition{Source: src.ID, Fronts: fronts, FrontAt: now}
		return selfDeploy(tx, actor, cmd, cur, rec, c, "", admin)
	}
	if cmd.Preview {
		return map[string]any{"status": "preview", "count": 0}, nil
	}
	src.Fronts, src.FrontAt = fronts, now
	src.Version++
	rec.Sources[src.ID] = src
	rec.Version++
	if err := persist.Save(tx, "selfservice/"+cmd.Account, rec); err != nil {
		return nil, err
	}
	if err := audit(tx, actor, "selfservice_ix_fronts", cmd.Account+"/"+src.ID); err != nil {
		return nil, err
	}
	return map[string]string{"status": "succeeded"}, persist.Save(tx, selfReceiptKey(cmd, admin), selfReceipt{Digest: selfServiceRequestHash(cmd), Response: []byte(`{"status":"succeeded"}`)})
}
