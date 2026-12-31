package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Only authenticated reports can renew the management connection. Policy
// intervals do not extend this window, even when a node is idle.
const nodeOfflineAfter = 25 * time.Second

func recentNodeReport(last, now time.Time) bool {
	age := now.Sub(last)
	return age >= 0 && age < nodeOfflineAfter
}

// The restart marker is private storage metadata. Keep the existing
// NodeStatus API schema (and the true last seen time) intact for old SDKs.
type storedNodeStatus struct {
	*spec.NodeStatus
	Channel   bool `json:"management_wss,omitempty"`
	Restarted bool `json:"offline_after_restart,omitempty"`
}

func decodeNodeStatus(st *spec.NodeStatus, enrolled bool, body []byte) error {
	stored := storedNodeStatus{NodeStatus: st}
	if len(body) != 0 {
		if err := json.Unmarshal(body, &stored); err != nil {
			return err
		}
	}
	st.ViaWSS = enrolled && stored.Channel
	st.Enrolled = enrolled
	st.Online = enrolled && !stored.Restarted && st.LastSeen != nil && recentNodeReport(*st.LastSeen, time.Now())
	return nil
}

// Read all statuses in one round trip. The committed catalog determines
// membership and order, including nodes that have never enrolled.
func stateNodes(db persist.DB, nodes []spec.Node) ([]spec.NodeStatus, error) {
	if len(nodes) == 0 {
		return nil, nil
	}
	out := make([]spec.NodeStatus, len(nodes))
	index := make(map[string]int, len(nodes))
	for i, n := range nodes {
		index[n.ID] = i
		out[i].ID = n.ID
	}
	rows, err := db.Query("SELECT id,cert<>'',status FROM nodes")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var id string
	var enrolled bool
	var body sql.RawBytes
	for rows.Next() {
		if err := rows.Scan(&id, &enrolled, &body); err != nil {
			return nil, err
		}
		i, exists := index[id]
		if !exists {
			continue
		}
		if err := decodeNodeStatus(&out[i], enrolled, body); err != nil {
			return nil, err
		}
	}
	return out, rows.Err()
}

func stateUsage(db persist.DB) ([]spec.Usage, error) {
	// Bound the initial allocation to one row per service per day. More
	// rows (multiple entries, transit, retired services) still append in
	// full. A UTC day change between the queries only affects capacity.
	var count int64
	if err := db.QueryRow("SELECT COUNT(*) FROM usage WHERE day>=date('now','-34 days')").Scan(&count); err != nil {
		return nil, err
	}
	rows, err := db.Query("SELECT day,node,role,service,listener,rx,tx,incomplete FROM usage WHERE day>=date('now','-34 days') ORDER BY day DESC")
	if err != nil {
		return nil, err
	}
	return scanStateUsage(rows, count)
}

func stateUsageDay(db persist.DB, day string) ([]spec.Usage, error) {
	rows, err := db.Query("SELECT day,node,role,service,listener,rx,tx,incomplete FROM usage WHERE day=?", day)
	if err != nil {
		return nil, err
	}
	return scanStateUsage(rows, 128)
}

func scanStateUsage(rows *sql.Rows, count int64) ([]spec.Usage, error) {
	defer rows.Close()
	var out []spec.Usage
	var u spec.Usage
	for rows.Next() {
		if err := rows.Scan(&u.Day, &u.NodeID, &u.Role, &u.ServiceID, &u.ListenerID, &u.RX, &u.TX, &u.Incomplete); err != nil {
			return nil, err
		}
		if out == nil {
			out = make([]spec.Usage, 0, min(count, 35*spec.MaxServices))
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

const (
	stateUsageThreshold = 16 * 1024
	stateUsageChunk     = 1024
)

// Only encode fields from the caller's already-authorized view. Split the
// largest array into bounded batches without changing the JSON, including
// field order, escaping and the final newline. No SQL cursor or controller
// lock is held while waiting for a slow client.
func writeLargeState(ctx context.Context, w http.ResponseWriter, data any) bool {
	var usage []spec.Usage
	switch v := data.(type) {
	case spec.State:
		if len(v.Usage) <= stateUsageThreshold {
			return false
		}
		usage, v.Usage = v.Usage, v.Usage[:0]
		data = v
	case dashboardResponse:
		if len(v.Usage) <= stateUsageThreshold {
			return false
		}
		usage, v.Usage = v.Usage, v.Usage[:0]
		data = v
	case staffStateResponse:
		if len(v.Usage) <= stateUsageThreshold {
			return false
		}
		usage, v.Usage = v.Usage, v.Usage[:0]
		data = v
	default:
		return false
	}
	if ctx.Err() != nil {
		return true
	}
	var envelope bytes.Buffer
	if err := json.NewEncoder(&envelope).Encode(data); err != nil {
		write(w, nil, err)
		return true
	}
	// JSON strings escape quotes. If a future schema introduces a second
	// such array or changes this field, fall back before writing any bytes.
	const marker = `"usage":[]`
	body := envelope.Bytes()
	start := bytes.Index(body, []byte(marker))
	if start < 0 || bytes.Contains(body[start+len(marker):], []byte(marker)) {
		return false
	}
	split := start + len(marker) - 1
	send := func(b []byte) bool {
		if ctx.Err() != nil {
			return false
		}
		n, err := w.Write(b)
		return err == nil && n == len(b)
	}
	if !send(body[:split]) {
		return true
	}
	var chunk bytes.Buffer
	enc := json.NewEncoder(&chunk)
	for i := 0; i < len(usage); i += stateUsageChunk {
		chunk.Reset()
		if ctx.Err() != nil || enc.Encode(usage[i:min(i+stateUsageChunk, len(usage))]) != nil {
			return true
		}
		// Replace the batch's opening bracket with the separator between
		// batches. The envelope already supplies both outer brackets.
		b := chunk.Bytes()
		if i == 0 {
			b = b[1:]
		} else {
			b[0] = ','
		}
		if !send(b[:len(b)-2]) { // omit the trailing ']\n'
			return true
		}
	}
	send(body[split:])
	return true
}
