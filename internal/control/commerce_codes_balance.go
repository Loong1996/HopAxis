package control

import (
	"database/sql"
	"errors"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// A target is relative to an observed balance AND ledger position. A pair of
// offsetting operations must invalidate the confirmation just like a debit.
func balanceSequence(tx *sql.Tx, account string) (int64, error) {
	var seq int64
	err := tx.QueryRow("SELECT COALESCE(MAX(seq),0) FROM commerce_ledger WHERE account=?", account).Scan(&seq)
	return seq, err
}

func adjustBalance(tx *sql.Tx, cmd commerceCommand) error {
	if !commerceKey.MatchString(cmd.Key) || !commerceText(cmd.Text, 160) {
		return problem(422, "请填写请求标识和调账原因")
	}
	ref := "adjust/" + cmd.Key
	receipt := "commerce/target/" + identity.Hash(ref)
	var previous string
	err := persist.Load(tx, receipt, &previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if cmd.Action == "adjust" {
		if err == nil {
			return problem(409, "请求编号已用于设定余额")
		}
		if cmd.Amount == 0 || cmd.Target != nil || cmd.ExpectedBalance != nil || cmd.ExpectedSeq != nil {
			return problem(422, "请单独填写非零调账差额")
		}
		return commerceMove(tx, cmd.Account, ref, "adjust", cmd.Text, cmd.Amount)
	}
	if cmd.Amount != 0 || cmd.Target == nil || *cmd.Target < 0 || *cmd.Target > commerceMaxCents || cmd.ExpectedBalance == nil || cmd.ExpectedSeq == nil {
		return problem(422, "请确认目标余额、原余额及流水版本")
	}
	digest := paymentFingerprint([]any{cmd.Account, cmd.Text, *cmd.Target, *cmd.ExpectedBalance, *cmd.ExpectedSeq})
	if err == nil {
		if !identity.Matches(previous, digest) {
			return problem(409, "重复调账请求与原记录不一致")
		}
		return nil
	}
	var count int
	if err = tx.QueryRow("SELECT count(*) FROM commerce_ledger WHERE ref=?", ref).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return problem(409, "请求编号已用于其他调账")
	}
	var current int64
	if err = tx.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", cmd.Account).Scan(&current); err != nil {
		return err
	}
	seq, err := balanceSequence(tx, cmd.Account)
	if err != nil {
		return err
	}
	if current != *cmd.ExpectedBalance || seq != *cmd.ExpectedSeq {
		return problem(409, "余额或流水已变化，请刷新后重新确认")
	}
	if current == *cmd.Target {
		return problem(422, "目标余额与原余额相同")
	}
	if err = commerceMove(tx, cmd.Account, ref, "adjust", cmd.Text, *cmd.Target-current); err != nil {
		return err
	}
	return persist.Save(tx, receipt, digest)
}
