//go:build linux

package main

import (
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

func read(name string) []byte { v, err := os.ReadFile(name); check(err); return v }
func number(s string) int64   { v, e := strconv.ParseInt(s, 10, 64); check(e); return v }

type usage struct {
	Ticks, RSS, Written int64
}

func proc(pid int) usage {
	path := fmt.Sprintf("/proc/%d/", pid)
	st := strings.Fields(string(read(path + "stat")))
	total := usage{Ticks: number(st[13]) + number(st[14]), RSS: number(st[23]) * int64(os.Getpagesize())}
	for _, line := range strings.Split(string(read(path+"io")), "\n") {
		if v, ok := strings.CutPrefix(line, "write_bytes: "); ok {
			total.Written = number(v)
		}
	}
	return total
}

type space struct {
	Live, DB, Wal, Shm, Total int64
}

func one(db *sql.DB, q string) int64 {
	var n int64
	check(db.QueryRow(q).Scan(&n))
	return n
}
func length(path string) int64 {
	st, e := os.Stat(path)
	if os.IsNotExist(e) {
		return 0
	}
	check(e)
	return st.Size()
}
func disk(db *sql.DB, path string) space {
	if db == nil {
		return space{}
	}
	x := space{DB: length(path), Wal: length(path + "-wal"), Shm: length(path + "-shm")}
	x.Total = x.DB + x.Wal + x.Shm
	x.Live = one(db, "SELECT (page_count-freelist_count)*page_size FROM pragma_page_count,pragma_page_size,pragma_freelist_count")
	return x
}

type snapshot struct {
	At                                                int64
	Front, IX, Controller                             usage
	Archive, FrontQueue, IXQueue                      space
	Pending, FrontPending, IXPending, Persisted, Gaps int64
}

func (l *lab) snapshot() snapshot {
	x := snapshot{
		At: time.Now().UnixMilli(), Controller: proc(l.ctl.Process.Pid),
		Front: proc(l.nodes["front"].Process.Pid), IX: proc(l.nodes["ix-a"].Process.Pid),
	}
	if l.db != nil {
		x.Archive = disk(l.db, l.dir+"/ctl/security/audit.db")
		x.Persisted = one(l.db, "SELECT (SELECT count(*) FROM records) - (SELECT count(*) FROM records WHERE kind IN ('gap','dispatch','change','lease'))")
		x.Gaps = one(l.db, "SELECT count(*) FROM records WHERE kind='gap'")
		for id, q := range l.queues {
			n := one(q, "SELECT count(*) FROM backlog")
			space := disk(q, l.dir+"/"+id+"/audit-outbox.db")
			if id == "front" {
				x.FrontQueue = space
				x.FrontPending = n
			} else {
				x.IXQueue = space
				x.IXPending = n
			}
			x.Pending += n
		}
	}
	return x
}
func (x *snapshot) merge(v snapshot) {
	x.Front.RSS = max(x.Front.RSS, v.Front.RSS)
	x.IX.RSS = max(x.IX.RSS, v.IX.RSS)
	x.Controller.RSS = max(x.Controller.RSS, v.Controller.RSS)
	x.Pending = max(x.Pending, v.Pending)
	x.FrontPending = max(x.FrontPending, v.FrontPending)
	x.IXPending = max(x.IXPending, v.IXPending)
	for dst, b := range map[*space]space{&x.Archive: v.Archive, &x.FrontQueue: v.FrontQueue, &x.IXQueue: v.IXQueue} {
		dst.Live = max(dst.Live, b.Live)
		dst.DB = max(dst.DB, b.DB)
		dst.Wal = max(dst.Wal, b.Wal)
		dst.Shm = max(dst.Shm, b.Shm)
		dst.Total = max(dst.Total, b.Total)
	}
}

// Inspect only after the serving processes have stopped.
func breakdown(db *sql.DB) M {
	pages := map[string]int64{}
	size := one(db, "PRAGMA page_size")
	out := M{
		"live":    size * (one(db, "PRAGMA page_count") - one(db, "PRAGMA freelist_count")),
		"sealed":  one(db, "SELECT (SELECT coalesce(sum(length(sealed)),0) FROM records WHERE kind='connection' AND typeof(sealed)='blob')+(SELECT coalesce(sum(length(sealed)),0) FROM audit_blocks)"),
		"objects": pages, "pageSize": size,
	}
	it, e := db.Query("SELECT name,sum(pgsize) FROM dbstat GROUP BY name")
	if e == nil {
		defer it.Close()
		for it.Next() {
			var k string
			var n int64
			check(it.Scan(&k, &n))
			pages[k] = n
		}
		check(it.Err())
		out["method"] = "dbstat"
		return out
	}
	panic(e)
}
