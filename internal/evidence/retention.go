package evidence

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

var errLimit = errors.New("审计查询数量须在 1–5001 之间")
var errHeld = errors.New("存在保全中的记录，不能清空审计档案")

func (a *Archive) Hold(ids []int64, ref string, release bool) error {
	if len(ids) == 0 || len(ids) > 100 || strings.TrimSpace(ref) == "" || len(ref) > 120 {
		return errors.New("请填写保全编号并选择最多 100 条记录")
	}
	for i, n := range ids {
		if n < 1 || slices.Contains(ids[:i], n) {
			return errors.New("记录编号无效")
		}
	}
	if a.remote != nil {
		return a.remote.call("hold", operation{IDs: ids, Ref: ref, Release: release}, nil)
	}
	return a.Update(func(tx *sql.Tx) error {
		next := ref
		if release {
			next = ""
		}
		blocks := map[int64][]member{}
		for _, n := range ids {
			var m member
			if e := m.scan(tx.QueryRow(selectMembers+"WHERE seq=?", n)); e != nil {
				return e
			}
			if release && ref != m.held || !release && m.held != "" {
				return fmt.Errorf("记录 %d 的保全编号或状态不符", n)
			}
			switch body := m.sealed.(type) {
			case int64:
				blocks[body] = append(blocks[body], m)
			case []byte:
				row, e := a.decode(m.uid, body, n, m.held)
				if e != nil || !m.check(row) {
					return errIntegrity
				}
				row.Held = next
				raw, e := a.seal(m.uid, row)
				if e != nil {
					return e
				}
				if _, e = tx.Exec("UPDATE records SET hold=?,sealed=? WHERE seq=?", next, raw, n); e != nil {
					return e
				}
			default:
				return errIntegrity
			}
		}
		for id, members := range blocks {
			b, e := a.loadBlock(tx, id)
			if e != nil {
				return e
			}
			for _, m := range members {
				if _, e = m.read(b); e != nil {
					return e
				}
				i := slices.IndexFunc(b.rows, func(r Row) bool { return r.Seq == m.seq })
				b.rows[i].Held = next
				if _, e = tx.Exec("UPDATE records SET hold=? WHERE seq=?", next, m.seq); e != nil {
					return e
				}
			}
			if e = a.saveBlock(tx, b); e != nil {
				return e
			}
		}
		return nil
	})
}

// Purge with no cutoff is the administrator's explicit history reset.
// Do not reset the AUTOINCREMENT sequence, identity, cursors or outstanding
// batch receipts. With a cutoff retain the original one-page behavior.
func (a *Archive) Purge(before ...int64) error {
	switch len(before) {
	case 1:
		_, e := a.Prune(before[0])
		return e
	case 0:
	default:
		return errors.New("清理截止时间无效")
	}
	if a.remote != nil {
		return a.remote.call("purge", operation{}, nil)
	}
	return a.Update(func(tx *sql.Tx) error {
		var held bool
		if e := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM records WHERE hold>'')").Scan(&held); e != nil {
			return e
		}
		if held {
			return errHeld
		}
		_, e := tx.Exec("DELETE FROM records; DELETE FROM audit_blocks")
		return e
	})
}

// One maintenance slice bounds the time spent holding the SQLite writer.
// Removing a subset of a block must also remove expired facts from the
// encrypted payload and keyed postings, including when a neighbor is held.
func (a *Archive) Prune(before int64) (bool, error) {
	more := false
	if a.remote != nil {
		e := a.remote.call("prune", operation{Before: before}, &more)
		return more, e
	}
	e := a.Update(func(tx *sql.Tx) error {
		const page = 2500
		it, e := tx.Query("SELECT seq,CASE typeof(sealed) WHEN 'integer' THEN sealed ELSE 0 END FROM records WHERE hold='' AND until<? LIMIT ?", before, page)
		if e != nil {
			return e
		}
		groups := map[int64][]int64{}
		count := 0
		for it.Next() {
			var n, id int64
			if e = it.Scan(&n, &id); e != nil {
				it.Close()
				return e
			}
			groups[id] = append(groups[id], n)
			count++
		}
		if e = it.Err(); e != nil {
			it.Close()
			return e
		}
		if e = it.Close(); e != nil {
			return e
		}
		more = count == page
		for id, nums := range groups {
			if id != 0 {
				if e = a.trimBlock(tx, id, nums, before); e != nil {
					return e
				}
			}
			for len(nums) > 0 {
				n := min(900, len(nums))
				args := make([]any, n)
				for i := range n {
					args[i] = nums[i]
				}
				if _, e = tx.Exec("DELETE FROM records WHERE seq IN ("+values(n, "?")+")", args...); e != nil {
					return e
				}
				nums = nums[n:]
			}
		}
		res, e := tx.Exec("DELETE FROM batches WHERE uid IN (SELECT uid FROM batches WHERE at<? LIMIT ?)", before, page)
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil {
			return e
		}
		more = more || n == page
		// Convert pre-upgrade events and age the previous day's hot blocks
		// incrementally. No rewrite or archive-sized locks at process startup.
		if !more {
			more, e = a.migratePage(tx)
		}
		if !more && e == nil {
			more, e = a.coolPage(tx)
		}
		return e
	})
	return more, e
}
func (a *Archive) trimBlock(tx *sql.Tx, id int64, nums []int64, before int64) error {
	b, e := a.loadBlock(tx, id)
	if e != nil {
		return e
	}
	drop := make(map[int64]bool, len(nums))
	for _, n := range nums {
		drop[n] = true
	}
	keep := &segment{id: id, day: b.day, cold: b.cold}
	for i, r := range b.rows {
		if drop[r.Seq] {
			if r.Held != "" || r.end() >= before {
				return errIntegrity
			}
			delete(drop, r.Seq)
			continue
		}
		keep.rows = append(keep.rows, r)
		keep.ids = append(keep.ids, b.uid(i)...)
	}
	if len(drop) > 0 {
		return errIntegrity
	}
	if len(keep.rows) == 0 {
		_, e = tx.Exec("DELETE FROM audit_blocks WHERE id=?", id)
		return e
	}
	if e = a.saveBlock(tx, keep); e != nil {
		return e
	}
	if _, e = tx.Exec("DELETE FROM audit_terms WHERE block=?", id); e != nil {
		return e
	}
	return a.indexBlock(tx, keep)
}

func (a *Archive) coolPage(tx *sql.Tx) (bool, error) {
	const size = 8
	it, e := tx.Query("SELECT id FROM audit_blocks WHERE cold=0 AND day<? ORDER BY day LIMIT ?", time.Now().UnixMilli()/dayMillis, size)
	if e != nil {
		return false, e
	}
	var ids []int64
	for it.Next() {
		var id int64
		if e = it.Scan(&id); e != nil {
			it.Close()
			return false, e
		}
		ids = append(ids, id)
	}
	if e = it.Err(); e != nil {
		it.Close()
		return false, e
	}
	if e = it.Close(); e != nil {
		return false, e
	}
	for _, id := range ids {
		b, e := a.loadBlock(tx, id)
		if e != nil {
			return false, e
		}
		b.cold = true
		if e = a.saveBlock(tx, b); e != nil {
			return false, e
		}
	}
	return len(ids) == size, nil
}

func (a *Archive) migratePage(tx *sql.Tx) (bool, error) {
	it, e := tx.Query(selectMembers+"WHERE kind='connection' AND typeof(sealed)='blob' ORDER BY seq LIMIT ?", maxBlock)
	if e != nil {
		return false, e
	}
	var rows []Row
	var uids [][]byte
	for it.Next() {
		var m member
		if e = m.scan(it); e != nil {
			it.Close()
			return false, e
		}
		r, e := a.decode(m.uid, m.sealed.([]byte), m.seq, m.held)
		if e != nil || !m.check(r) || len(m.uid) != uidSize {
			it.Close()
			return false, errIntegrity
		}
		rows = append(rows, r)
		uids = append(uids, m.uid)
	}
	if e = it.Err(); e != nil {
		it.Close()
		return false, e
	}
	if e = it.Close(); e != nil {
		return false, e
	}
	for start := 0; start < len(rows); {
		b, e := freshSegment(tx, rows[start].At/dayMillis)
		if e != nil {
			return false, e
		}
		for start < len(rows) && rows[start].At/dayMillis == b.day {
			r := rows[start]
			b.rows = append(b.rows, r)
			b.ids = append(b.ids, uids[start]...)
			if _, e = tx.Exec("UPDATE records SET sealed=? WHERE seq=?", b.id, r.Seq); e != nil {
				return false, e
			}
			if _, e = tx.Exec("DELETE FROM terms WHERE record=?", r.Seq); e != nil {
				return false, e
			}
			start++
		}
		if e = a.saveBlock(tx, b); e != nil {
			return false, e
		}
		if e = a.indexBlock(tx, b); e != nil {
			return false, e
		}
	}
	return len(rows) == maxBlock, nil
}
