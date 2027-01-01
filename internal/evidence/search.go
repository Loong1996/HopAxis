package evidence

import (
	"net/netip"
	"os"
	"strconv"
)

// A set of typed search terms. Keys are unique by construction.
func (f Filter) terms() map[string]string {
	if f.IP != "" {
		f.IP = netip.MustParseAddr(f.IP).Unmap().String()
	}
	var port string
	if f.Port > 0 {
		port = strconv.Itoa(f.Port)
	}
	keys := map[string]string{
		"session": f.Session, "service": f.Service, "account": f.Account, "node": f.Node, "ix": f.IX, "ip": f.IP, "port": port,
		"proto": f.Protocol, "phase": f.Phase, "actor": f.Actor, "action": f.Action,
	}
	if f.LegSide != "" {
		keys[f.LegSide] = legKey(f.LegFrom, f.LegTo)
	}
	for k, v := range keys {
		if v == "" {
			delete(keys, k)
		}
	}
	return keys
}
func matches(r Row, terms map[string]string) bool {
	if len(terms) == 0 {
		return true
	}
	found := map[string]bool{}
	r.terms(func(k, v string) {
		if v != "" && terms[k] == v {
			found[k] = true
		}
	})
	return len(found) == len(terms)
}

func (a *Archive) Search(f Filter, limit int) ([]Row, error) {
	if e := f.Validate(); e != nil {
		return nil, e
	}
	if limit < 1 || limit > 5001 {
		return nil, errLimit
	}
	if a.remote != nil {
		var rows []Row
		e := a.remote.call("search", operation{Filter: f, Limit: limit}, &rows)
		return rows, e
	}
	q := selectMembers + "WHERE at<? AND until>=? AND (kind<>'lease' OR until>?)"
	args := []any{f.Until, f.From, f.From}
	if f.Kind != "" {
		q += " AND kind=?"
		args = append(args, f.Kind)
	}
	if f.Case != "" {
		q += " AND hold=?"
		args = append(args, f.Case)
	}
	terms := f.terms()
	// The legacy index maps to rows, the block index maps to segments.
	// Keep the two branches separate for SQLite's multi-index OR plan.
	if len(terms) > 0 {
		q = "WITH sections AS MATERIALIZED (SELECT DISTINCT id/? FROM audit_blocks WHERE latest>=? AND day<=?) " + q
		args = append([]any{sectionWidth, f.From, (f.Until - 1) / dayMillis}, args...)
		old, next := "1=1", "seq IN (SELECT m.seq FROM audit_blocks b JOIN records m ON m.seq BETWEEN b.lo AND b.hi WHERE 1=1"
		tokens := make([]any, 0, len(terms))
		for k, v := range terms {
			old += " AND seq IN (SELECT record FROM terms WHERE word=?)"
			next += " AND b.id IN (SELECT block FROM audit_terms WHERE section IN sections AND word=?)"
			tokens = append(tokens, a.token(k, v))
		}
		q += " AND ((" + old + ") OR (" + next + ")))"
		args = append(args, tokens...)
		args = append(args, tokens...)
	}
	// Keep a consistent read snapshot across the metadata and payload queries.
	// Read-only WAL connections let the writer continue while a user exports.
	tx, e := a.reader.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	out := make([]Row, 0, min(limit, 256))
	before := f.Before
	var prev *segment
	for len(out) < limit {
		query := q
		bind := args
		if before > 0 {
			query += " AND seq<?"
			bind = append(bind, before)
		}
		count := min(1000, limit-len(out))
		if len(terms) > 0 {
			count = max(count, maxBlock)
		}
		it, e := tx.Query(query+" ORDER BY seq DESC LIMIT ?", append(bind, count)...)
		if e != nil {
			return nil, e
		}
		members := make([]member, 0, count)
		for it.Next() {
			var m member
			if e = m.scan(it); e != nil {
				it.Close()
				return nil, e
			}
			members = append(members, m)
		}
		if e = it.Err(); e != nil {
			it.Close()
			return nil, e
		}
		if e = it.Close(); e != nil {
			return nil, e
		}
		for _, m := range members {
			before = m.seq
			var r Row
			switch body := m.sealed.(type) {
			case int64:
				if prev == nil || prev.id != body {
					prev, e = a.loadBlock(tx, body)
					if e != nil {
						return nil, errIntegrity
					}
				}
				r, e = m.read(prev)
			case []byte:
				r, e = a.decode(m.uid, body, m.seq, m.held)
			default:
				return nil, errIntegrity
			}
			if e != nil || !m.check(r) {
				return nil, errIntegrity
			}
			if matches(r, terms) {
				out = append(out, r)
				if len(out) == limit {
					break
				}
			}
		}
		if len(members) < count {
			break
		}
	}
	return out, nil
}

func (a *Archive) Summary() (s Summary, e error) {
	if a.remote != nil {
		e = a.remote.call("summary", operation{}, &s)
		return
	}
	tx, e := a.reader.Begin()
	if e != nil {
		return s, e
	}
	defer tx.Rollback()
	e = tx.QueryRow(`SELECT
	  (SELECT count(*) FROM records),
	  coalesce((SELECT min(at) FROM records),0),
	  coalesce((SELECT max(at) FROM records),0),
	  (SELECT count(*) FROM records WHERE hold>''),
	  (SELECT count(*) FROM records WHERE kind='gap'),
	  coalesce((SELECT sum(length(sealed)) FROM audit_blocks WHERE cold=0),0),
	  coalesce((SELECT sum(length(sealed)) FROM audit_blocks WHERE cold=1),0),
	  (SELECT (page_count-freelist_count)*page_size FROM pragma_page_count,pragma_freelist_count,pragma_page_size)`).
		Scan(&s.Total, &s.Earliest, &s.Latest, &s.Held, &s.Gaps, &s.HotBytes, &s.ColdBytes, &s.Bytes)
	if e != nil {
		return s, e
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		st, err := os.Stat(a.file + suffix)
		if err == nil {
			s.FileBytes += st.Size()
		} else if !os.IsNotExist(err) {
			return s, err
		}
	}
	return s, nil
}
