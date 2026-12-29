package control

import (
	"database/sql"
	"errors"
	"log"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// A queued commission is a durable pointer to the order. The boolean records
// whether an operator warning has already been emitted for this item.
const commerceCommissionPrefix = "commerce-retry/commission/"

func commerceQueueCommission(tx *sql.Tx, id string) error {
	return persist.Save(tx, commerceCommissionPrefix+id, false)
}

func commercePayCommission(tx *sql.Tx, o commerceOrder) error {
	if o.State != "completed" || o.Commission <= 0 || o.Commission > o.Charged {
		return errors.New("返佣与原订单不一致")
	}
	var sponsor string
	if err := tx.QueryRow("SELECT sponsor FROM commerce_accounts WHERE id=?", o.Account).Scan(&sponsor); err != nil {
		return err
	}
	if err := commerceMove(tx, sponsor, "commission/"+o.ID, "commission", "邀请奖励", o.Commission); err != nil {
		return err
	}
	return audit(tx, "system", "commission_paid", o.ID)
}

// An item can fail after mutating a balance or a coupon. Roll back the whole
// item before continuing, including on databases that abort on statement errors.
// Never swallow a failed rollback or a failure to persist the retry marker.
func commerceSettleOne(tx *sql.Tx, kind, id string, apply func(*sql.Tx, commerceOrder) error) error {
	key := "commerce-retry/" + kind + "/" + id
	if _, err := tx.Exec("SAVEPOINT commerce_item"); err != nil {
		return err
	}
	o, _, itemErr := commerceLookupOrder(tx, id)
	if itemErr == nil {
		itemErr = apply(tx, o)
	}
	if itemErr == nil {
		_, itemErr = tx.Exec("DELETE FROM kv WHERE k=? AND k LIKE 'commerce-retry/%'", key)
	}
	if itemErr != nil {
		if _, err := tx.Exec("ROLLBACK TO SAVEPOINT commerce_item"); err != nil {
			return errors.Join(itemErr, err)
		}
	}
	if _, err := tx.Exec("RELEASE SAVEPOINT commerce_item"); err != nil {
		return err
	}
	if itemErr == nil {
		return nil
	}
	var warned bool
	if err := persist.Load(tx, key, &warned); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if warned {
		return nil
	}
	log.Printf("商城结算告警，%s %s 已延后，%v", kind, id, itemErr)
	if err := persist.Save(tx, key, true); err != nil {
		return err
	}
	return audit(tx, "system", kind+"_deferred", id)
}

// Keep the two cursors independent so a backlog of refunds cannot starve
// commissions or vice versa. Closing rows before settlement is necessary on
// the controller's single database session.
func commerceSettlementBatch(tx *sql.Tx, kind, query string, apply func(*sql.Tx, commerceOrder) error) error {
	cursor := "commerce-cursor/" + kind
	var after string
	if err := persist.Load(tx, cursor, &after); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	rows, err := tx.Query(query, after)
	if err != nil {
		return err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err = rows.Scan(&key); err != nil {
			return err
		}
		keys = append(keys, key)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, key := range keys {
		id := strings.TrimPrefix(key, commerceCommissionPrefix)
		if err = commerceSettleOne(tx, kind, id, apply); err != nil {
			return err
		}
	}
	var next string
	if len(keys) == 32 {
		next = keys[len(keys)-1]
	}
	if next != after {
		return persist.Save(tx, cursor, next)
	}
	return nil
}

func commerceSettleTx(tx *sql.Tx) error {
	if err := commerceSettlementBatch(tx, "order",
		"SELECT id FROM commerce_orders WHERE state='pending' AND id>? ORDER BY id LIMIT 32", commerceFinalize); err != nil {
		return err
	}
	return commerceSettlementBatch(tx, "commission",
		"SELECT k FROM kv WHERE k LIKE 'commerce-retry/commission/%' AND k>? ORDER BY k LIMIT 32", commercePayCommission)
}
