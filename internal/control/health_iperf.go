package control

import (
	"database/sql"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func validIperfPort(tx *sql.Tx, cur snapshot, node string, p spec.HealthIperf) bool {
	n, ok := getNode(cur.Catalog, node)
	if !ok || !planner.NetworkTestPort(n, cur.Plan, p) {
		return false
	}
	st, e := status(tx, node)
	if e != nil || st.Resources != nil && st.Resources.ProbePort == p.Port {
		return false
	}
	pending, e := active(tx)
	return e == nil && pending.Job.ID == ""
}
func admitIperf(s *Server, tx *sql.Tx, node string, j healthJob, b *healthBook) (bool, error) {
	valid, e := admitStation(s, tx, node, j, b)
	if e != nil || !valid || j.Task.Iperf == nil {
		return false, e
	}
	cur, e := current(tx)
	if e != nil {
		return false, e
	}
	return validIperfPort(tx, cur, node, *j.Task.Iperf), nil
}
func init() { healthHandlers["iperf3"] = healthHandler{admit: admitIperf, result: stationProgress} }
