// Package evidence stores private connection records in a dedicated SQLite
// archive. The same API can address a separate mTLS storage service.
package evidence

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type Path struct {
	Entry        string   `json:"entry"`
	Public       string   `json:"public"`
	Service      string   `json:"service"`
	Label        string   `json:"label"`
	Account      string   `json:"account,omitempty"`
	Subscription string   `json:"subscription,omitempty"`
	Plan         string   `json:"plan,omitempty"`
	Template     string   `json:"template,omitempty"`
	Target       string   `json:"target"`
	IX           string   `json:"ix,omitempty"`
	Protocol     string   `json:"protocol,omitempty"`
	IXEndpoint   string   `json:"ix_endpoint,omitempty"`
	Mapping      string   `json:"mapping,omitempty"`
	Fronts       []string `json:"fronts,omitempty"`
}
type Row struct {
	Seq      int64                 `json:"seq,omitempty"`
	Kind     string                `json:"kind"`
	At       int64                 `json:"at_ms"`
	Received int64                 `json:"received_ms"`
	Until    int64                 `json:"until_ms,omitempty"`
	Node     string                `json:"node,omitempty"`
	Role     string                `json:"role,omitempty"`
	Driver   string                `json:"driver,omitempty"`
	Revision int64                 `json:"revision,omitempty"`
	Event    *spec.ConnectionEvent `json:"connection,omitempty"`
	Paths    []Path                `json:"paths,omitempty"`
	Actor    string                `json:"actor,omitempty"`
	Action   string                `json:"action,omitempty"`
	Object   string                `json:"object,omitempty"`
	Note     string                `json:"note,omitempty"`
	Lost     uint64                `json:"lost,omitempty"`
	Held     string                `json:"held,omitempty"`
}
type Filter struct {
	LegSide  string `json:"leg_side,omitempty"`
	LegFrom  string `json:"leg_from,omitempty"`
	LegTo    string `json:"leg_to,omitempty"`
	From     int64  `json:"from"`
	Until    int64  `json:"until"`
	Before   int64  `json:"before,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Node     string `json:"node,omitempty"`
	Account  string `json:"account,omitempty"`
	Service  string `json:"service,omitempty"`
	Session  string `json:"session,omitempty"`
	IP       string `json:"ip,omitempty"`
	Port     int    `json:"port,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Phase    string `json:"phase,omitempty"`
	IX       string `json:"ix,omitempty"`
	Case     string `json:"case,omitempty"`
	Actor    string `json:"actor,omitempty"`
	Action   string `json:"action,omitempty"`
}
type Archive struct {
	*persist.Store
	box    cipher.AEAD
	index  []byte
	reader *sql.DB
	file   string
	remote *remoteArchive
}
type Summary struct {
	Total     int64 `json:"total"`
	Held      int64 `json:"held"`
	Earliest  int64 `json:"earliest"`
	Latest    int64 `json:"latest"`
	Gaps      int64 `json:"gaps"`
	Bytes     int64 `json:"bytes"`
	FileBytes int64 `json:"file_bytes"`
	HotBytes  int64 `json:"hot_bytes"`
	ColdBytes int64 `json:"cold_bytes"`
}

const schema = `
CREATE TABLE IF NOT EXISTS records(
 seq INTEGER PRIMARY KEY AUTOINCREMENT, uid BLOB UNIQUE NOT NULL, at INTEGER NOT NULL,
 until INTEGER NOT NULL, kind TEXT NOT NULL, sealed BLOB NOT NULL, hold TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS chronology ON records(at);
CREATE INDEX IF NOT EXISTS category ON records(kind,seq);
CREATE INDEX IF NOT EXISTS retained ON records(hold,until);
CREATE TABLE IF NOT EXISTS terms(word BLOB NOT NULL, record INTEGER NOT NULL REFERENCES records(seq) ON DELETE CASCADE,
 PRIMARY KEY(word,record)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS references_to_records ON terms(record);
CREATE TABLE IF NOT EXISTS batches(uid BLOB PRIMARY KEY, digest BLOB NOT NULL, at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS batches_at ON batches(at);
`

func Open(dir, root string) (*Archive, error) {
	if root == "" {
		return nil, errors.New("缺少本机审计密钥")
	}
	k, e := hkdf.Key(sha256.New, []byte(root), nil, "HopAxis audit archive v1", 64)
	if e != nil {
		return nil, e
	}
	block, e := aes.NewCipher(k[:32])
	if e != nil {
		return nil, e
	}
	clear(k[:32])
	box, e := cipher.NewGCMWithRandomNonce(block)
	if e != nil {
		return nil, e
	}
	db, e := persist.Open(dir, "audit", schema)
	if e != nil {
		return nil, e
	}
	a := &Archive{Store: db, box: box, index: k[32:]}
	var fingerprint string
	e = persist.Load(db, "key-id", &fingerprint)
	id := hex.EncodeToString(a.token("archive", "key"))
	if errors.Is(e, sql.ErrNoRows) {
		e = persist.Save(db, "key-id", id)
	} else if e == nil && !identity.Matches(fingerprint, id) {
		e = errors.New("审计库与控制器身份不一致")
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	// Only the dedicated writer stores the small per-statement rollback
	// journal in memory. The WAL remains synchronous=FULL on disk. Keep
	// export sorts on separate, read-only connections.
	if _, e = db.Exec(blockSchema + "PRAGMA temp_store=MEMORY; PRAGMA cache_size=-16384"); e != nil {
		db.Close()
		return nil, e
	}
	a.file, e = filepath.Abs(filepath.Join(dir, "audit.db"))
	if e == nil {
		u := url.URL{Scheme: "file", Path: a.file}
		a.reader, e = sql.Open("sqlite", u.String()+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)")
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	a.reader.SetMaxOpenConns(2)
	return a, nil
}

func (a *Archive) Close() error {
	if a.remote != nil {
		a.remote.client.CloseIdleConnections()
		return nil
	}
	return errors.Join(a.reader.Close(), a.Store.Close())
}

func (a *Archive) token(k, v string) []byte {
	return token(hmac.New(sha256.New, a.index), k, v)
}
func token(m hash.Hash, k, v string) []byte {
	m.Reset()
	m.Write([]byte(k + "\x00" + v))
	return m.Sum(nil)[:uidSize]
}

const openEnd int64 = 253402300799999

func (r Row) end() int64 {
	if r.Kind == "lease" && r.Until == 0 {
		return openEnd
	}
	return max(r.At, r.Until)
}
func legKey(source, dest string) string {
	s, e := netip.ParseAddrPort(source)
	if e != nil || s.Addr().IsUnspecified() {
		return ""
	}
	d, e := netip.ParseAddrPort(dest)
	if e != nil || d.Addr().IsUnspecified() {
		return ""
	}
	return netip.AddrPortFrom(s.Addr().Unmap(), s.Port()).String() + ">" + netip.AddrPortFrom(d.Addr().Unmap(), d.Port()).String()
}
func (r Row) terms(add func(string, string)) {
	endpoint := func(x string) {
		h, p, e := net.SplitHostPort(x)
		if e != nil {
			return
		}
		if ip, e := netip.ParseAddr(h); e == nil {
			add("ip", ip.Unmap().String())
		}
		add("port", p)
	}
	add("node", r.Node)
	add("actor", r.Actor)
	add("action", r.Action)
	if v := r.Event; v != nil {
		add("session", v.Session)
		add("proto", v.Protocol)
		add("phase", v.Phase)
		add("incoming", legKey(v.Peer, v.Local))
		add("outgoing", legKey(v.Outbound, v.Remote))
		for _, x := range []string{v.Local, v.Peer, v.Declared, v.Outbound, v.Remote} {
			endpoint(x)
		}
	}
	for _, p := range r.Paths {
		add("node", p.Entry)
		add("account", p.Account)
		add("service", p.Service)
		if r.Kind == "lease" {
			add("proto", p.Protocol)
			if p.Protocol == "both" {
				add("proto", "tcp")
				add("proto", "udp")
			}
		}
		add("ix", p.IX)
		add("ix", p.Mapping)
		endpoint(p.Public)
		endpoint(p.Target)
		endpoint(p.IXEndpoint)
		for _, ip := range p.Fronts {
			add("ip", ip)
		}
	}
}
func (a *Archive) seal(id []byte, r Row) ([]byte, error) {
	r.Seq = 0
	raw, e := json.Marshal(r)
	if e != nil {
		return nil, e
	}
	return a.box.Seal(nil, nil, raw, id), nil
}
func (a *Archive) decode(id, body []byte, seq int64, held string) (r Row, e error) {
	raw, e := a.box.Open(nil, nil, body, id)
	if e != nil {
		return r, e
	}
	if e = json.Unmarshal(raw, &r); e != nil {
		return r, e
	}
	if r.Held != held {
		return r, errors.New("审计保全状态无法校验")
	}
	r.Seq = seq
	return r, nil
}

// Batch receipt, encrypted rows and search terms commit together. The
// digest covers original Node facts, never a later attribution projection.
func (a *Archive) Append(batch string, payload []byte, rows []Row) error {
	if len(rows) == 0 {
		return nil
	}
	digest := sha256.Sum256(payload)
	if a.remote != nil {
		return a.remote.call("append", operation{Key: batch, Digest: digest[:], Rows: rows}, nil)
	}
	return a.Update(func(tx *sql.Tx) error { return a.appendDigest(tx, batch, digest[:], rows) })
}
func (a *Archive) appendTx(tx *sql.Tx, batch string, payload []byte, rows []Row) error {
	digest := sha256.Sum256(payload)
	return a.appendDigest(tx, batch, digest[:], rows)
}

func (a *Archive) appendDigest(tx *sql.Tx, batch string, digest []byte, rows []Row) error {
	if len(rows) == 0 {
		return nil
	}
	uid := a.token("batch", batch)
	res, e := tx.Exec("INSERT OR IGNORE INTO batches VALUES(?,?,?)", uid, digest, time.Now().UnixMilli())
	if e != nil {
		return e
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var old []byte
		if e := tx.QueryRow("SELECT digest FROM batches WHERE uid=?", uid).Scan(&old); e != nil {
			return e
		}
		if !hmac.Equal(old, digest) {
			return errConflict
		}
		return nil
	}
	insert, e := tx.Prepare("INSERT OR IGNORE INTO terms VALUES(?,?)")
	if e != nil {
		return e
	}
	defer insert.Close()
	for i := 0; i < len(rows); {
		r := rows[i]
		if r.Kind == "connection" {
			end := i + 1
			for end < len(rows) && end-i < maxBlock && rows[end].Kind == "connection" && rows[end].At/dayMillis == r.At/dayMillis {
				end++
			}
			if e := a.appendBlock(tx, batch, i, rows[i:end]); e != nil {
				return e
			}
			i = end
			continue
		}
		id := a.token("row", batch+"/"+strconv.Itoa(i))
		i++
		raw, err := a.seal(id, r)
		if err != nil {
			return err
		}
		res, err := tx.Exec("INSERT INTO records(uid,at,until,kind,sealed,hold) VALUES(?,?,?,?,?,?)", id, r.At, r.end(), r.Kind, raw, r.Held)
		if err != nil {
			return err
		}
		seq, err := res.LastInsertId()
		if err != nil {
			return err
		}
		r.terms(func(k, v string) {
			if v != "" && err == nil {
				_, err = insert.Exec(a.token(k, v), seq)
			}
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (f Filter) Validate() error {
	if f.LegFrom != "" || f.LegTo != "" || f.LegSide != "" {
		if (f.LegSide != "incoming" && f.LegSide != "outgoing") || (f.Protocol != "tcp" && f.Protocol != "udp") || legKey(f.LegFrom, f.LegTo) == "" {
			return errors.New("相邻连接需要有效的两端地址、端口与协议")
		}
	}
	if f.From <= 0 || f.Until <= f.From || f.Until-f.From > 366*24*60*60*1000 || f.Before < 0 || f.Port < 0 || f.Port > 65535 {
		return errors.New("查询时间范围须在 366 天内，端口为 1–65535")
	}
	if f.IP != "" {
		if ip, e := netip.ParseAddr(f.IP); e != nil || ip.Zone() != "" {
			return errors.New("请填写单个 IP")
		}
	}
	for _, v := range []string{f.Node, f.IX, f.Account, f.Service, f.Session, f.Protocol, f.Kind, f.Phase, f.Case, f.Actor, f.Action} {
		if len(v) > 160 {
			return errors.New("查询字段过长")
		}
	}
	return nil
}

// Reconcile a committed route snapshot. Unchanged bindings retain their
// original start time. Closing the old interval and creating its successor
// is one transaction, including the durable version cursor.
func (a *Archive) Bindings(epoch string, revision, at int64, paths []Path) error {
	if a.remote != nil {
		return a.remote.call("bindings", operation{Key: epoch, Seq: revision, At: at, Paths: paths}, nil)
	}
	return a.Update(func(tx *sql.Tx) error {
		idFor := func(p Path) string {
			b, _ := json.Marshal(p)
			return string(b)
		}
		wanted := map[string]bool{}
		for _, p := range paths {
			wanted[idFor(p)] = true
		}
		it, e := tx.Query("SELECT seq,uid,sealed,hold FROM records WHERE kind='lease' AND until=?", openEnd)
		if e != nil {
			return e
		}
		type stale struct {
			seq      int64
			id, body []byte
		}
		var old []stale
		for it.Next() {
			var id, body []byte
			var held string
			var seq int64
			if e = it.Scan(&seq, &id, &body, &held); e != nil {
				it.Close()
				return e
			}
			r, e := a.decode(id, body, seq, held)
			if e != nil || len(r.Paths) != 1 {
				it.Close()
				return errors.New("端口归属记录校验失败")
			}
			k := idFor(r.Paths[0])
			if wanted[k] {
				delete(wanted, k)
				continue
			}
			r.Until = max(at, r.At)
			b, e := a.seal(id, r)
			if e != nil {
				it.Close()
				return e
			}
			old = append(old, stale{seq, id, b})
		}
		if e := it.Err(); e != nil {
			return e
		}
		if e := it.Close(); e != nil {
			return e
		}
		for _, v := range old {
			if _, e := tx.Exec("UPDATE records SET until=max(at,?),sealed=? WHERE seq=?", at, v.body, v.seq); e != nil {
				return e
			}
		}
		rows := make([]Row, 0, len(wanted))
		for _, p := range paths {
			if k := idFor(p); wanted[k] {
				rows = append(rows, Row{Kind: "lease", At: at, Revision: revision, Received: time.Now().UnixMilli(), Node: p.Entry, Paths: []Path{p}})
				delete(wanted, k)
			}
		}
		if e := a.appendTx(tx, "bindings/"+epoch+"/"+strconv.FormatInt(revision, 10), []byte(epoch), rows); e != nil {
			return e
		}
		return persist.Save(tx, "revision/"+epoch, revision)
	})
}

func (a *Archive) Cursor(key string, seq int64, rows []Row) error {
	if a.remote != nil {
		return a.remote.call("cursor", operation{Key: key, Seq: seq, Rows: rows}, nil)
	}
	return a.Update(func(tx *sql.Tx) error {
		b, _ := json.Marshal(rows)
		if e := a.appendTx(tx, key+"/"+strconv.FormatInt(seq, 10), b, rows); e != nil {
			return e
		}
		return persist.Save(tx, key, seq)
	})
}

func (a *Archive) LoadCursor(key string, dst *int64) error {
	if a.remote != nil {
		return a.remote.call("load", operation{Key: key}, dst)
	}
	return persist.Load(a, key, dst)
}
