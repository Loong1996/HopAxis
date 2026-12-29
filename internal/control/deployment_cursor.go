package control

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Keep the previous and proposed snapshots immutable while dispatching a large
// change. Only this compact cursor and the affected Node assignment advance on
// each acknowledgement. The cursor is authoritative, including after restart.
type rolloutCursor struct {
	ID        string
	Revision  int64
	Status    string
	Completed int
	Error     string
	Length    int
	UpdatedAt time.Time
}

func (d *deployment) persistProgress(tx *sql.Tx) error {
	if !d.indexed {
		if err := persist.Save(tx, "deployment", d); err != nil {
			return err
		}
		if len(d.Job.Nodes) < 4 && len(d.Next.Plan.Listeners)+len(d.Previous.Plan.Listeners) < 256 {
			return nil
		}
		d.indexed = true
	}
	j := d.Job
	return persist.Save(tx, "deployment-progress", rolloutCursor{j.ID, j.Revision, j.Status, j.Completed, j.Error, len(j.Nodes), j.UpdatedAt})
}

func resumeProgress(initial deployment, h rolloutCursor) (deployment, error) {
	j := &initial.Job
	if j.ID != h.ID || j.Revision != h.Revision || h.Completed < 0 || h.Completed >= h.Length || h.Length > len(j.Nodes) {
		return deployment{}, errors.New("变更进度与目录不匹配，拒绝继续下发")
	}
	if j.Status == "pending" && h.Status == "rolling_back" {
		j.Completed = h.Length - 1
		initial.rollback(h.Error)
	}
	if j.Status != h.Status || len(j.Nodes) != h.Length || h.UpdatedAt.Before(j.UpdatedAt) {
		return deployment{}, errors.New("变更进度无效")
	}
	j.Completed, j.Error, j.UpdatedAt = h.Completed, h.Error, h.UpdatedAt
	initial.indexed = true
	return initial, nil
}

func loadDeployment(db persist.DB, cache **deployment) (deployment, error) {
	var cursor rolloutCursor
	err := persist.Load(db, "deployment-progress", &cursor)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return deployment{}, err
	}
	if err == nil && cache != nil && *cache != nil && (*cache).Job.ID == cursor.ID && (*cache).Job.Revision == cursor.Revision {
		return resumeProgress(**cache, cursor)
	}
	var d deployment
	e := persist.Load(db, "deployment", &d)
	if errors.Is(e, sql.ErrNoRows) && err != nil {
		if cache != nil {
			*cache = nil
		}
		return deployment{}, nil
	}
	if e != nil {
		return deployment{}, fmt.Errorf("无法读取变更快照: %w", e)
	}
	if err != nil {
		return d, nil
	}
	if cache != nil {
		*cache = &d
	}
	return resumeProgress(d, cursor)
}

// Public job lists should not rewrite megabytes of plan details per heartbeat.
// The complete change set stays in the preview and committed version history.
func jobSummary(j spec.Job) spec.Job {
	const maxLines = 100
	if len(j.Changes) > maxLines {
		omitted := len(j.Changes) - maxLines
		j.Changes = append(j.Changes[:maxLines:maxLines], fmt.Sprintf("另有 %d 项变更，完整内容见预览或配置历史", omitted))
	}
	return j
}
