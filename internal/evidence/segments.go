package evidence

import (
	"bytes"
	"cmp"
	"compress/flate"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SQLite's BLOB affinity leaves integers intact. A legacy records.sealed
// value is a standalone encrypted BLOB. An INTEGER is an owner block ID.
// Keeping the original row table preserves all public sequence numbers,
// intervals, hold references, cursors and receipts, including across upgrades.
// Blocks never span UTC days. Both the hot and cold partitions stay encrypted.
const blockSchema = `
CREATE TABLE IF NOT EXISTS audit_blocks(
 id INTEGER PRIMARY KEY AUTOINCREMENT, day INTEGER NOT NULL, lo INTEGER NOT NULL DEFAULT 0, hi INTEGER NOT NULL DEFAULT 0, latest INTEGER NOT NULL DEFAULT 0,
 cold INTEGER NOT NULL CHECK(cold IN (0,1)), sealed BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS blocks_by_day ON audit_blocks(cold,day,length(sealed));
CREATE INDEX IF NOT EXISTS blocks_by_end ON audit_blocks(latest,day);
CREATE INDEX IF NOT EXISTS legacy_events ON records(seq) WHERE kind='connection' AND typeof(sealed)='blob';
CREATE TABLE IF NOT EXISTS audit_terms(
 section INTEGER NOT NULL, word BLOB NOT NULL, block INTEGER NOT NULL REFERENCES audit_blocks(id) ON DELETE CASCADE,
 PRIMARY KEY(section,word,block)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS terms_by_block ON audit_terms(block);
`

const (
	dayMillis    = int64(24 * time.Hour / time.Millisecond)
	maxBlock     = 256
	maxBlockJSON = 16 << 20
	uidSize      = 16
	sectionWidth = 16
)

var (
	errIntegrity = errors.New("记录的完整性校验失败")
	errOversize  = errors.New("审计记录超出单批容量")
	fastPool     = sync.Pool{New: func() any {
		w, _ := flate.NewWriter(io.Discard, flate.BestSpeed)
		return w
	}}
	coldPool = sync.Pool{New: func() any {
		w, _ := flate.NewWriter(io.Discard, flate.DefaultCompression)
		return w
	}}
)

func deflate(b []byte, cold bool) ([]byte, error) {
	pool := &fastPool
	if cold {
		pool = &coldPool
	}
	var out bytes.Buffer
	w := pool.Get().(*flate.Writer)
	w.Reset(&out)
	_, e := w.Write(b)
	if e == nil {
		e = w.Close()
	}
	w.Reset(io.Discard)
	pool.Put(w)
	return out.Bytes(), e
}

func inflate(b []byte, maxBytes int64) ([]byte, error) {
	input := bytes.NewReader(b)
	r := flate.NewReader(input)
	defer r.Close()
	v, e := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if e != nil {
		return nil, e
	}
	if int64(len(v)) > maxBytes {
		return nil, errOversize
	}
	if input.Len() != 0 {
		return nil, errIntegrity
	}
	return v, nil
}

type segment struct {
	id, day int64
	cold    bool
	rows    []Row
	// Authenticated alongside the original sequence numbers. These retain
	// the v1 uniqueness constraint for a delayed duplicate batch.
	ids []byte
}

func (b *segment) aad() []byte {
	v := binary.BigEndian.AppendUint64([]byte("audit-block/v1\x00"), uint64(b.id))
	v = binary.BigEndian.AppendUint64(v, uint64(b.day))
	if b.cold {
		return append(v, 1)
	}
	return append(v, 0)
}
func (b *segment) uid(i int) []byte { return b.ids[i*uidSize : (i+1)*uidSize] }
func (a *Archive) sealBlock(b *segment) ([]byte, error) {
	if len(b.rows) == 0 || len(b.rows) > maxBlock || len(b.ids) != len(b.rows)*uidSize {
		return nil, errIntegrity
	}
	body, e := json.Marshal(b.rows)
	if e != nil {
		return nil, e
	}
	if len(body) > maxBlockJSON {
		return nil, errOversize
	}
	compressed, e := deflate(body, b.cold)
	if e != nil {
		return nil, e
	}
	frame := binary.BigEndian.AppendUint16(nil, uint16(len(b.rows)))
	frame = append(frame, b.ids...)
	frame = append(frame, compressed...)
	return a.box.Seal(nil, nil, frame, b.aad()), nil
}
func (a *Archive) loadBlock(db *sql.Tx, id int64) (*segment, error) {
	b := &segment{id: id}
	var body []byte
	var lo, hi, latest int64
	if e := db.QueryRow("SELECT day,cold,sealed,lo,hi,latest FROM audit_blocks WHERE id=?", id).Scan(&b.day, &b.cold, &body, &lo, &hi, &latest); e != nil {
		return nil, e
	}
	frame, e := a.box.Open(nil, nil, body, b.aad())
	if e != nil || len(frame) < 2 {
		return nil, errIntegrity
	}
	n := int(binary.BigEndian.Uint16(frame))
	end := 2 + n*uidSize
	if n == 0 || n > maxBlock || len(frame) <= end {
		return nil, errIntegrity
	}
	b.ids = frame[2:end]
	raw, e := inflate(frame[end:], maxBlockJSON)
	if e != nil || json.Unmarshal(raw, &b.rows) != nil || len(b.rows) != n {
		return nil, errIntegrity
	}
	if end, ok := b.bounds(); !ok || lo != b.rows[0].Seq || hi != b.rows[n-1].Seq || latest != end {
		return nil, errIntegrity
	}
	return b, nil
}

func (b *segment) bounds() (int64, bool) {
	var latest int64
	for i, r := range b.rows {
		if r.Kind != "connection" || r.At/dayMillis != b.day || r.Seq <= 0 || i > 0 && b.rows[i-1].Seq >= r.Seq {
			return 0, false
		}
		latest = max(latest, r.end())
	}
	return latest, true
}
func (a *Archive) saveBlock(tx *sql.Tx, b *segment) error {
	latest, ok := b.bounds()
	if !ok {
		return errIntegrity
	}
	v, e := a.sealBlock(b)
	if e != nil {
		return e
	}
	_, e = tx.Exec("UPDATE audit_blocks SET cold=?,sealed=?,lo=?,hi=?,latest=? WHERE id=?", b.cold, v, b.rows[0].Seq, b.rows[len(b.rows)-1].Seq, latest, b.id)
	return e
}

// A single keyed posting per distinct term in a block replaces the two
// copies per record in v1. Exact matching happens after authentication.
func (a *Archive) indexBlock(tx *sql.Tx, b *segment) error {
	uniq := make(map[[2]string]struct{}, len(b.rows)*3)
	add := func(k, v string) {
		if v != "" {
			uniq[[2]string{k, v}] = struct{}{}
		}
	}
	for _, r := range b.rows {
		r.terms(add)
	}
	// Stay below SQLite's minimum variable limit, even on older builds.
	// Keep postings for 16 consecutive blocks together. This bounds
	// page rewrites as the archive grows; a search considers only
	// sections that overlap its interval (including long sessions).
	const width = 800
	args := make([]any, 2, width+2)
	args[0], args[1] = b.id/sectionWidth, b.id
	flush := func() error {
		if len(args) == 2 {
			return nil
		}
		_, e := tx.Exec("INSERT OR IGNORE INTO audit_terms(section,block,word) VALUES "+values(len(args)-2, "(?1,?2,?)"), args...)
		args = args[:2]
		return e
	}
	m := hmac.New(sha256.New, a.index)
	for term := range uniq {
		args = append(args, token(m, term[0], term[1]))
		if len(args) == cap(args) {
			if e := flush(); e != nil {
				return e
			}
		}
	}
	return flush()
}

func values(n int, row string) string { return strings.Repeat(row+",", n-1) + row }

func freshSegment(tx *sql.Tx, day int64) (*segment, error) {
	b := &segment{day: day, cold: day < time.Now().UnixMilli()/dayMillis}
	res, e := tx.Exec("INSERT INTO audit_blocks(day,cold,sealed) VALUES(?,?,X'')", b.day, b.cold)
	if e != nil {
		return nil, e
	}
	b.id, e = res.LastInsertId()
	return b, e
}

func (a *Archive) appendBlock(tx *sql.Tx, batch string, offset int, rows []Row) error {
	b, e := freshSegment(tx, rows[0].At/dayMillis)
	if e != nil {
		return e
	}
	b.rows = append([]Row(nil), rows...)
	b.ids = make([]byte, 0, len(rows)*uidSize)
	// RETURNING is not ordered, so map the generated keys back by uid.
	idx := make(map[string]int, len(rows))
	for i := 0; i < len(rows); {
		end := min(i+190, len(rows))
		args := make([]any, 0, (end-i)*5)
		for j := i; j < end; j++ {
			r := rows[j]
			id := a.token("row", batch+"/"+strconv.Itoa(offset+j))
			idx[string(id)] = j
			b.ids = append(b.ids, id...)
			args = append(args, id, r.At, r.end(), b.id, r.Held)
		}
		it, e := tx.Query("INSERT INTO records(uid,at,until,kind,sealed,hold) VALUES "+values(end-i, "(?,?,?,'connection',?,?)")+" RETURNING uid,seq", args...)
		if e != nil {
			return e
		}
		for it.Next() {
			var uid []byte
			var seq int64
			if e := it.Scan(&uid, &seq); e != nil {
				it.Close()
				return e
			}
			at, ok := idx[string(uid)]
			if !ok {
				it.Close()
				return errIntegrity
			}
			b.rows[at].Seq = seq
		}
		if e := it.Err(); e != nil {
			it.Close()
			return e
		}
		if e := it.Close(); e != nil {
			return e
		}
		i = end
	}
	if e = a.saveBlock(tx, b); e != nil {
		return e
	}
	return a.indexBlock(tx, b)
}

// Metadata from the sparse index must agree with the authenticated ciphertext.
type member struct {
	seq, at, until int64
	kind, held     string
	uid            []byte
	sealed         any
}

func (m *member) scan(s interface{ Scan(...any) error }) error {
	return s.Scan(&m.seq, &m.uid, &m.sealed, &m.held, &m.at, &m.until, &m.kind)
}
func (m *member) check(r Row) bool {
	return r.Seq == m.seq && m.at == r.At && m.until == r.end() && m.kind == r.Kind && m.held == r.Held
}
func (m *member) read(b *segment) (Row, error) {
	i, ok := slices.BinarySearchFunc(b.rows, m.seq, func(r Row, n int64) int { return cmp.Compare(r.Seq, n) })
	if !ok || !hmac.Equal(m.uid, b.uid(i)) || !m.check(b.rows[i]) {
		return Row{}, errIntegrity
	}
	return b.rows[i], nil
}

const selectMembers = "SELECT seq,uid,sealed,hold,at,until,kind FROM records "
