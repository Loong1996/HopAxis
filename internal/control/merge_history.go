package control

import (
	"database/sql"
	"encoding/json"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Preserve ownership for daily rankings and historical group views without
// replaying batches or attaching imported counters to an active listener.
// A removed rule has no customer entitlement unless an independently
// verified active service proves that ownership.
func (p *mergePlan) remapLogicalLink(src logicalLink, service spec.Service, node, id string) (logicalLink, error) {
	out := logicalLink{Service: id, Node: node, Spans: []scopeChange{{}}}
	if service.ID != "" {
		out.Owner, out.Label = service.Owner, service.Name
	}
	if len(src.Spans) == 0 {
		return out, nil
	}
	out.Spans = slices.Clone(src.Spans)
	for i, span := range out.Spans {
		if span.Day != "" {
			if _, e := time.Parse(time.DateOnly, span.Day); e != nil {
				return out, problem(422, "历史入口的日期不合法")
			}
		}
		if i > 0 {
			last := out.Spans[i-1]
			if span.Day == "" || span.Day < last.Day || span.Day == last.Day && (span.RX < last.RX || span.TX < last.TX) {
				return out, problem(422, "历史入口的范围或计数不连续")
			}
		}
		s := span.Scope
		out.Spans[i].Scope = routeScope{Template: p.name("template", s.Template), Entry: p.name("entry", s.Entry), Exit: p.name("exit", s.Exit), Mapping: p.name("mapping", s.Mapping)}
	}
	return out, nil
}

func (p *mergePlan) usage() error {
	source, target := map[string]logicalLink{}, map[string]logicalLink{}
	if err := tgLoad(p.src.db, logicalLinksKey, &source); err != nil {
		return err
	}
	if err := tgLoad(p.tx, logicalLinksKey, &target); err != nil {
		return err
	}
	if target == nil {
		return problem(409, "目标入口历史关联无效")
	}
	services := map[string]spec.Service{}
	for _, item := range p.next.Catalog.Services {
		services[item.ID] = item
	}
	linked := false
	err := p.readSource("SELECT day,node,role,service,listener,rx,tx,incomplete FROM usage ORDER BY day,node,role,service,listener", func(rows *sql.Rows) error {
		var day, node, role, service, listener string
		var rx, tx int64
		var incomplete bool
		if e := rows.Scan(&day, &node, &role, &service, &listener, &rx, &tx, &incomplete); e != nil {
			return e
		}
		if _, e := time.Parse(time.DateOnly, day); e != nil || rx < 0 || tx < 0 || node == "" || len(service) > 80 || len(listener) > 256 || !slices.Contains([]string{"entry", "host", "transit"}, role) {
			return problem(422, "来源流量计量的日期、计数或角色有误")
		}
		if p.skipped["service/"+service] {
			p.note("usage", "", "", "omit", "")
			return nil
		}
		key := paymentFingerprint([]string{day, node, role, service, listener})
		old, exists, e := p.find("usage", key)
		if e != nil {
			return e
		}
		if exists && (rx < old.RX || tx < old.TX || old.Gap && !incomplete) {
			p.conflict("usage", key, "", "同一日期和监听历史计数减少，请确认保留较高的目标累计值", "keep")
			return nil
		}
		if exists && rx == old.RX && tx == old.TX && incomplete == old.Gap {
			p.note("usage", "", "", "reuse", "")
			return nil
		}
		dr, dt := rx-old.RX, tx-old.TX
		customer := p.name("service", service)
		nodeID := p.name("node", node)
		// Historical counters can predate per-listener IDs. An empty listener
		// is a real bucket, and still needs a source-specific target name.
		lid := "mi-" + p.stable("listener", paymentFingerprint([]string{node, role, service, listener}))[:24]
		if exists && old.Target != "" {
			lid = old.Target
		}
		if role == "host" {
			// A reused host's production quota is independent of the old
			// controller's view, even if both tracked the same network card.
			nodeID = "mh-" + p.stable("history-host", node)[:25]
			if _, ok := getNode(p.next.Catalog, nodeID); ok {
				return problem(409, "历史主机别名已被目标节点占用")
			}
			if !p.fixed["history-host/"+node] {
				p.fixed["history-host/"+node] = true
				p.note("history-host", node, nodeID, "hold", "仅留存主机计量，不计入目标主机的限额调度")
			}
		}
		if role == "entry" && service != "" && !p.fixed["history-link/"+lid] {
			p.fixed["history-link/"+lid] = true
			original, known := source[listener]
			if known && (original.Service != service || original.Node != node) {
				return problem(409, "历史入口所属节点或规则不符")
			}
			link, e := p.remapLogicalLink(original, services[customer], nodeID, customer)
			if e != nil {
				return e
			}
			if prior, ok := target[lid]; ok {
				if prior.Node != link.Node || prior.Owner != link.Owner || prior.Service != link.Service ||
					len(prior.Spans) > len(link.Spans) || !slices.Equal(prior.Spans, link.Spans[:len(prior.Spans)]) {
					return problem(409, "历史入口映射已变化，无法安全合并")
				}
			}
			target[lid] = link
			linked = true
			p.trace([]any{lid, link})
		}
		p.mark("usage", key, mergeMarker{Target: lid, Digest: key, RX: rx, TX: tx, Gap: incomplete})
		p.amounts.up.Add(&p.amounts.up, big.NewInt(dr))
		p.amounts.down.Add(&p.amounts.down, big.NewInt(dt))
		p.note("usage", "", "", "new", "")
		p.stage(func() error {
			_, e := p.tx.Exec("INSERT INTO usage VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(day,node,role,service,listener) DO UPDATE SET rx=rx+excluded.rx,tx=tx+excluded.tx,incomplete=max(incomplete,excluded.incomplete)", day, nodeID, role, customer, lid, dr, dt, incomplete)
			return e
		})
		return nil
	})
	if err == nil && linked {
		p.save(logicalLinksKey, target)
	}
	return err
}
func (p *mergePlan) schedules() error {
	if e := p.readSource("SELECT service,entry,kind,minutes FROM observe_schedule ORDER BY service,entry,kind", func(rows *sql.Rows) error {
		var service, entry, kind string
		var minutes int64
		if e := rows.Scan(&service, &entry, &kind, &minutes); e != nil {
			return e
		}
		if p.skipped["service/"+service] {
			p.note("schedule", "", "", "omit", "")
			return nil
		}
		key := service + "/" + entry + "/" + kind
		id := p.name("schedule", key)
		row := map[string]any{"id": id, "service": p.name("service", service), "entry": p.name("node", entry), "kind": kind, "minutes": minutes, "enabled": false}
		if add, e := p.once("schedule", key, id, row, true); e != nil {
			return e
		} else if add {
			p.hold("schedule", key, row)
		}
		return nil
	}); e != nil {
		return e
	}
	var schedule opsSchedule
	if e := tgLoad(p.src.db, opsScheduleKey, &schedule); e != nil {
		return e
	}
	if schedule.Version > 0 || schedule.Enabled {
		row := map[string]any{"hour": schedule.Hour, "minute": schedule.Minute, "zone": schedule.Zone, "enabled": false}
		if add, e := p.once("schedule", "daily", "daily", row, true); e != nil {
			return e
		} else if add {
			p.hold("schedule", "daily", row)
		}
	}
	metered, e := meteredLoad(p.src.db)
	if e != nil {
		return e
	}
	for _, g := range metered {
		if g == nil {
			return problem(422, "按量套餐记录缺失")
		}
		owner, e := p.owner(g.Account)
		if e != nil {
			return e
		}
		if owner == "" {
			p.note("metered", "", "", "omit", "")
			continue
		}
		id := p.stable("metered", g.ID)
		row := map[string]any{"id": id, "account": owner, "name": g.Name, "service": p.name("service", g.Service), "start": g.Start, "end": g.End, "due": g.Due, "rate": g.Rate, "enabled": false}
		if add, e := p.once("metered", g.ID, id, row, true); e != nil {
			return e
		} else if add {
			p.hold("metered", g.ID, row)
		}
	}
	if p.report.Counts["schedule"].Held != 0 || p.report.Counts["metered"].Held != 0 {
		p.risk("按量方案和周期计划仅导入停用的复核副本，未复制通知地址或计费任务。请逐项确认后在新面板重新启用。")
	}
	return nil
}
func (p *mergePlan) history() error {
	if p.src.db == nil {
		return nil
	}
	if e := p.usage(); e != nil {
		return e
	}
	if e := p.schedules(); e != nil {
		return e
	}
	if e := p.readSource("SELECT revision,summary FROM versions ORDER BY revision", func(rows *sql.Rows) error {
		var rev int64
		var raw []byte
		if e := rows.Scan(&rev, &raw); e != nil {
			return e
		}
		var h spec.History
		if json.Unmarshal(raw, &h) != nil || h.Revision != rev {
			return problem(422, "历史配置版本与摘要不一致")
		}
		key := strconv.FormatInt(rev, 10)
		row := map[string]any{"revision": rev, "at": h.CreatedAt, "changes": len(h.Changes), "source": p.src.origin.Namespace}
		if add, e := p.once("plan-history", key, key, row, true); e != nil {
			return e
		} else if add {
			p.hold("plan-history", key, row)
		}
		return nil
	}); e != nil {
		return e
	}
	return p.readSource("SELECT seq,at,actor,action,object FROM events ORDER BY seq", func(rows *sql.Rows) error {
		var n int64
		var at, actor, action, object string
		if e := rows.Scan(&n, &at, &actor, &action, &object); e != nil {
			return e
		}
		key := strconv.FormatInt(n, 10)
		hash := paymentFingerprint([]any{at, actor, action, object})
		if _, e := time.Parse(time.RFC3339Nano, at); e != nil {
			return problem(422, "来源审计时间无效")
		}
		add, e := p.once("audit", key, p.stable("audit", key), hash, false)
		if e != nil || !add {
			return e
		}
		source := "import:" + p.src.origin.Namespace[:12] + "/" + p.stable("actor", actor)[:12]
		if !filterToken.MatchString(action) {
			action = "historical_event"
		}
		p.stage(func() error {
			_, e := p.tx.Exec("INSERT INTO events(at,actor,action,object) VALUES(?,?,?,?)", at, source, "import_"+action, key+"/"+hash)
			return e
		})
		return nil
	})
}
