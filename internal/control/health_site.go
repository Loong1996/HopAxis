package control

import (
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Recheck the committed catalog and last confirmed assignment on create,
// dispatch, redelivery, and acceptance. Never dispatch against a pending plan.
func managedHealthAllowed(tx *sql.Tx, node string, c healthCheckSpec) (bool, error) {
	activeJob, e := active(tx)
	if e != nil || activeJob.Job.ID != "" {
		return false, e
	}
	cur, e := current(tx)
	if e != nil {
		return false, e
	}
	st, e := status(tx, node)
	if e != nil || !st.Enrolled || !st.Online || st.Diverged || st.Error != "" {
		return false, e
	}
	i := slices.IndexFunc(cur.Catalog.Services, func(v spec.Service) bool { return v.ID == c.Managed })
	if i < 0 {
		return false, nil
	}
	svc := cur.Catalog.Services[i]
	if svc.Disabled || svc.Self != nil || svc.Owner != "" || svc.GrantQuota != nil || svc.SharedQuota != nil || svc.Targets != nil || dnsPaused(svc, st, time.Now()) {
		return false, nil
	}
	a, e := read[spec.Assignment](tx, "SELECT body FROM assignments WHERE id=?", node)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	for _, l := range cur.Plan.Listeners {
		if l.ManagedSite(node, svc.ID, c.Endpoint) && dnsApplied(l, a, st) &&
			slices.ContainsFunc(a.Listeners, func(v spec.Listener) bool {
				return v.ID == l.ID && v.Target == l.Target && v.ManagedSite(node, svc.ID, c.Endpoint)
			}) {
			return true, nil
		}
	}
	return false, nil
}
