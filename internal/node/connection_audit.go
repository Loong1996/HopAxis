package node

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/evidence"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The outbox has its own disk writer. No database or controller I/O runs in
// an accept loop. Lost events are counted even if the queue is saturated.
const auditQueueSchema = `CREATE TABLE IF NOT EXISTS backlog(seq INTEGER PRIMARY KEY AUTOINCREMENT,id TEXT UNIQUE NOT NULL, body TEXT NOT NULL);`

type auditLink struct {
	wire    bool
	lease   spec.AuditLease
	client  *http.Client
	addr    string
	collect bool
	mode    string
}
type auditQueue struct {
	node, stream      string
	seq               uint64
	local             *evidence.Archive
	sent              atomic.Uint64
	saturated, failed atomic.Uint64
	fault             atomic.Bool
	nextSend          time.Time
	lastQuery         string
	reply             *auditLocalReply

	// The writer transfers ownership from buffered to queued only after
	// the SQLite transaction commits. The collector never waits on I/O.
	buffered atomic.Int64
	sink     sync.RWMutex
	paused   bool

	link    atomic.Pointer[auditLink]
	started bool
	db      *persist.Store
	secret  string
	driver  *driver.Manager
	events  chan spec.ConnectionEvent
	lost    atomic.Uint64
	queued  atomic.Int64
	notify  chan struct{}
	stop    context.CancelFunc
	done    chan struct{}
	workers sync.WaitGroup
	lastTry time.Time
}

func (n *Node) closeAuditRecorders() {
	if q := n.recorder; q != nil {
		q.close()
		n.auditPending = n.auditPending || q.queued.Load() > 0
		n.recorder = nil
	}
	if q := n.localRecorder; q != nil {
		q.close()
		n.localRecorder = nil
	}
}

// A change to local collection does not grant the central queue permission
// to collect new events. Keep only its upload worker and outstanding writer
// active until the controller has acknowledged the last pre-change batch.
func (n *Node) auditLink(lease *spec.AuditLease) {
	if !n.negotiated(spec.AuditFeature) || n.o.NoConnectionAudit || n.diverged {
		n.closeAuditRecorders()
		return
	}
	on := n.negotiated(spec.AuditCollect)
	local := lease != nil && lease.Local && (on || lease.Query != nil)
	if !local && n.localRecorder != nil {
		n.localRecorder.close()
		n.localRecorder = nil
	}
	if !on && !local && n.recorder == nil && !n.auditPending {
		return
	}
	mode := "mtls"
	if addr := n.managementSecureAddress(); addr != "" {
		mode, _, _ = strings.Cut(addr, ":")
	} else if n.viaWSS.Load() {
		mode = "wss"
	}
	link := auditLink{client: n.client, addr: n.managementOrigin(), mode: mode, wire: n.negotiated(spec.AuditWireFeature)}
	if lease != nil {
		link.lease = *lease
	}

	central := on && !local
	if central || n.auditPending || n.recorder != nil {
		q := n.openRecorder(&n.recorder, false)
		if q != nil {
			n.auditPending = false
			uplink := link
			uplink.collect = central
			uplink.lease.Query = nil
			if prev := q.link.Load(); lease == nil && prev != nil {
				uplink.lease.LimitKbps = prev.lease.LimitKbps
			}
			q.attach(&uplink)
			// An empty outbox alone does not imply the final in-memory
			// batch has been committed. Never wait for a network ack here.
			if !central && q.buffered.Load() == 0 && q.queued.Load() == 0 {
				q.close()
				n.recorder = nil
			}
		}
	}
	if local {
		if q := n.openRecorder(&n.localRecorder, true); q != nil {
			link.collect = on
			q.attach(&link)
		}
	}
}

func (n *Node) openRecorder(slot **auditQueue, local bool) *auditQueue {
	if *slot == nil {
		*slot = &auditQueue{node: n.o.ID}
	}
	q := *slot
	if q.started {
		return q
	}
	if time.Since(q.lastTry) < 20*time.Second {
		return nil
	}
	q.lastTry = time.Now()
	dir, key := n.o.Driver.DataDir, n.auth.Pair.Key
	var e error
	if local {
		q.local, e = evidence.Open(filepath.Join(dir, "connection-history"), key)
	}
	if e == nil {
		e = q.start(dir, key, n.driver)
	}
	if e != nil {
		log.Print("连接审计存储无法打开，请检查节点磁盘和权限")
		return nil
	}
	return q
}

func (q *auditQueue) attach(l *auditLink) {
	q.sink.Lock()
	old := q.link.Swap(l)
	q.paused = l == nil || !l.collect
	if !q.paused {
		q.driver.RecordConnections(time.Now().Add(60*time.Second), q.submit, l.lease.Services...)
	} else if old != nil && old.collect {
		q.driver.RecordConnections(time.Time{}, nil)
	}
	q.sink.Unlock()
	if l != nil {
		q.wake()
	}
}

func (q *auditQueue) start(dir, key string, m *driver.Manager) error {
	q.stream = identity.Random()
	if q.local == nil {
		db, e := persist.Open(dir, "audit-outbox", auditQueueSchema)
		if e != nil {
			return e
		}
		var total int64
		if e = db.QueryRow("SELECT count(*) FROM backlog").Scan(&total); e != nil {
			db.Close()
			return e
		}
		q.db = db
		q.queued.Store(total)
	}
	q.secret, q.driver = key, m
	q.events = make(chan spec.ConnectionEvent, 8192)
	q.notify = make(chan struct{}, 1)
	q.done = make(chan struct{})
	q.started = true
	ctx, stop := context.WithCancel(context.Background())
	q.stop = stop
	q.workers.Go(q.write)
	q.workers.Go(func() { q.send(ctx) })
	return nil
}
func (q *auditQueue) close() {
	if !q.started {
		return
	}
	q.attach(nil)
	q.stop()
	close(q.done)
	q.workers.Wait()
	q.started = false
	if q.local != nil {
		q.local.Close()
	} else {
		q.db.Close()
	}
}
func (q *auditQueue) submit(e spec.ConnectionEvent) {
	q.sink.RLock()
	defer q.sink.RUnlock()
	if q.paused {
		return
	}
	q.buffered.Add(1)
	select {
	case q.events <- e:
	default:
		q.lost.Add(1)
	}
}
func (q *auditQueue) wake() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}
func (q *auditQueue) flush(rows []spec.ConnectionEvent) {
	mem, full, disk := q.lost.Swap(0), q.saturated.Swap(0), q.failed.Swap(0)
	lost := mem + full + disk
	if len(rows) == 0 && lost == 0 {
		return
	}
	if q.queued.Load() >= 1024 {
		q.lost.Add(mem)
		q.failed.Add(disk)
		q.saturated.Add(full + uint64(len(rows)))
		return
	}
	data := spec.AuditUpload{Batch: identity.Random(), Events: rows, Lost: lost, First: q.seq + 1, Stream: q.stream}
	if lost > 0 {
		data.Causes = map[string]uint64{"memory": mem, "backlog": full, "disk": disk}
	}
	if q.local != nil {
		err := q.writeLocal(data)
		q.fault.Store(err != nil)
		if err != nil {
			q.failed.Add(disk + uint64(len(rows)))
			q.lost.Add(mem)
			q.saturated.Add(full)
		} else {
			q.seq += uint64(len(rows))
			q.buffered.Add(-int64(lost) - int64(len(rows)))
		}
		return
	}
	var body []byte
	var e error
	if link := q.link.Load(); link != nil && link.wire {
		if len(rows) > 0 {
			data.OldestMS = rows[0].At
		}
		data.Mode = link.mode
		body, e = spec.EncodeAuditUpload(data)
	} else {
		body, e = json.Marshal(data)
	}
	var sealed string
	if e == nil {
		sealed, e = identity.SealMaterial(q.secret, "log/"+data.Batch, string(body))
	}
	if e == nil {
		q.queued.Add(1)
		_, e = q.db.Exec("INSERT INTO backlog(id,body) VALUES(?,?)", data.Batch, sealed)
		if e != nil {
			q.queued.Add(-1)
		}
	}
	q.fault.Store(e != nil)
	if e != nil {
		q.failed.Add(disk + uint64(len(rows)))
		q.lost.Add(mem)
		q.saturated.Add(full)
		return
	}
	q.seq += uint64(len(rows))
	q.buffered.Add(-int64(lost) - int64(len(rows)))
	q.wake()
}
func (q *auditQueue) write() {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	tickStart := time.Now()
	rows := make([]spec.ConnectionEvent, 0, 256)
	for {
		select {
		case <-q.done:
			for len(q.events) > 0 {
				rows = append(rows, <-q.events)
				if len(rows) == cap(rows) {
					q.flush(rows)
					rows = rows[:0]
				}
			}
			q.flush(rows)
			return
		case row := <-q.events:
			rows = append(rows, row)
			if len(rows) < cap(rows) && !(len(rows) >= 64 && len(q.events) == 0 && q.queued.Load() == 0 && time.Since(tickStart) > 180*time.Millisecond) {
				continue
			}
		case <-ticker.C:
		}
		q.flush(rows)
		tickStart = time.Now()
		rows = rows[:0]
	}
}
func (q *auditQueue) send(ctx context.Context) {
	var retry, last, prune time.Time
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-q.notify:
		}
		for ctx.Err() == nil {
			link := q.link.Load()
			if link != nil && q.local != nil {
				if task := link.lease.Query; task != nil && q.lastQuery != task.ID && task.Deadline > time.Now().UnixMilli() {
					if q.queryLocal(ctx, link, task) == nil {
						q.lastQuery = task.ID
						q.reply = nil
					}
				} else {
					q.reply = nil
				}
				if time.Since(prune) >= time.Minute && link.lease.Months >= 1 {
					more, e := q.local.Prune(localCutoff(time.Now(), link.lease.Months))
					if e != nil {
						q.fault.Store(true)
					}
					if !more {
						prune = time.Now()
					}
				}
			}
			if link == nil || time.Now().Before(retry) || q.queued.Load() == 0 && (!link.collect || time.Since(last) < 15*time.Second) {
				break
			}
			if err := q.post(ctx, link); err != nil {
				if ctx.Err() != nil {
					return
				}
				if time.Now().After(retry.Add(30 * time.Second)) {
					log.Print("连接审计待补报，请检查管理链路及队列")
				}
				retry = time.Now().Add(3 * time.Second)
				break
			}
			last = time.Now()
		}
	}
}
func (q *auditQueue) post(ctx context.Context, l *auditLink) error {
	var id, v string
	var encoded []byte
	var b spec.AuditUpload
	if q.local != nil {
		summary, err := q.local.Summary()
		if err != nil {
			return err
		}
		b.Local, b.LocalBytes, b.LocalCount = true, summary.Bytes, summary.Total
	} else {
		err := q.db.QueryRow("SELECT id,body FROM backlog ORDER BY seq LIMIT 1").Scan(&id, &v)
		if err == nil {
			plain, e := identity.OpenMaterial(q.secret, "log/"+id, v)
			if e != nil {
				return errors.New("审计队列无法校验")
			}
			if strings.HasPrefix(plain, "HAX2") {
				if l.wire {
					encoded = []byte(plain)
					b.Batch = id
				} else {
					b, e = spec.DecodeAuditUpload([]byte(plain))
				}
			} else {
				e = json.Unmarshal([]byte(plain), &b)
			}
			if e != nil || b.Batch != id {
				return errors.New("审计队列批次无法校验")
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	b.Queued = int(q.queued.Load())
	b.Mode = l.mode
	var raw []byte
	var err error
	mime := "application/json"
	if l.wire {
		b.Sent = q.sent.Load()
		b.Fault = q.fault.Load()
		if len(b.Events) > 0 {
			b.OldestMS = b.Events[0].At
		}
		if encoded != nil {
			raw = encoded
		} else {
			raw, err = spec.EncodeAuditUpload(b)
		}
		mime = spec.AuditBinaryType
	} else {
		raw, err = json.Marshal(spec.AuditUpload{Batch: b.Batch, Events: b.Events, Lost: b.Lost, Mode: b.Mode, Queued: b.Queued})
	}
	if err != nil {
		return err
	}
	if err = q.throttle(ctx, l, len(raw)); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", l.addr+spec.AuditPath, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mime)
	if encoded != nil {
		req.Header.Set("X-HopAxis-Queue", strconv.Itoa(b.Queued))
		req.Header.Set("X-HopAxis-Bytes", strconv.FormatUint(b.Sent, 10))
		req.Header.Set("X-HopAxis-Mode", l.mode)
		if b.Fault {
			req.Header.Set("X-HopAxis-Fault", "1")
		}
	}
	q.sent.Add(uint64(len(raw)))
	res, err := l.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var ack spec.AuditAck
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 2048)).Decode(&ack) != nil || ack.Received != id {
		return errors.New("审计回执不一致")
	}
	if !ack.Enabled && l.collect {
		q.sink.Lock()
		if q.link.Load() == l {
			q.paused = true
			q.driver.RecordConnections(time.Time{}, nil)
		}
		q.sink.Unlock()
	}
	if id != "" {
		if _, err := q.db.Exec("DELETE FROM backlog WHERE id=?", id); err != nil {
			return err
		}
		q.queued.Add(-1)
	}
	return nil
}
