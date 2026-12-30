package control

import (
	"database/sql"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// UTC seconds; only checks explicitly linked to an unchanged, approved
// configuration may influence the operator's host maintenance policy.
type nodeProbeEvent struct {
	Transition                                             string
	ID, EventID, Config, Node, Kind, Alias, State, Message string
	At, LatencyMS                                          int64
}

var healthProbeEvents func(db persist.DB, node string, since int64) ([]nodeProbeEvent, error)

const healthAlertsKey = "operator/health-alerts-v1"

// Keep only stable check references. Never persist foreign response texts,
// targets, or HTTP errors in a notification. Retry belongs to the normal
// per-channel notification cursor.
func recordProbeAlert(tx *sql.Tx, event nodeProbeEvent) error {
	if event.Transition == "" && event.State != "paused" {
		return nil
	}
	key := "host-probe/" + event.Node + "/" + identity.Hash(event.ID)[:12]
	var v = map[string]string{}
	if e := tgLoad(tx, healthAlertsKey, &v); e != nil {
		return e
	}
	switch {
	case event.State == "paused" || event.Transition == "recovered":
		delete(v, key)
	case event.Transition == "alert":
		kind := strings.ToUpper(event.Kind)
		if !slices.Contains([]string{"TCPING", "PING", "HTTP", "HTTPS"}, kind) {
			return nil
		}
		v[key] = event.Node + " · " + kind + " 检查连续失败 · " + identity.Hash(event.ID)[:8]
	default:
		return nil
	}
	return persist.Save(tx, healthAlertsKey, v)
}
