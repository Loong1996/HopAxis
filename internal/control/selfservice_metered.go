package control

import (
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// This is a sellable entitlement, not the existing administrator-assigned
// metered Service. Both paths settle using the same integer wallet ledger.
const selfMeterKey = "self-metered/v1"

type selfMeterProduct struct {
	ReserveCents int64            `json:"offline_reserve_cents,omitempty"`
	StockMode    string           `json:"stock_mode,omitempty"`
	Description  *planDescription `json:"description,omitempty"`
	Cover        []byte           `json:"cover,omitempty"`
	ID           string           `json:"id,omitempty"`
	Version      int64            `json:"version,omitempty"`
	Name         string           `json:"name"`
	Enabled      bool             `json:"enabled"`
	Public       bool             `json:"public"`
	Accounts     []string         `json:"accounts,omitempty"`
	Stock        int              `json:"stock"`
	Reserve      int              `json:"reserve,omitempty"`
	Rate         meteredRate      `json:"rate"`
	Direction    string           `json:"direction"`
	Grant        selfGrant        `json:"grant"`
}

type selfMeterRequest struct {
	ReserveCents int64             `json:"offline_reserve_cents,omitempty"`
	Product      *selfMeterProduct `json:"product,omitempty"`
	ID           string            `json:"id,omitempty"`
	Version      int64             `json:"version,omitempty"`
	Rate         *meteredRate      `json:"rate,omitempty"`
	Direction    string            `json:"direction,omitempty"`
}
type selfMeterOffer struct {
	Product selfMeterProduct
	Binding string
}
type selfMeterBook struct {
	Offers map[string]selfMeterOffer
	Seats  map[string]*selfSeat
}
type selfBillEntry struct {
	Node, Service string
}
type selfSeat struct {
	WaivedAt                                     int64 `json:",omitempty"`
	ReserveCents                                 int64 `json:",omitempty"`
	Stats                                        selfBaseline
	ID, Account, Product, Name, Direction, State string
	Start                                        string
	Rate                                         meteredRate
	HeldUntil                                    int64
	ClosedAt                                     int64
	LastRule                                     int64
	Started                                      bool
	Gap                                          bool
	Due                                          int64
	Entries                                      map[string]selfBillEntry
}

func selfBillingBook(db persist.DB) (selfMeterBook, error) {
	book := selfMeterBook{}
	err := persist.Load(db, selfMeterKey, &book)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if book.Offers == nil {
		book.Offers = map[string]selfMeterOffer{}
	}
	if book.Seats == nil {
		book.Seats = map[string]*selfSeat{}
	}
	return book, err
}
func (b selfMeterBook) stock(product string) (used, held int) {
	for _, seat := range b.Seats {
		if seat.Product != product || seat.ClosedAt != 0 {
			continue
		}
		if seat.Started {
			used++
		} else {
			held++
		}
	}
	return
}
func (p selfMeterProduct) eligible(uid string) bool {
	return p.Enabled && (p.Public || slices.Contains(p.Accounts, uid)) && !p.Grant.expired()
}
func selfMeterViews(db persist.DB, c spec.Catalog, uid string, admin bool) ([]map[string]any, map[string]any, error) {
	book, e := selfBillingBook(db)
	if e != nil {
		return nil, nil, e
	}
	store, e := loadStorefront(db)
	if e != nil {
		return nil, nil, e
	}
	occupants := book.occupants(c)
	pending, e := active(db)
	if e != nil {
		return nil, nil, e
	}
	incoming := book.occupants(pending.Next.Catalog)
	out := []map[string]any{}
	stats := map[string]any{}
	for id, item := range book.Offers {
		product := item.Product
		if !admin && (store.Closed || store.MeteredClosed || !product.eligible(uid)) {
			continue
		}
		used, held := book.stock(id)
		if product.StockMode == "rules" {
			used, held = len(occupants[id]), 0
			for user := range incoming[id] {
				if !occupants[id][user] {
					held++
				}
			}
		}
		product.Grant = selfGrantView(uid, product.Grant, admin)
		if !admin {
			product.Accounts = nil
		}
		row := map[string]any{"product": product, "used": used, "held": held,
			"available": stockRemaining(product.Stock, int64(used), int64(held)),
			"valid":     item.Binding == selfBinding(c, item.Product.Grant)}
		if product.Description != nil {
			tree, err := product.Description.render()
			if err != nil {
				return nil, nil, err
			}
			row["description"] = tree
			if !admin {
				product.Description = nil
				row["product"] = product
			}
		}
		for _, seat := range book.Seats {
			if seat.Account == uid && seat.Product == id && seat.ClosedAt == 0 {
				row["claimed"] = true
				break
			}
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b map[string]any) int {
		return strings.Compare(a["product"].(selfMeterProduct).ID, b["product"].(selfMeterProduct).ID)
	})
	arrangeStore(out, store.Metered, func(row map[string]any) string { return row["product"].(selfMeterProduct).ID })
	for id, seat := range book.Seats {
		if seat.Account != uid {
			continue
		}
		orders, e := meteredOrders(db, id)
		if e != nil {
			return nil, nil, e
		}
		var rx, tx uint64
		var paid, total int64
		days := []meteredOrder{}
		for _, order := range orders {
			displayRX, displayTX := seat.Stats.after(order.Day, order.RX, order.TX)
			rx += displayRX
			tx += displayTX
			paid += order.Paid
			total += order.Cost
			order.Ref = ""
			days = append(days, order)
		}
		slices.SortFunc(days, func(a, b meteredOrder) int { return strings.Compare(b.Day, a.Day) })
		if len(days) > 90 {
			days = days[:90]
		}
		bill := map[string]any{"name": seat.Name, "state": seat.State, "rate": seat.Rate,
			"stock_mode": book.Offers[seat.Product].Product.StockMode, "metered_closed": store.MeteredClosed,
			"direction": seat.Direction, "rx": rx, "tx": tx, "cost": total, "paid": paid, "due": seat.Due, "incomplete": seat.Gap,
			"reset_at": seat.Stats.At, "since": seat.Start, "orders": days, "held_until": seat.HeldUntil, "closed": seat.ClosedAt}
		if seat.WaivedAt != 0 {
			bill["waived_at"] = seat.WaivedAt
		}
		if e = seat.credit().view(db, bill); e != nil {
			return nil, nil, e
		}
		if e = showMeteredCarry(db, id, seat.Rate, bill); e != nil {
			return nil, nil, e
		}
		stats[selfHandle(uid, "source", id)] = bill
	}
	return out, stats, nil
}

func validateSelfOffer(tx *sql.Tx, cur snapshot, p selfMeterProduct) error {
	if p.ReserveCents < 0 || p.ReserveCents > commerceMaxCents {
		return problem(422, "按量离线预留上限无效")
	}
	if !selfName(p.Name) || p.Stock < 0 || p.Stock > 5000 || p.Reserve < 0 || p.Reserve > min(4096, p.Grant.Last-p.Grant.First+1) ||
		!p.Rate.valid() ||
		!slices.Contains([]string{"upload", "download", "total", "max", "total2"}, p.Direction) {
		return problem(422, "请核对按量产品名称、库存、保留端口、计量方向、单价和倍率")
	}
	if p.Grant.IX != nil {
		return problem(422, "纯 IX 请通过订阅套餐授权")
	}
	if e := p.Grant.validate(cur.Catalog); e != nil {
		return e
	}
	if p.Grant.DestinationMode == "" || len(p.Accounts) > 512 || p.Public && len(p.Accounts) > 0 || !p.Public && len(p.Accounts) == 0 {
		return problem(422, "请明确选择目标模式及所有启用账户或指定账户")
	}
	for i, uid := range p.Accounts {
		if slices.Contains(p.Accounts[:i], uid) {
			return problem(422, "购买账户重复")
		}
		if _, e := meteredBalance(tx, uid); e != nil {
			return problem(422, "指定账户不存在")
		}
	}
	for _, opt := range p.Grant.Templates {
		t := selfTemplateByID(cur.Catalog, opt.ID)
		if !t.Meter || t.Driver == "iptables" || t.Driver == "nftables" || t.Driver == "external" {
			return problem(422, "按量自助要求可停服且开启入口计量的模板")
		}
	}
	return nil
}

func (s *Server) selfMeterAction(tx *sql.Tx, cmd selfCommand, cur snapshot, rec selfRecord, admin bool) (any, error) {
	m := cmd.Metered
	if m == nil {
		return nil, problem(400, "请提交按量资源参数")
	}
	book, e := selfBillingBook(tx)
	if e != nil {
		return nil, e
	}
	if cmd.Action != "meter_claim" && m.ReserveCents != 0 {
		return nil, problem(422, "请在申请时确认离线预留金额")
	}
	result := map[string]any{"status": "succeeded"}
	switch cmd.Action {
	case "meter_offer":
		if !admin {
			return nil, problem(403, "无权设置按量产品")
		}
		if m.Product == nil || m.ID != "" || m.Rate != nil || m.Direction != "" {
			return nil, problem(400, "请提交完整的按量产品")
		}
		p := *m.Product
		if p.ID == "" {
			if p.Version != 0 || len(book.Offers) >= 500 {
				return nil, problem(409, "新产品版本错误或产品数量已达上限")
			}
			p.ID = identity.Random()
		} else if old, ok := book.Offers[p.ID]; !ok || old.Product.Version != p.Version {
			return nil, problem(409, "产品已更新，请刷新")
		}
		if e := book.checkStockEdit(p, cur.Catalog); e != nil {
			return nil, e
		}
		if e := prepareMeterCopy(&p); e != nil {
			return nil, e
		}
		if e := validateSelfOffer(tx, cur, p); e != nil {
			return nil, e
		}
		p.Version++
		p.Grant.Enabled = true
		book.Offers[p.ID] = selfMeterOffer{Product: p, Binding: selfBinding(cur.Catalog, p.Grant)}
		result["id"] = p.ID
	case "meter_claim":
		if admin || m.Product != nil || m.Rate == nil {
			return nil, problem(403, "须由客户本人核对按量价格后申请")
		}
		store, e := loadStorefront(tx)
		if e != nil {
			return nil, e
		}
		if store.Closed || store.MeteredClosed {
			return nil, problem(409, "商店或按量计费已关闭")
		}
		offer, ok := book.Offers[m.ID]
		p := offer.Product
		if !ok || !p.eligible(cmd.Account) {
			return nil, problem(403, "当前账户不能申请此按量资源")
		}
		if e := checkAccountProduct(tx, cmd.Account, cur.Catalog, p.Grant, true); e != nil {
			return nil, e
		}
		if e := guardSaleMethods(tx, cur.Catalog, "", &p.Grant); e != nil {
			return nil, e
		}
		if p.ReserveCents != m.ReserveCents || p.Version != m.Version || p.Rate != *m.Rate || p.Direction != m.Direction || offer.Binding != selfBinding(cur.Catalog, p.Grant) {
			return nil, problem(409, "按量价格或授权范围已更新，请刷新后重新确认")
		}
		for _, seat := range book.Seats {
			if seat.Account != cmd.Account {
				continue
			}
			if seat.Due > 0 || seat.Gap && seat.WaivedAt == 0 {
				return nil, problem(409, "按量账户仍有欠费或用量待核实")
			}
			if seat.Product == m.ID && seat.ClosedAt == 0 {
				return nil, problem(409, "此产品已开通，不会重复占用名额")
			}
		}
		wallet, e := meteredBalance(tx, cmd.Account)
		if e != nil || !wallet.enabled || wallet.available("") <= 0 {
			return nil, problem(409, "账户未启用或余额不足")
		}
		used, held := book.stock(m.ID)
		if p.StockMode != "rules" && p.Stock != 0 && used+held >= p.Stock {
			return nil, problem(409, "按量名额已满")
		}
		if len(rec.Sources) >= 512 || len(book.Seats) >= 10000 {
			return nil, problem(409, "按量授权记录已达到本机上限")
		}
		// Re-entering the same tariff reuses the day's billing identity.
		// A price change creates a fresh immutable ledger instead.
		tariff := []any{p.Rate, p.Direction}
		if p.ReserveCents > 0 {
			tariff = append(tariff, p.ReserveCents)
		}
		sid := "sm-" + identity.Hash(cmd.Account + "/" + p.ID + "/" + memberHash(tariff))[:40]
		// Keep immutable waived charges and future billable traffic separate.
		for book.Seats[sid] != nil && book.Seats[sid].WaivedAt != 0 {
			sid = "sm-" + identity.Hash(sid + "/next")[:40]
		}
		src := selfSource{ID: sid, Label: p.Name, Kind: "metered", Plan: p.ID, Grant: p.Grant, Binding: offer.Binding, Version: p.Version,
			Epoch: rec.Sources[sid].Epoch}
		if rec.Sources == nil {
			rec.Sources = map[string]selfSource{}
		}
		if p.Reserve > 0 {
			ids := []string{}
			for _, v := range p.Grant.Templates {
				ids = append(ids, v.ID)
			}
			hold, e := planner.SelfPortReservation(cur.Catalog, cur.Plan, ids, "selfservice-"+cmd.Account, sid, p.Grant.First, p.Grant.Last, p.Reserve, 0)
			if e != nil {
				return nil, problem(409, e.Error())
			}
			src.ReservedFirst, src.ReservedLast = hold.First, hold.Last
			inventory, e := loadSelfInventory(tx)
			if e != nil {
				return nil, e
			}
			inventory.Active[sid] = selfLease{Account: cmd.Account, Service: sid, Plan: m.ID, Ports: &hold}
			if e = inventory.apply(&cur); e != nil {
				return nil, e
			}
			if e = accountCatalogWithHolds(tx, cmd.Account, cur.Catalog, cur.Catalog, cur.Plan.SelfHolds, ""); e != nil {
				return nil, e
			}
			if _, e = planner.Build(cur.Catalog, cur.Plan); e != nil {
				return nil, problem(409, "按量保留段与已售资源冲突")
			}
			if !cmd.Preview {
				if e = persist.Save(tx, selfInventoryKey, inventory); e != nil {
					return nil, e
				}
			}
			result["first"], result["last"] = hold.First, hold.Last
		}
		seat := book.Seats[sid]
		if seat == nil {
			seat = &selfSeat{ID: sid, Account: cmd.Account, Name: p.Name, Product: m.ID, Direction: p.Direction, Rate: p.Rate,
				Start: time.Now().UTC().Format(time.DateOnly), Entries: map[string]selfBillEntry{}}
			book.Seats[sid] = seat
		}
		seat.ReserveCents = p.ReserveCents
		if seat.ReserveCents > 0 {
			amount, e := seat.credit().start(tx, wallet, &cur.Plan, cmd.Preview)
			if e != nil {
				return nil, e
			}
			result["held_cents"] = amount
		}
		seat.ClosedAt = 0
		seat.State = "reserved"
		seat.Started = false
		seat.HeldUntil = time.Now().Add(10 * time.Minute).Unix()
		seat.LastRule = 0
		rec.Sources[sid] = src
		result["source"] = src.handle(cmd.Account)
	case "meter_return":
		if m.Product != nil || m.Rate != nil || m.Direction != "" {
			return nil, problem(400, "退还按量名额只需要授权编号")
		}
		src := rec.sourceHandle(cmd.Account, m.ID)
		seat := book.Seats[src.ID]
		if seat == nil || seat.Account != cmd.Account || seat.ClosedAt != 0 {
			return nil, problem(404, "未找到有效按量授权")
		}
		// Entries also contains retired listeners from earlier uses of this
		// tariff. They remain billable but must not keep a fresh unused slot.
		// Conversely a paused import owns a live seat even without a listener.
		occupied := slices.ContainsFunc(cur.Catalog.Services, func(v spec.Service) bool {
			return v.Self != nil && v.Self.Source == seat.ID
		})
		if seat.Started || occupied || seat.Due > 0 || seat.Gap {
			return nil, problem(409, "请先回收全部按量规则并等待结清")
		}
		if !cmd.Preview {
			if e := selfCloseSeat(tx, seat, &rec, time.Now().Unix()); e != nil {
				return nil, e
			}
		}
	default:
		return nil, problem(400, "未知的按量操作")
	}
	if cmd.Preview {
		result["status"] = "preview"
		return result, nil
	}
	if e := persist.Save(tx, selfMeterKey, book); e != nil {
		return nil, e
	}
	rec.Version++
	if e := persist.Save(tx, "selfservice/"+cmd.Account, rec); e != nil {
		return nil, e
	}
	if e := updateSelfDeadline(tx, cmd.Account, rec, rec.Grant); e != nil {
		return nil, e
	}
	actor := "selfservice:portal:" + cmd.Account
	if admin {
		actor = "admin"
	}
	return result, audit(tx, actor, "selfservice_"+cmd.Action, cmd.Account+"/"+m.ID+"/"+memberHash(m))
}

func selfCloseSeat(tx *sql.Tx, seat *selfSeat, rec *selfRecord, at int64) error {
	if seat.ReserveCents > 0 {
		w, e := meteredBalance(tx, seat.Account)
		if e != nil {
			return e
		}
		orders, e := meteredOrders(tx, seat.ID)
		if e != nil {
			return e
		}
		if e = seat.credit().refresh(tx, w, orders, true, false); e != nil {
			return e
		}
	}
	seat.ClosedAt = at
	seat.State = "closed"
	src := rec.Sources[seat.ID]
	src.Grant.Enabled = false
	src.Suspended = true
	rec.Sources[seat.ID] = src
	book, e := loadSelfInventory(tx)
	if e != nil {
		return e
	}
	if _, ok := book.Active[seat.ID]; ok {
		delete(book.Active, seat.ID)
		if e = persist.Save(tx, selfInventoryKey, book); e != nil {
			return e
		}
	}
	return audit(tx, "system", "selfservice_meter_closed", seat.Account+"/"+seat.Product)
}

func selfMeterChanged(tx *sql.Tx, rec selfRecord, cmd selfCommand, cur snapshot, next spec.Catalog, plan spec.Plan) error {
	if len(rec.Sources) == 0 || !slices.ContainsFunc(next.Services, func(v spec.Service) bool {
		return v.Owner == "selfservice-"+cmd.Account && v.Self != nil && strings.HasPrefix(v.Self.Source, "sm-")
	}) && !slices.ContainsFunc(cur.Catalog.Services, func(v spec.Service) bool {
		return v.Owner == "selfservice-"+cmd.Account && v.Self != nil && strings.HasPrefix(v.Self.Source, "sm-")
	}) {
		return nil
	}
	book, e := selfBillingBook(tx)
	if e != nil {
		return e
	}
	store, e := loadStorefront(tx)
	if e != nil {
		return e
	}
	if e = book.checkFirstRules(tx, cur.Catalog, next, cmd.Account, rec, store.Closed); e != nil {
		return e
	}
	changed := false
	prior := map[string]spec.Service{}
	links := map[string]*selfSeat{}
	for _, v := range cur.Catalog.Services {
		if rec.owns(cmd.Account, v) && v.Self != nil {
			prior[v.ID] = v
			if seat := book.Seats[v.Self.Source]; seat != nil && !seat.Started {
				seat.Started = true
				seat.HeldUntil = 0
				changed = true
			}
		}
	}
	for _, v := range next.Services {
		if v.Owner != "selfservice-"+cmd.Account || v.Self == nil || !strings.HasPrefix(v.Self.Source, "sm-") {
			continue
		}
		seat := book.Seats[v.Self.Source]
		if seat == nil || seat.Account != cmd.Account || seat.ClosedAt != 0 {
			return problem(409, "按量授权及账户归属无效")
		}
		old := prior[v.ID]
		first := old.ID == "" || selfSourceID(old) != seat.ID
		if first || !v.Disabled && cmd.Action != "billing" && !reflect.DeepEqual(old, v) {
			if store.MeteredClosed {
				return problem(409, "按量计费已关闭")
			}
			wallet, e := meteredBalance(tx, seat.Account)
			if e != nil {
				return e
			}
			if !wallet.enabled || wallet.available(seat.ID) <= 0 || seat.Due > 0 || seat.Gap || !seat.Started && seat.HeldUntil <= time.Now().Unix() {
				return problem(409, "按量余额不足、授权已失效或用量待核实")
			}
		}
		links[v.ID] = seat
	}
	for _, l := range plan.Listeners {
		seat := links[l.ServiceID]
		if seat == nil || l.Role != "entry" {
			continue
		}
		if !l.Meter {
			return problem(409, "该模板尚未启用入口计量")
		}
		entry := selfBillEntry{Node: l.NodeID, Service: l.ServiceID}
		if old, ok := seat.Entries[l.ID]; ok {
			if old != entry {
				return problem(409, "按量入口历史归属冲突")
			}
			continue
		}
		seat.Entries[l.ID] = entry
		changed = true
	}
	if changed && !cmd.Preview {
		return persist.Save(tx, selfMeterKey, book)
	}
	return nil
}
