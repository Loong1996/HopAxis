package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type pluginJob struct {
	spec.PluginCommand
	Plugin  string              `json:"plugin"`
	Digest  string              `json:"sha256"`
	Created time.Time           `json:"created"`
	Status  string              `json:"status"`
	Receipt *spec.PluginReceipt `json:"receipt,omitempty"`
}

type pluginEvent struct {
	At     string `json:"at"`
	Actor  string `json:"actor"`
	Action string `json:"action"`
	Object string `json:"object"`
}

type pluginStoreView struct {
	Items  []pluginItem  `json:"items"`
	Jobs   []pluginJob   `json:"jobs"`
	Plans  []pluginPlan  `json:"plans"`
	Events []pluginEvent `json:"events"`
}

func (s *Server) pluginStore() (pluginStoreView, error) {
	var out pluginStoreView
	s.mu.Lock()
	defer s.mu.Unlock()
	packages, err := list[plugins.Package](s.db, "SELECT body FROM plugin_sources ORDER BY id")
	if err != nil {
		return out, err
	}
	if out.Plans, err = list[pluginPlan](s.db, "SELECT body FROM plugin_plans ORDER BY plugin,node"); err != nil {
		return out, err
	}
	err = s.db.Update(func(tx *sql.Tx) error {
		for _, p := range append([]plugins.Package{plugins.Builtin()}, packages...) {
			item, e := pluginEntry(p)
			if e != nil {
				return e
			}
			current, e := installedPlugin(tx, item.ID)
			if e == nil {
				item.Installed = &current
				item.Enabled = current.Enabled
			} else if !errors.Is(e, sql.ErrNoRows) {
				return e
			}
			out.Items = append(out.Items, item)
		}
		rows, e := tx.Query("SELECT plugin,digest,created,status,command,receipt FROM plugin_jobs ORDER BY rowid DESC LIMIT 100")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var job pluginJob
			var created int64
			var command, receipt []byte
			if e = rows.Scan(&job.Plugin, &job.Digest, &created, &job.Status, &command, &receipt); e != nil {
				return e
			}
			if e = json.Unmarshal(command, &job.PluginCommand); e != nil {
				return e
			}
			if receipt != nil {
				if e = json.Unmarshal(receipt, &job.Receipt); e != nil {
					return e
				}
			}
			job.Created = time.Unix(created, 0).UTC()
			if job.Status == "pending" && !time.Now().Before(job.Expires) {
				job.Status = "expired"
			}
			out.Jobs = append(out.Jobs, job)
		}
		if e = rows.Err(); e != nil {
			return e
		}
		history, e := tx.Query("SELECT at,actor,action,object FROM events WHERE action GLOB 'plugin_*' ORDER BY seq DESC LIMIT 100")
		if e != nil {
			return e
		}
		defer history.Close()
		for history.Next() {
			var event pluginEvent
			if e = history.Scan(&event.At, &event.Actor, &event.Action, &event.Object); e != nil {
				return e
			}
			out.Events = append(out.Events, event)
		}
		return history.Err()
	})
	if out.Jobs == nil {
		out.Jobs = []pluginJob{}
	}
	if out.Events == nil {
		out.Events = []pluginEvent{}
	}
	if out.Plans == nil {
		out.Plans = []pluginPlan{}
	}
	return out, err
}
