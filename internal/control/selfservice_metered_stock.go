package control

import (
	"bytes"
	"database/sql"
	"image/png"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Operate on the committed catalog, not the billing scanner's delayed
// view. A paused rule still owns its slot. Failed deployments never do.
func (b selfMeterBook) occupants(c spec.Catalog) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, v := range c.Services {
		if v.Self == nil {
			continue
		}
		seat := b.Seats[v.Self.Source]
		if seat == nil || seat.ClosedAt != 0 || v.Owner != "selfservice-"+seat.Account {
			continue
		}
		if out[seat.Product] == nil {
			out[seat.Product] = map[string]bool{}
		}
		out[seat.Product][seat.Account] = true
	}
	return out
}

func (b selfMeterBook) checkFirstRules(tx *sql.Tx, cur, next spec.Catalog, uid string, rec selfRecord, closed bool) error {
	before, after := b.occupants(cur), b.occupants(next)
	for id, users := range after {
		if !users[uid] || before[id][uid] {
			continue
		}
		p := b.Offers[id].Product
		if p.StockMode != "rules" {
			continue
		}
		if closed {
			return problem(409, "商店已关闭")
		}
		if !p.eligible(uid) {
			return problem(409, "按量产品已下架、已过期或授权范围有变化")
		}
		if p.Stock > 0 && len(users) > p.Stock {
			return problem(409, "首条规则未能取得按量名额，请稍后重试")
		}
		for _, seat := range b.Seats {
			if seat.Account != uid {
				continue
			}
			if seat.Gap && seat.WaivedAt == 0 || seat.Due > 0 {
				return problem(409, "按量账户仍有欠费或用量待核实")
			}
			if seat.Product == id && seat.ClosedAt == 0 {
				if seat.Rate != p.Rate || seat.Direction != p.Direction || rec.Sources[seat.ID].Version != p.Version {
					return problem(409, "按量产品已变更，请退还授权后重新确认")
				}
				if e := guardSaleMethods(tx, cur, "", &p.Grant); e != nil {
					return e
				}
			}
		}
	}
	return nil
}

// Use a bounded local PNG. Product pages must not load third-party URLs,
// active documents or user-controlled image metadata.
func prepareMeterCopy(p *selfMeterProduct) error {
	if _, e := p.Description.render(); e != nil {
		return e
	}
	if len(p.Cover) == 0 {
		return nil
	}
	bad := func() error { return problem(422, "按量封面须为不超过 32 KiB、640 × 320 像素的 PNG") }
	if len(p.Cover) > 32<<10 {
		return bad()
	}
	cfg, e := png.DecodeConfig(bytes.NewReader(p.Cover))
	if e != nil || cfg.Width > 640 || cfg.Height > 320 {
		return bad()
	}
	img, e := png.Decode(bytes.NewReader(p.Cover))
	if e != nil {
		return bad()
	}
	var buf bytes.Buffer
	if e = png.Encode(&buf, img); e != nil || buf.Len() > 32<<10 {
		return bad()
	}
	p.Cover = buf.Bytes()
	return nil
}

func (b selfMeterBook) checkStockEdit(p selfMeterProduct, c spec.Catalog) error {
	if !slices.Contains([]string{"", "claim", "rules"}, p.StockMode) || p.StockMode == "rules" && p.Reserve != 0 {
		return problem(422, "按首条规则占用时请使用实时端口分配，连续保留数填 0")
	}
	if old, ok := b.Offers[p.ID]; ok {
		used, held := b.stock(p.ID)
		if (old.Product.StockMode == "rules") != (p.StockMode == "rules") && used+held > 0 {
			return problem(409, "仍有未退还的授权，不能变更占用方式")
		}
		if p.StockMode == "rules" {
			used, held = len(b.occupants(c)[p.ID]), 0
		}
		if p.Stock != 0 && used+held > p.Stock {
			return problem(409, "库存上限低于已占用和预占的名额")
		}
	}
	return nil
}
