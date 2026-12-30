package node

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const nodeSchema = `CREATE TABLE IF NOT EXISTS outbox (
 seq INTEGER PRIMARY KEY, payload BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS pending (
 day TEXT NOT NULL,role TEXT NOT NULL,service TEXT NOT NULL,listener TEXT NOT NULL,
 rx INTEGER NOT NULL,tx INTEGER NOT NULL,incomplete INTEGER NOT NULL,
 PRIMARY KEY(day,role,service,listener));`

type point struct {
	RX, TX            uint64
	Role, Service, ID string
	Day               string
	Unavailable       bool
	Incomplete        bool `json:",omitempty"`
}
type meter struct {
	business     bool
	lastBusiness time.Time
	previous     map[string]point
	when         time.Time
	names        []string
	rx, tx       uint64
}

func network() (map[string]point, error) {
	data, err := os.ReadFile("/proc/net/dev")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseNetwork(string(data))
}

func parseNetwork(data string) (map[string]point, error) {
	points := map[string]point{}
	for line := range strings.SplitSeq(data, "\n") {
		i := strings.LastIndex(line, ":")
		if i < 0 {
			continue
		}
		iface := strings.TrimSpace(line[:i])
		fields := strings.Fields(line[i+1:])
		if iface == "lo" {
			continue
		}
		if iface == "" || len(fields) < 16 {
			return nil, errors.New("incomplete kernel interface counters")
		}
		rx, e1 := strconv.ParseUint(fields[0], 10, 64)
		tx, e2 := strconv.ParseUint(fields[8], 10, 64)
		if e1 != nil || e2 != nil {
			return nil, errors.New("invalid kernel interface counters")
		}
		points[iface] = point{RX: rx, TX: tx, Role: "host", ID: iface}
	}
	return points, nil
}
func (n *Node) sample() error {
	raw, err := network()
	return n.sampleAt(time.Now().UTC(), raw, err)
}

// A missing interface must not stop accounting for healthy listeners.
func (n *Node) sampleAt(now time.Time, raw map[string]point, networkErr error) error {
	return n.recordSample(now, raw, networkErr, n.driver.Stats())
}

func (n *Node) recordSample(now time.Time, raw map[string]point, networkErr error, counters []spec.Counter) error {
	m := &n.meter
	day := now.Format(time.DateOnly)
	next := map[string]point{}
	m.names = nil
	for iface, c := range raw {
		m.names = append(m.names, iface)
		if len(n.interfaces) == 0 || slices.Contains(n.interfaces, iface) {
			c.Day = day
			next["host/"+iface] = c
		}
	}
	slices.Sort(m.names)
	var missing string
	for _, iface := range n.interfaces {
		if _, ok := raw[iface]; !ok {
			missing = iface
		}
	}
	// Preserve a selected interface's baseline through a temporary read
	// failure. A deliberate change of selection always starts a new series.
	for k, old := range m.previous {
		if old.Role != "host" || (len(n.interfaces) > 0 && !slices.Contains(n.interfaces, old.ID)) {
			continue
		}
		if _, found := next[k]; !found && (networkErr != nil || len(n.interfaces) > 0) {
			old.Unavailable = true
			next[k] = old
		}
	}
	index := map[string]spec.Listener{}
	for _, l := range n.applied.Listeners {
		index[l.ID] = l
	}
	for _, c := range counters {
		key := c.ID + "/" + c.Epoch
		prev, known := m.previous[key]
		if !known && c.Role != "" {
			prev = point{ID: c.ID, Role: c.Role, Service: c.ServiceID}
		} else if !known {
			l, ok := index[c.ID]
			if !ok {
				continue
			}
			prev = point{ID: c.ID, Role: l.Role, Service: l.ServiceID}
		}
		prev.RX, prev.TX = c.RX, c.TX
		prev.Incomplete = c.Incomplete
		prev.Day = day
		next[key] = prev
	}
	var business bool
	var rx, tx uint64
	err := n.db.Update(func(t *sql.Tx) error {
		if maps.Equal(next, m.previous) {
			return nil
		}
		for key, p := range next {
			last, exists := m.previous[key]
			if !exists && p.Role == "host" {
				continue
			}
			if last == p || p.Unavailable {
				continue
			}
			broken := p.RX < last.RX || p.TX < last.TX
			in, out := p.RX-min(p.RX, last.RX), p.TX-min(p.TX, last.TX)
			if p.Role == "host" && !last.Unavailable {
				rx += in
				tx += out
			}
			gap := p.Incomplete || broken || last.Unavailable || (last.Day != "" && last.Day != day && (m.when.IsZero() || now.Sub(m.when) > 15*time.Second))
			// A new listener generation is an explicit identity marker, even
			// at zero. Do not repeat unchanged zeros at the next UTC boundary.
			if exists && in == 0 && out == 0 && !gap {
				continue
			}
			if p.Role != "host" && (in > 0 || out > 0) {
				business = true
			}
			_, e := t.Exec(`INSERT INTO pending VALUES(?,?,?,?,?,?,?) ON CONFLICT(day,role,service,listener)
    DO UPDATE SET rx=rx+excluded.rx,tx=tx+excluded.tx,incomplete=max(incomplete,excluded.incomplete)`, day, p.Role, p.Service, p.ID, in, out, gap)
			if e != nil {
				return e
			}
		}
		return persist.Save(t, "baselines", next)
	})
	if err != nil {
		return errors.Join(err, networkErr)
	}
	if !m.when.IsZero() {
		elapsed := now.Sub(m.when).Seconds()
		if elapsed >= 1 {
			m.rx = uint64(float64(rx) / elapsed)
			m.tx = uint64(float64(tx) / elapsed)
		}
	}
	m.previous, m.when = next, now
	if business {
		m.business, m.lastBusiness = true, now
	}
	if networkErr != nil {
		return networkErr
	}
	if missing != "" {
		return fmt.Errorf("计量网卡 %s 不存在", missing)
	}
	return nil
}

// Keep one immutable unacknowledged batch. While disconnected, new samples
// compact into daily aggregates instead of accumulating one file per poll.
func (n *Node) batch() (*spec.Batch, error) {
	var b spec.Batch
	err := n.db.Update(func(tx *sql.Tx) error {
		var raw []byte
		err := tx.QueryRow("SELECT payload FROM outbox WHERE seq=1").Scan(&raw)
		if err == nil {
			if err = json.Unmarshal(raw, &b); err != nil {
				return err
			}
			if len(b.ID) < 8 || len(b.ID) > 96 || len(b.Usage) == 0 {
				return errors.New("invalid pending usage batch")
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		rows, err := tx.Query("SELECT rowid,day,role,service,listener,rx,tx,incomplete FROM pending ORDER BY rowid LIMIT 2000")
		if err != nil {
			return err
		}
		var end int64
		defer rows.Close()
		for rows.Next() {
			u := spec.Usage{NodeID: n.o.ID}
			if err := rows.Scan(&end, &u.Day, &u.Role, &u.ServiceID, &u.ListenerID, &u.RX, &u.TX, &u.Incomplete); err != nil {
				return err
			}
			b.Usage = append(b.Usage, u)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		if len(b.Usage) == 0 {
			return nil
		}
		b.ID = identity.Random()
		raw, err = json.Marshal(b)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO outbox VALUES(1,?)", raw); err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM pending WHERE rowid<=?", end)
		return err
	})
	if err != nil || b.ID == "" {
		return nil, err
	}
	return &b, nil
}
