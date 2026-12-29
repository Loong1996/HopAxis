package persist

import (
	"context"
	"database/sql"
	"errors"
	"log"

	"github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Keep performance-only indexes outside the signed module and native DDL.
// Existing controllers and their archives use those exact schema digests.
func sqliteOrderIndex(db *sql.DB) error {
	// Each entry in an ordinary SQLite index already ends in the table rowid.
	// Build the partial index first: otherwise the pending count on every
	// export page can scan an account's entire history via the new index.
	_, err := db.Exec(`CREATE INDEX IF NOT EXISTS commerce_orders_pending_account ON commerce_orders(account) WHERE state='pending';
		CREATE INDEX IF NOT EXISTS commerce_orders_account ON commerce_orders(account)`)
	return orderIndexError(err)
}

// Run after primary validation, on the single connection holding the writer
// lock. Check the catalog first to avoid taking DDL locks on each restart.
func (s *session) orderIndex(ctx context.Context, pg bool) error {
	var exists bool
	if pg {
		if err := s.conn.QueryRowContext(ctx, "SELECT to_regclass('public.commerce_orders_account') IS NOT NULL").Scan(&exists); err != nil || exists {
			return orderIndexError(err)
		}
		tx, err := s.conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err = tx.ExecContext(ctx, "SET LOCAL lock_timeout='1s'"); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS commerce_orders_account ON public.commerce_orders(account,rowid)"); err != nil {
			return errors.Join(orderIndexError(err), tx.Rollback())
		}
		return tx.Commit()
	}

	// MySQL has no CREATE INDEX IF NOT EXISTS. Bound metadata lock waits
	// server-side: cancelling a driver request would discard the pinned session.
	var wait int
	if err := s.conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.statistics
		WHERE table_schema=DATABASE() AND table_name='commerce_orders' AND index_name='commerce_orders_account'),
		@@SESSION.lock_wait_timeout`).Scan(&exists, &wait); err != nil || exists {
		return orderIndexError(err)
	}
	if _, err := s.conn.ExecContext(ctx, "SET SESSION lock_wait_timeout=1"); err != nil {
		return orderIndexError(err)
	}
	_, err := s.conn.ExecContext(ctx, "CREATE INDEX commerce_orders_account ON commerce_orders(account,rowid) ALGORITHM=INPLACE LOCK=NONE")
	_, reset := s.conn.ExecContext(ctx, "SET SESSION lock_wait_timeout=?", wait)
	return errors.Join(orderIndexError(err), reset)
}

// A missing DDL grant or a busy table only costs query speed. Do not mask
// connection failures, invalid schemas or storage errors.
func orderIndexError(err error) error {
	if err == nil {
		return nil
	}
	var sq *sqlite.Error
	var my *mysql.MySQLError
	var pg *pq.Error
	switch {
	case errors.As(err, &sq):
		switch sq.Code() & 0xff {
		case sqlite3.SQLITE_AUTH, sqlite3.SQLITE_PERM, sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED, sqlite3.SQLITE_READONLY:
		default:
			return err
		}
	case errors.As(err, &my):
		switch my.Number {
		case 1061, 1142, 1143, 1205, 1213, 1227, 1845, 1846: // duplicate, privileges, lock conflict, online DDL unavailable
		default:
			return err
		}
	case errors.As(err, &pg):
		switch pg.Code {
		case pqerror.DuplicateTable, pqerror.InsufficientPrivilege, pqerror.LockNotAvailable, pqerror.TRDeadlockDetected, pqerror.QueryCanceled:
		default:
			return err
		}
	default:
		return err
	}
	log.Print("订单账户索引暂不可用，将在下次启动重试")
	return nil
}
