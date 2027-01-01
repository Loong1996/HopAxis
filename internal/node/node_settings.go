package node

import (
	"database/sql"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/ingress"
	"github.com/Loong1996/HopAxis/v2/internal/observe"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type nodeSettingsState struct {
	Active   spec.NodeSettings
	Last     spec.NodeSettingsReceipt
	synced   bool
	lastSync time.Time
}

func (n *Node) loadNodeSettings() error {
	if e := persist.Load(n.db, spec.NodeSettingsFeature, &n.settings); e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		return e
	}
	// Local files and environment limits are consulted again when a service
	// actually needs them. Never rewrite the installer-owned permissions.
	return n.driver.ApplyNodeSettings(n.settings.Active, nil)
}

func (n *Node) settingsReport(r *spec.Report) {
	if len(r.Status.Drivers) >= spec.MaxNodeCapabilities {
		return
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.NodeSettingsFeature)
	// A controller may have been restored from backup while this node stayed
	// online. Reconcile the last receipt periodically without resending settings.
	due := n.settings.Last.ID != "" && time.Since(n.settings.lastSync) > 5*time.Minute
	if (!n.settings.synced || due) && n.negotiated(spec.NodeSettingsFeature) {
		ack := n.settings.Last
		r.Settings = &ack
	}
}

func (n *Node) automaticProbePort() bool {
	return n.settings.Active.ProbePort == nil && observe.AutomaticProbePort()
}

func (n *Node) reservedSettingPort(port int) bool {
	if ingress.Protected(port) {
		return true
	}
	for _, l := range n.applied.Listeners {
		if l.Port == port {
			return true
		}
	}
	return n.protectedManagementPorts()[port]
}

func (n *Node) checkSettings(v spec.NodeSettings) string {
	if v.Check() != nil {
		return "invalid"
	}
	if p := v.ProbePort; p != nil && *p != 0 {
		if !observe.AutomaticProbePort() && *p != observe.ProbePort() {
			return "local_port"
		}
		if n.reservedSettingPort(*p) {
			return "port_busy"
		}
	}
	for _, policy := range v.TracePaths {
		items := strings.Split(policy, "@")
		if !observe.TraceAllowed(items[0], items[1], items[2]) {
			return "trace"
		}
	}
	for _, transport := range v.Transports {
		local := netip.MustParseAddrPort(transport.Local)
		if n.reservedSettingPort(int(local.Port())) || int(local.Port()) == observe.EffectiveProbePort(n.o.ID, n.applied.Listeners, v.ProbePort) {
			return "port_busy"
		}
	}
	if len(v.Ingress) > 0 {
		allowed, e := ingress.PortScope(strings.Join(v.Ingress, ","))
		if e != nil {
			return "ingress"
		}
		for k := range allowed {
			if n.ingress.ports != nil && !n.ingress.ports[k] {
				return "ingress"
			}
		}
		current := n.ingress.current
		if n.ingress.installing != nil || current != nil && ingress.WithinScope(allowed, nil, current.policy) != nil {
			return "ingress"
		}
	}
	return ""
}

func (n *Node) settingsReply(r spec.Reply) {
	if !slices.Contains(r.Features, spec.NodeSettingsFeature) {
		n.settings.synced = false
		return
	}
	if r.SettingsAck != "" && (r.SettingsAck == n.settings.Last.ID || r.SettingsAck == "none" && n.settings.Last.ID == "") {
		n.settings.synced = true
		n.settings.lastSync = time.Now()
	}
	cmd := r.Settings
	if cmd == nil || r.Diverged || cmd.Node != n.o.ID || cmd.ID == "" || len(cmd.ID) > 80 || cmd.Revision <= 0 {
		return
	}
	n.settings.synced = false
	n.communication.quick = true
	if cmd.Revision <= n.settings.Last.Revision {
		return
	}
	code := n.checkSettings(cmd.Value)
	updated := nodeSettingsState{Active: cmd.Value, Last: spec.NodeSettingsReceipt{Revision: cmd.Revision, ID: cmd.ID, Code: "applied"}}
	save := func() error { return persist.Save(n.db, spec.NodeSettingsFeature, updated) }
	if code == "" {
		if e := n.driver.ApplyNodeSettings(cmd.Value, save); e != nil {
			code = e.Error()
		}
	}
	if code != "" {
		updated.Active = n.settings.Active
		updated.Last.Code = code
		if save() != nil {
			return
		} // leave the previous state, retry the same authenticated command
	} else {
		// Discard confirmed temporary mappings when the receiving port changes.
		if n.automaticProbePort() != (cmd.Value.ProbePort == nil && observe.AutomaticProbePort()) {
			n.ixPorts = nil
		}
		n.communication.force = true
		n.externalServices = externalServiceReporter{}
	}
	n.settings = updated
}
