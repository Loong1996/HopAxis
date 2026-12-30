package control

import (
	"database/sql"
	"errors"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const mergeRecoveryMarker = "merge/v1/recovery"

// Preserve the earliest exact pre-commit backup across later imports. A
// receipt alone, pure catalog import or dry run imposes no downgrade guard.
func (p *mergePlan) markRestrictedImport() error {
	for _, kind := range []string{"payment", "order", "subscription", "self-grant", "withdrawal", "commission"} {
		n := p.report.Counts[kind]
		if n.Created+n.Held == 0 {
			continue
		}
		var prior MergeBackup
		if err := persist.Load(p.tx, mergeRecoveryMarker, &prior); errors.Is(err, sql.ErrNoRows) {
			return persist.Save(p.tx, mergeRecoveryMarker, p.report.Backup)
		} else {
			return err
		}
	}
	return nil
}

func mergeRollbackWarnings(db persist.DB) ([]string, error) {
	var backup MergeBackup
	if err := persist.Load(db, mergeRecoveryMarker, &backup); errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	return []string{"旧版不能保留增量合并后的支付、授权或结算隔离。请先停止写入并核对后续变动，再于独立空库恢复首次受限合并前的备份 merge-backups/" + backup.Name}, nil
}

func init() { registerRollbackCheck("merge", mergeRollbackWarnings) }
