package driver

import (
	"errors"
	"slices"
)

// FXP V2 TCP and UDP both use the runtime's UDP carrier. The authenticated
// return connection is only a transport for that dedicated pair. Keep the
// public listener's original business protocol separate from the link.
func (m *Manager) prepareReverseFXP(c *config) (*config, error) {
	bad := errors.New("invalid reverse FXP V2 pair")
	if c.FXP == nil || c.Tunnel == nil || c.Tunnel.Protocol != "udp" || c.FXP.Routed || c.FXP.Next != "" || len(c.FXPAlternates) != 0 || c.Stream != nil || c.RelayHop || c.Targets != nil || !fxpKnownBuild() {
		return nil, bad
	}
	if c.Role == "entry" && (c.FXP.Endpoint != c.Tunnel.Endpoint || c.FXP.Endpoint == "" || len(c.Tunnel.Targets) != 0) {
		return nil, bad
	}
	slim := *c
	slim.Strategy = ""
	slim.Tunnel = nil
	slim.WireGuard = ""
	slim.wire = nil
	if _, e := m.prepareFXPLink(&slim); e != nil {
		return nil, e
	}
	link := *c.Tunnel
	link.Targets = slices.Clone(link.Targets)
	relay := *c
	relay.Protocol = "udp"
	relay.Tunnel = &link
	if e := relay.prepareTunnel(); e != nil {
		return nil, e
	}
	if e := relay.prepareAlternatives(); e != nil {
		return nil, e
	}
	c.binary, c.FXP, c.Target = slim.binary, slim.FXP, slim.Target
	c.tls, c.targets, c.Tunnel = relay.tls, relay.targets, &link
	return c, nil
}
