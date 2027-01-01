package control

import (
	"database/sql"
	"encoding/json"
	"time"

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
	Audit  *auditPluginStatus `json:"audit,omitempty"`
	Items  []pluginItem       `json:"items"`
	Jobs   []pluginJob        `json:"jobs"`
	Plans  []pluginPlan       `json:"plans"`
	Events []pluginEvent      `json:"events"`
}

type auditPluginStatus struct {
	Installed  bool  `json:"installed"`
	Enabled    bool  `json:"enabled"`
	Generation int64 `json:"generation"`
	Version    int64 `json:"version"`
}

func (s *Server) pluginStore() (pluginStoreView, error) {
	var out pluginStoreView
	if p := s.records.policy.Load(); p != nil {
		out.Audit = &auditPluginStatus{p.Installed, p.Enabled, p.Generation, p.Version}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if out.Plans, err = list[pluginPlan](s.db, "SELECT body FROM plugin_plans ORDER BY plugin,node"); err != nil {
		return out, err
	}
	err = s.db.Update(func(tx *sql.Tx) error {
		var e error
		if out.Items, e = s.describePlugins(tx); e != nil {
			return e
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
			job.Host = nil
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
