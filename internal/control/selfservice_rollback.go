package control

import (
	"fmt"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func init() { registerRollbackCheck("selfservice", selfRollbackWarnings) }

// A legacy controller cannot interpret the per-source identity, forced stop,
// outbound header or final-dial policy. Inspect both committed services and
// entitlements without materializing a candidate plan or changing any data.
func selfRollbackWarnings(db persist.DB) ([]string, error) {
	cur, err := current(db)
	if err != nil {
		return nil, err
	}
	count := 0
	for _, v := range cur.Catalog.Services {
		if v.Self != nil {
			count++
		}
	}
	var out []string
	if count > 0 {
		out = append(out, fmt.Sprintf("请先从自助转发回收 %d 条含新版目标、只读或独立停用权限的规则", count))
	}
	rows, err := db.Query("SELECT id,email,enabled,invite,sponsor,cents,created FROM commerce_accounts ORDER BY rowid DESC")
	if err != nil {
		return nil, err
	}
	accounts := []string{}
	for rows.Next() {
		var id string
		var unused any
		if err = rows.Scan(&id, &unused, &unused, &unused, &unused, &unused, &unused); err != nil {
			rows.Close()
			return nil, err
		}
		accounts = append(accounts, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	grants, pending := 0, 0
	for _, uid := range accounts {
		rec, e := selfLoad(db, uid)
		if e != nil {
			return nil, e
		}
		g := rec.Grant
		if g.Enabled && g.extended() {
			grants++
		}
		if rec.Pending != nil {
			pending++
		}
	}
	if grants > 0 {
		out = append(out, fmt.Sprintf("请先禁用 %d 份含新版限制的手动授权", grants))
	}
	if pending > 0 {
		out = append(out, "请等待自助授权变更确认或回退完成")
	}
	book, e := loadSelfInventory(db)
	if e != nil {
		return nil, e
	}
	if len(book.Pending) > 0 {
		out = append(out, "请先完成或撤销待交付的自助权益订单与端口预占")
	}
	subscriptions := 0
	for _, grant := range book.Active {
		if strings.HasPrefix(grant.Service, "sg-") {
			subscriptions++
		}
	}
	if subscriptions > 0 {
		out = append(out, fmt.Sprintf("请在订阅与订单中停止 %d 份自助权益，确认保留段已释放", subscriptions))
	}
	m, e := selfBillingBook(db)
	if e != nil {
		return nil, e
	}
	for _, seat := range m.Seats {
		if seat.ClosedAt == 0 || seat.Gap || seat.Due != 0 {
			out = append(out, "请先结清并释放按量自助名额，复核采样缺口和未付金额")
			break
		}
	}
	for _, p := range m.Offers {
		if p.Product.Enabled {
			out = append(out, "请先下架按量自助产品")
			break
		}
	}
	return out, nil
}
