package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const meteredStockKey = "metered-stock/v1"

type meteredPolicy struct {
	Product   *spec.ProductRate `json:"product_rate,omitempty"`
	Double    bool              `json:"double_total,omitempty"`
	Stock     int               `json:"stock"`
	RuleLimit int               `json:"rule_limit"`
	Version   string            `json:"stock_version"`
}

type meteredResource struct {
	meteredPolicy
	Template  string `json:"template"`
	Name      string `json:"name"`
	Used      int    `json:"used"`
	Reserved  int    `json:"reserved"`
	Remaining int64  `json:"remaining"`
	Rules     int    `json:"rules"`

	// Includes pending rules. The first pending rule of a new account holds
	// one seat. A second rule under the same account never holds a second seat.
	byAccount map[string]int
	committed map[string]bool
}

type meteredStock struct {
	policies  map[string]meteredPolicy
	resources map[string]*meteredResource
	byGrant   map[string]*meteredResource
}

// Reading the committed catalog and grant ledger inside the same transaction
// makes deletion atomic with release, including after a restart or rollback.
// Closed lines have no port hold but still occupy inventory until removed.
// Old grants without a frozen template use their existing catalog binding.
func meteredInventory(tx *sql.Tx, catalog spec.Catalog, grants []*meteredGrant) (meteredStock, error) {
	b := meteredStock{map[string]meteredPolicy{}, map[string]*meteredResource{}, map[string]*meteredResource{}}
	if err := persist.Load(tx, meteredStockKey, &b.policies); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return b, err
	}
	for _, t := range catalog.Templates {
		if !t.Meter {
			continue
		}
		p, ok := b.policies[t.ID]
		if !ok {
			p.Version = "0"
		}
		b.resources[t.ID] = &meteredResource{meteredPolicy: p, Template: t.ID, Name: t.Name, byAccount: map[string]int{}, committed: map[string]bool{}}
	}
	services := make(map[string]spec.Service, len(catalog.Services))
	for _, svc := range catalog.Services {
		services[svc.ID] = svc
	}
	for _, g := range grants {
		svc := services[g.Service]
		if g.State == "failed" || g.End != "" && svc.Owner != "metered-"+g.ID {
			continue
		}
		id := g.Template
		if id == "" {
			id = svc.TemplateID
		}
		r := b.resources[id]
		if r == nil {
			continue
		}
		r.byAccount[g.Account]++
		r.Rules++
		if g.State != "opening" {
			r.committed[g.Account] = true
		}
		b.byGrant[g.ID] = r
	}
	for _, r := range b.resources {
		r.Used = len(r.committed)
		r.Reserved = len(r.byAccount) - r.Used
		r.Remaining = stockRemaining(r.Stock, int64(r.Used), int64(r.Reserved))
	}
	return b, nil
}

func (r *meteredResource) checkGrant(cmd meteredCommand) error {
	// Unconfigured resources still accept grants from pre-inventory clients.
	if r == nil || cmd.StockVersion != r.Version && !(r.Version == "0" && cmd.StockVersion == "") {
		return problem(409, "按量库存设置已更改，请刷新后重新确认")
	}
	n := r.byAccount[cmd.Account]
	if n == 0 && r.Remaining == 0 {
		return problem(409, "按量资源库存不足，无法分配给新账户")
	}
	if r.RuleLimit > 0 && n >= r.RuleLimit {
		return problem(409, "该账户已达到此按量资源的规则上限")
	}
	return nil
}

func changeMeteredInventory(tx *sql.Tx, cmd meteredCommand, grants []*meteredGrant) (string, error) {
	if !commerceKey.MatchString(cmd.Key) || cmd.Template == "" || cmd.StockVersion == "" {
		return "", problem(422, "请提交请求标识、计量模板和库存版本")
	}
	key := "metered-stock-change/" + cmd.Key
	raw, err := json.Marshal(cmd)
	if err != nil {
		return "", err
	}
	digest := identity.Hash(string(raw))
	var prior string
	if err = persist.Load(tx, key, &prior); err == nil {
		if prior != digest {
			return "", problem(409, "请求标识已用于其他库存变更")
		}
		return cmd.Template, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	cur, err := current(tx)
	if err != nil {
		return "", err
	}
	b, err := meteredInventory(tx, cur.Catalog, grants)
	if err != nil {
		return "", err
	}
	r := b.resources[cmd.Template]
	if r == nil || cmd.Revision != cur.Revision || cmd.StockVersion != r.Version {
		return "", problem(409, "计量模板或库存设置已更改，请刷新后重新确认")
	}
	p := r.meteredPolicy
	if cmd.Action == "restock" {
		if p.Stock == 0 || cmd.Amount < 1 || cmd.Amount > spec.MaxServices-p.Stock || cmd.Stock != nil || cmd.RuleLimit != nil {
			return "", problem(422, "仅有限库存可补货，请检查补货数量和库存上限")
		}
		p.Stock += cmd.Amount
	} else {
		if cmd.Stock == nil || cmd.RuleLimit == nil || cmd.Amount != 0 || min(*cmd.Stock, *cmd.RuleLimit) < 0 || max(*cmd.Stock, *cmd.RuleLimit) > spec.MaxServices {
			return "", problem(422, "请填写 0–12000 的库存和单用户规则上限")
		}
		if cmd.Product != nil {
			v := *cmd.Product
			if v.Validate() != nil || v.RateShares != 0 || v.TriggerMbps == 0 && v.RateMode != "" {
				return "", problem(422, "请核对按量动态限速、分配方式与观察窗口")
			}
			p.Product = nil
			if v.TriggerMbps > 0 {
				t := selfTemplateByID(cur.Catalog, cmd.Template)
				if t.Driver == "nftables" || t.Driver == "iptables" {
					return "", problem(422, "请使用受管计量驱动")
				}
				p.Product = &v
			}
		}
		if cmd.Double != nil {
			p.Double = *cmd.Double
		}
		p.Stock, p.RuleLimit = *cmd.Stock, *cmd.RuleLimit
		if p.Stock > 0 && p.Stock < len(r.byAccount) {
			return "", problem(409, "库存不能低于当前已占用及预占的账户数")
		}
		for _, count := range r.byAccount {
			if p.RuleLimit > 0 && p.RuleLimit < count {
				return "", problem(409, "单用户规则上限不能低于该资源中已有的单账户规则数")
			}
		}
	}
	p.Version = identity.Random()
	b.policies[cmd.Template] = p
	if err = persist.Save(tx, meteredStockKey, b.policies); err != nil {
		return "", err
	}
	if err = persist.Save(tx, key, digest); err != nil {
		return "", err
	}
	return cmd.Template, audit(tx, "admin", "metered_"+cmd.Action, fmt.Sprintf("%s/stock=%d/rules=%d", cmd.Template, p.Stock, p.RuleLimit))
}
