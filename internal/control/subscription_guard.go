package control

import (
	"reflect"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// guardSubscriptions 在普通预览（含历史回退）和应用事务内各执行一次，
// 管理员也须经过检查。购买、续费、赠送和停用由 commercePurchaseTx 独立处理。
// 以数据库的线路 ID 为准，避免误锁升级前恰好以 cs- 开头的普通线路。
//
// 如需变更共享资源，请在「订阅与订单」停用所有引用它的订阅，等节点确认
// 且订单结算后再清理禁用线路。自然到期、停售和禁用账号都不会释放绑定。
// 更换资源后应重新核对套餐，历史回退不能恢复已回收的线路。
func guardSubscriptions(db persist.DB, old, next spec.Catalog) error {
	if len(old.Services) == 0 && len(next.Services) == 0 {
		return nil
	}
	before := make(map[string]spec.Service, len(old.Services))
	for _, s := range old.Services {
		before[s.ID] = s
	}
	locks, err := subscriptionLocks(db, before, next.Services)
	if err != nil || len(locks) == 0 {
		return err
	}
	templates, destinations := map[string]bool{}, map[string]bool{}
	for _, s := range next.Services {
		locked, reserved := locks[s.ID]
		if !reserved {
			continue
		}
		prev, ok := before[s.ID]
		if !ok {
			return problem(409, "线路 "+s.ID+" 已关联订阅，不能通过普通变更或历史回退重新创建")
		}
		delete(before, s.ID)
		// 停用并结算后允许清理和调整资源。保留的记录不能手动启用，
		// 引用落地时允许 ResolveCatalog 同步更新派生的目标地址。
		stopped := !locked && prev.Disabled
		if stopped && prev.DestinationID != "" {
			prev.Target = s.Target
		}
		if !reflect.DeepEqual(prev, s) {
			return problem(409, "订阅线路 "+s.ID+" 不能手动修改，请在「订阅与订单」管理")
		}
		if !stopped {
			templates[prev.TemplateID] = true
			destinations[prev.DestinationID] = true
		}
	}
	for id, s := range before {
		if locked, reserved := locks[id]; reserved && (locked || !s.Disabled) {
			return problem(409, "订阅线路 "+id+" 不能删除，请先在「订阅与订单」停用")
		}
	}
	if len(templates) == 0 {
		return nil
	}

	// 比较实际在用的资源。旧版本已偏离套餐快照时，仍可维护无关线路，
	// 同时禁止继续改变旧订阅的绑定。共享模板和节点只检查一次。
	nodes, mappings := map[string]bool{}, map[string]bool{}
	pooled := false
	for _, t := range old.Templates {
		if !templates[t.ID] {
			continue
		}
		for _, path := range t.Paths {
			nodes[path.Entry] = true
			for _, group := range path.HopCandidates {
				for _, hop := range group {
					nodes[hop] = true
				}
			}
			for _, hop := range path.Hops {
				nodes[hop] = true
			}
			mappings[path.Mapping] = true
		}
		if t.Policy != nil {
			for _, exit := range t.Policy.Exits {
				if strings.HasPrefix(exit, "@") {
					pooled = true
					continue
				}
				nodes[exit] = true
			}
		}
	}
	if pooled {
		// Permit adding inventory without silently redirecting a live
		// subscription's reserved socket. Contract expiry can be updated.
		cur, err := current(db)
		if err != nil {
			return err
		}
		for _, r := range cur.Plan.Routes {
			if !locks[r.ServiceID] {
				continue
			}
			for _, br := range r.Exits {
				if br.Mapping != "" {
					mappings[br.Mapping] = true
				}
			}
		}
	}
	if err := checkSubscriptionResources("模板", templates, old.Templates, next.Templates,
		func(t spec.Template) (string, spec.Template) { return t.ID, t }); err != nil {
		return err
	}
	if err := checkSubscriptionResources("落地", destinations, old.Destinations, next.Destinations,
		func(d spec.Destination) (string, spec.Destination) { return d.ID, d }); err != nil {
		return err
	}
	if err := checkSubscriptionResources("商家映射", mappings, old.Mappings, next.Mappings,
		func(m spec.Mapping) (string, spec.Mapping) {
			if m.Pool != "" {
				m.ExpiresAt = 0
				m.Name = ""
				m.Location = nil
			}
			return m.ID, m
		}); err != nil {
		return err
	}
	return checkSubscriptionResources("节点", nodes, old.Nodes, next.Nodes, func(n spec.Node) (string, spec.Node) {
		// 池和排除项也可能迫使自动端口重新分配。名称、地图和监测网卡不参与转发。
		n.Name, n.Location, n.Interfaces = "", nil, nil
		return n.ID, n
	})
}

func checkSubscriptionResources[T any](kind string, used map[string]bool, old, next []T, project func(T) (string, T)) error {
	conflict := func(id string) error {
		return problem(409, kind+" "+id+" 仍被订阅线路使用，请先在「订阅与订单」停用相关订阅")
	}
	before := make(map[string]T)
	for _, item := range old {
		if id, v := project(item); id != "" && used[id] {
			before[id] = v
		}
	}
	for _, item := range next {
		if id, v := project(item); id != "" && used[id] {
			if prev, ok := before[id]; !ok || !reflect.DeepEqual(prev, v) {
				return conflict(id)
			}
			delete(before, id)
		}
	}
	for id := range before {
		return conflict(id)
	}
	return nil
}

// 自然到期保留端口供续费，只有停用结算写入 expires=0 才解除资源锁。
// 同一条查询覆盖已下发但尚未结算的订单，不受结算任务的批次上限影响。
// 续购时同一 ID 可能同时出现在两张表中，任一待结算订单都要保留锁。
func subscriptionLocks(db persist.DB, before map[string]spec.Service, next []spec.Service) (map[string]bool, error) {
	locks := map[string]bool{}
	rows, err := db.Query("SELECT service,expires FROM commerce_subscriptions UNION ALL SELECT service,1 FROM commerce_orders WHERE state IN ('pending','awaiting')")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var expires int64
		if err = rows.Scan(&id, &expires); err != nil {
			return nil, err
		}
		locks[id] = locks[id] || expires != 0
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}

	// 停用后清理并重新购买会分配新 ID。仅在普通变更引入新的 cs- ID 时，
	// 通过停用记录识别旧版本中的已回收线路，避免每次预览都扫描订单历史。
	candidates := map[string]bool{}
	for _, s := range next {
		_, exists := before[s.ID]
		_, reserved := locks[s.ID]
		if !exists && !reserved && strings.HasPrefix(s.ID, "cs-") {
			candidates[s.ID] = true
		}
	}
	if len(candidates) == 0 {
		return locks, nil
	}
	history, err := db.Query("SELECT DISTINCT service FROM commerce_orders WHERE kind='stop' AND state='completed'")
	if err != nil {
		return nil, err
	}
	defer history.Close()
	for history.Next() {
		var id string
		if err := history.Scan(&id); err != nil {
			return nil, err
		}
		if candidates[id] {
			return nil, problem(409, "订阅线路 "+id+" 已回收，不能通过普通变更或历史回退重新创建")
		}
	}
	return locks, history.Err()
}
