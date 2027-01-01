package node

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/evidence"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func localCutoff(now time.Time, months int) int64 {
	now = now.UTC()
	last := time.Date(now.Year(), now.Month()-time.Month(months)+1, 0, now.Hour(), now.Minute(), now.Second(), now.Nanosecond(), time.UTC)
	return last.AddDate(0, 0, min(0, now.Day()-last.Day())).UnixMilli()
}

// Only the uploader waits for credit. Forwarding and disk writes stay independent.
func (q *auditQueue) throttle(ctx context.Context, l *auditLink, n int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.lease.LimitKbps <= 0 {
		return nil
	}
	if delay := time.Until(q.nextSend); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	q.nextSend = time.Now().Add(time.Second * time.Duration(n) * 8 / (time.Duration(l.lease.LimitKbps) * 1000))
	return nil
}
func (q *auditQueue) writeLocal(b spec.AuditUpload) error {
	now := time.Now().UnixMilli()
	rows := make([]evidence.Row, 0, len(b.Events)+1)
	for i := range b.Events {
		v := &b.Events[i]
		rows = append(rows, evidence.Row{Node: q.node, At: v.Start, Until: v.At, Received: now, Kind: "connection", Event: v, Revision: v.Revision})
	}
	if b.Lost != 0 {
		rows = append(rows, evidence.Row{Kind: "gap", Node: q.node, At: now, Received: now, Lost: b.Lost, Note: "本地审计缓冲或写盘失败"})
	}
	raw, e := json.Marshal(b)
	if e != nil {
		return e
	}
	return q.local.Append("local/"+b.Batch, raw, rows)
}

// The controller serializes local operations. Retain only a fingerprint and
// outcome of its latest mutation across restarts. Neither the filter, the case
// number nor the decoded search results belong in the receipt journal.
const localReceiptKey = "node/audit-receipt-v1"

type auditLocalReceipt struct {
	ID      string
	Request [32]byte
	Failed  bool
}
type auditLocalReply struct {
	request [32]byte
	payload []byte
}

func (q *auditQueue) localMutation(job *spec.AuditRead, key [32]byte) (bool, error) {
	var previous auditLocalReceipt
	e := persist.Load(q.local, localReceiptKey, &previous)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return false, e
	}
	if previous.ID == job.ID {
		if previous.Request != key {
			return false, errors.New("conflicting local audit task")
		}
		return previous.Failed, nil
	}
	// Persist an unsuccessful intent first. If the process stops between
	// SQLite operations, never replay a destructive command blindly.
	next := auditLocalReceipt{ID: job.ID, Request: key, Failed: true}
	if e = persist.Save(q.local, localReceiptKey, next); e != nil {
		return false, e
	}
	if job.Action == "purge" {
		e = q.local.Purge()
	} else {
		e = q.local.Hold(job.IDs, job.Ref, job.Action == "release")
	}
	if e != nil {
		return true, nil
	}
	next.Failed = false
	return false, persist.Save(q.local, localReceiptKey, next)
}

func (q *auditQueue) localReply(link *auditLink, job *spec.AuditRead) ([]byte, error) {
	raw, e := json.Marshal(job)
	if e != nil {
		return nil, e
	}
	key := sha256.Sum256(raw)
	if q.reply != nil && q.reply.request == key {
		return q.reply.payload, nil
	}
	var rows []evidence.Row
	failed := false
	switch job.Action {
	case "search", "export":
		var f evidence.Filter
		if json.Unmarshal(job.Filter, &f) != nil || f.Validate() != nil || f.Node != q.node {
			return nil, errors.New("invalid audit filter")
		}
		limit := 101
		if job.Action == "export" {
			limit = 5001
		}
		rows, e = q.local.Search(f, limit)
		failed = e != nil
	case "hold", "release", "purge":
		if job.Action == "purge" && (link.collect || q.buffered.Load() != 0) {
			return nil, errors.New("stop local capture first")
		}
		failed, e = q.localMutation(job, key)
		if e != nil {
			return nil, e
		}
	default:
		return nil, errors.New("unknown audit request")
	}
	payload, e := json.Marshal(map[string]any{"id": job.ID, "rows": rows, "failed": failed})
	if e != nil {
		return nil, e
	}
	if len(payload) > 8<<20 {
		payload, _ = json.Marshal(map[string]any{"id": job.ID, "failed": true})
	}
	q.reply = &auditLocalReply{request: key, payload: payload}
	return payload, nil
}

// The node initiates every exchange. Local history has no listening socket.
func (q *auditQueue) queryLocal(ctx context.Context, link *auditLink, job *spec.AuditRead) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if job.ID == "" || time.Now().UnixMilli() >= job.Deadline {
		return errors.New("expired audit request")
	}
	payload, e := q.localReply(link, job)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithDeadline(ctx, time.UnixMilli(job.Deadline))
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "POST", link.addr+spec.AuditReadPath, bytes.NewReader(payload))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	q.sent.Add(uint64(len(payload)))
	res, e := link.client.Do(req)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 2048))
	if res.StatusCode != 200 {
		return errors.New("audit query response declined")
	}
	return nil
}
