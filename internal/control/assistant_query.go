package control

import (
	"context"
	"database/sql"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func (s *Server) assistantQuery(ctx context.Context, q assistant.Query) (assistant.Report, error) {
	return s.assistantSnapshot(ctx, q, nil)
}

// Query in a single read transaction and release the controller's only
// connection before formatting or contacting any inference endpoint.
func (s *Server) assistantSnapshot(ctx context.Context, q assistant.Query, locations *assistantLocations) (assistant.Report, error) {
	var out assistant.Report
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	out.At = time.Now().UTC()
	all := q.Topic == assistant.Overview
	if all || q.Topic == assistant.Nodes || q.Topic == assistant.Routes || q.Topic == assistant.Health || q.Topic == assistant.Quota {
		cur, err := current(tx)
		if err != nil {
			return out, err
		}
		out.Revision = cur.Revision
		switch q.Topic {
		case assistant.Health:
			out.Health, err = assistantHealth(tx, cur, locations)
			return out, err
		case assistant.Quota:
			out.Quota, err = assistantQuota(tx, cur, out.At, locations)
			return out, err
		}
		if all || q.Topic == assistant.Nodes {
			n := &assistant.NodeCounts{Total: len(cur.Catalog.Nodes)}
			for _, node := range cur.Catalog.Nodes {
				st, err := status(tx, node.ID)
				if err != nil {
					return out, err
				}
				switch {
				case !st.Enrolled:
					n.Unenrolled++
				case !st.Online:
					n.Offline++
				default:
					n.Online++
					if assistantHasErrors(st) {
						n.Errors++
						if st.Error != "" {
							n.NodeErrors++
						}
						if st.MeterError != "" {
							n.MeterErrors++
						}
						if st.Diverged {
							n.Diverged++
						}
						if st.Limits != nil && st.Limits.Error != "" {
							n.LimitErrors++
						}
					}
					if st.Limits != nil && (st.Limits.UploadLimited || st.Limits.DownloadLimited) {
						n.Limited++
					}
				}
			}
			out.Nodes = n
		}
		if all || q.Topic == assistant.Routes {
			v := &assistant.RouteCounts{Services: len(cur.Catalog.Services), Routes: len(cur.Plan.Routes), Listeners: len(cur.Plan.Listeners)}
			for _, svc := range cur.Catalog.Services {
				if svc.Disabled {
					v.Disabled++
				}
			}
			out.Routes = v
		}
	} else if err = tx.QueryRowContext(ctx, "SELECT revision FROM versions ORDER BY revision DESC LIMIT 1").Scan(&out.Revision); err != nil {
		return out, err
	}
	if all || q.Topic == assistant.Jobs {
		j := &assistant.JobCounts{}
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER(WHERE state='succeeded'),
			COUNT(*) FILTER(WHERE state='failed'), COUNT(*) FILTER(WHERE state='pending'),
			COUNT(*) FILTER(WHERE state='rolling_back')
			FROM (SELECT json_extract(CAST(body AS TEXT),'$.status') AS state FROM jobs ORDER BY revision DESC LIMIT 50)`).
			Scan(&j.Total, &j.Succeeded, &j.Failed, &j.Pending, &j.RollingBack)
		if err != nil {
			return out, err
		}
		out.Jobs = j
	}
	if all || q.Topic == assistant.Traffic {
		u := assistant.UsageWindow(out.At, q.Period)
		err = tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(rx),0),COALESCE(SUM(tx),0),COALESCE(MAX(incomplete),0)
			FROM usage WHERE role='entry' AND day BETWEEN ? AND ?`, u.Start, u.End).
			Scan(&u.Rows, &u.RX, &u.TX, &u.Incomplete)
		if err != nil {
			return out, err
		}
		out.Usage = u
	}
	return out, nil
}

func assistantHasErrors(st spec.NodeStatus) bool {
	return st.Error != "" || st.MeterError != "" || st.Diverged || st.Limits != nil && st.Limits.Error != ""
}

// Console-only positions refer to the exact catalog revision. Keep these out
// of assistant.Report, which is also consumed outside the dashboard.
type assistantLocations struct {
	Nodes    []int `json:"nodes,omitempty"`
	Services []int `json:"services,omitempty"`
}

func (l *assistantLocations) node(index int) {
	if l != nil && len(l.Nodes) < 10 {
		l.Nodes = append(l.Nodes, index)
	}
}

func assistantHealth(tx *sql.Tx, cur snapshot, locations *assistantLocations) (*assistant.HealthCounts, error) {
	h := &assistant.HealthCounts{}
	// Index by service and node, so multiple listeners and shared nodes do
	// not multiply the number of services or node lookups.
	planned := map[string]bool{}
	risk := map[string]bool{}
	for _, listener := range cur.Plan.Listeners {
		planned[listener.ServiceID] = true
		risk[listener.NodeID] = true // missing catalog entries also need attention
	}
	h.Nodes = len(risk)
	for i, node := range cur.Catalog.Nodes {
		if _, ok := risk[node.ID]; !ok {
			continue
		}
		st, err := status(tx, node.ID)
		if err != nil {
			return nil, err
		}
		risk[node.ID] = !st.Online || assistantHasErrors(st)
		if risk[node.ID] {
			locations.node(i)
		}
	}
	for _, bad := range risk {
		if bad {
			h.AtRisk++
		}
	}
	affected := map[string]bool{}
	for _, listener := range cur.Plan.Listeners {
		if risk[listener.NodeID] {
			affected[listener.ServiceID] = true
		}
	}
	for i, svc := range cur.Catalog.Services {
		if svc.Disabled {
			continue
		}
		h.Active++
		switch {
		case !planned[svc.ID]:
			h.Unplanned++
		case affected[svc.ID]:
			h.Affected++
		default:
			continue
		}
		if locations != nil && len(locations.Services) < 10 {
			locations.Services = append(locations.Services, i)
		}
	}
	return h, nil
}

func assistantQuota(tx *sql.Tx, cur snapshot, now time.Time, locations *assistantLocations) (*assistant.QuotaCounts, error) {
	rules, err := loadDispatch(tx)
	if err != nil {
		return nil, err
	}
	for id, policy := range rules {
		if !policy.Rule.Enabled {
			delete(rules, id)
		}
	}
	// Preview checks meter errors without persisting new exclusions.
	reports, err := dispatchReports(tx, rules, now, true)
	if err != nil {
		return nil, err
	}
	q := &assistant.QuotaCounts{}
	for i, node := range cur.Catalog.Nodes {
		d := reports[node.ID]
		if d == nil {
			continue
		}
		q.Enabled++
		if d.Excluded {
			q.Excluded++
		}
		switch {
		case d.Gap:
			q.Gap++
		case !d.Reported:
			q.Missing++
		case d.Excluded:
		case d.Used >= d.Limit-d.Limit/5: // ceil(80% of the threshold)
			q.Near++
		default:
			continue
		}
		locations.node(i)
	}
	return q, nil
}
