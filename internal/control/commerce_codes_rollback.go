package control

import (
	"database/sql"
	"errors"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func init() {
	registerRollbackCheck("commerce-promotions", func(db persist.DB) ([]string, error) {
		err := commercePre24Rollback(db)
		var warning *fail
		if errors.As(err, &warning) {
			return []string{warning.msg}, nil
		}
		return nil, err
	})
}

// Older versions interpret fixed fen as percentage points and do not check
// product restrictions. Refuse a downgrade while such codes are usable.
func commercePre24Rollback(db persist.DB) error {
	if err := inventoryPre24Rollback(db); err != nil {
		return err
	}
	cfg, e := commerceConfig(db)
	if e != nil {
		return e
	}
	if cfg.DiscountsDisabled {
		return problem(409, "旧版无法执行抵扣码暂停策略，请先核对并撤销有效抵扣码后恢复开关")
	}
	b, e := loadRenewalBook(db)
	if e != nil {
		return e
	}
	for _, v := range b.Plans {
		if len(v.Packs) > 12 {
			return problem(409, "旧版最多支持 12 档流量包，请先调整档位")
		}
	}
	policy, e := commissionTermsFor(db)
	if e != nil {
		return e
	}
	if policy.InviteLimit != nil && *policy.InviteLimit != 64 {
		return problem(409, "请先恢复默认附加邀请码上限 64")
	}
	for offset := 0; ; offset += 1000 {
		users, e := db.Query("SELECT id,email,enabled,cents FROM commerce_accounts ORDER BY id LIMIT ? OFFSET ?", 1000, offset)
		if e != nil {
			return e
		}
		ids, e := rollbackAccountIDs(users)
		if e != nil {
			return e
		}
		for _, id := range ids {
			rec, e := selfLoad(db, id)
			if e != nil {
				return e
			}
			if rec.Grant.Enabled && grantRequires24(rec.Grant) || rec.Pending != nil && grantRequires24(rec.Pending.Grant) {
				return problem(409, "旧版无法执行随机端口、不限规则、规则组或动态限速，请先处理手动授权")
			}
			for _, src := range rec.Sources {
				if src.Grant.Enabled && grantRequires24(src.Grant) {
					return problem(409, "请先迁移含新版端口分配或速率策略的自助订阅")
				}
			}
			member, e := commissionMemberFor(db, id)
			if e != nil {
				return e
			}
			if member.InviteLimit != nil && *member.InviteLimit != 64 {
				return problem(409, "旧版无法执行单户邀请码上限，请先改为沿用默认")
			}
		}
		if len(ids) < 1000 {
			break
		}
	}
	rows, e := db.Query("SELECT id FROM commerce_codes WHERE remaining>0 AND expires>?", time.Now().Unix())
	if e != nil {
		return e
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return e
		}
		ids = append(ids, id)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	for _, id := range ids {
		v, e := loadVoucher(db, id)
		if e != nil {
			return e
		}
		if v.Fixed || v.Unlimited || v.PerAccount != nil && *v.PerAccount != 1 || v.Plan != "" && v.Term == nil {
			return problem(409, "旧版无法执行新版抵扣条件，请撤销对应抵扣码或等待失效")
		}
	}
	return nil
}

func rollbackAccountIDs(rows *sql.Rows) ([]string, error) {
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id, email string
		var enabled bool
		var cents int64
		if err := rows.Scan(&id, &email, &enabled, &cents); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
