package driver

import (
	"errors"
	"net/netip"
	"os"
	"reflect"

	"github.com/Loong1996/HopAxis/v2/internal/ingress"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A configured file, even if currently unreadable, always wins over panel
// declarations. Do not let a declaration redirect an existing local binding.
func selectedProfiles(v spec.NodeSettings) (map[string]externalProfile, error) {
	_, local := os.LookupEnv("HOPAXIS_TRANSPORT_FILE")
	var profiles map[string]externalProfile
	if local || len(v.Transports) == 0 {
		rows, e := loadExternalProfiles()
		if e != nil {
			return nil, e
		}
		profiles = rows
	}
	if len(v.Transports) == 0 {
		return profiles, nil
	}
	selected := make(map[string]externalProfile, len(v.Transports))
	for _, x := range v.Transports {
		p := externalProfile{name: x.Name, target: x.Target, protocol: x.Protocol, local: x.Local, health: x.Health}
		ep, err := netip.ParseAddrPort(p.local)
		if err != nil || !p.valid() || ingress.Protected(int(ep.Port())) {
			return nil, errExternalGrant
		}
		if local {
			found, ok := profiles[x.Name]
			if !ok || found.local != p.local || found.target != p.target || found.protocol != p.protocol || (p.health != "" && found.health != p.health) {
				return nil, errExternalGrant
			}
		}
		selected[x.Name] = p
	}
	return selected, nil
}

// ValidateNodeTransports performs the same structural checks on the controller
// without consulting the controller host's environment or opening any socket.
func ValidateNodeTransports(v spec.NodeSettings) error {
	for _, x := range v.Transports {
		p := externalProfile{name: x.Name, target: x.Target, protocol: x.Protocol, local: x.Local, health: x.Health}
		a, e := netip.ParseAddrPort(x.Local)
		if e != nil || !p.valid() || ingress.Protected(int(a.Port())) {
			return errors.New("外置服务目标或回环端口无效，不能使用受保护端口")
		}
	}
	return nil
}

func (m *Manager) profilesAvailable() bool {
	_, e := selectedProfiles(m.nodeSettings)
	return e == nil
}

// ApplyNodeSettings serializes validation, durable acceptance and publication
// with listener and tunnel changes. Never invalidate a live external binding.
func (m *Manager) ApplyNodeSettings(v spec.NodeSettings, save func() error) error {
	if e := v.Check(); e != nil {
		return e
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("closed")
	}
	if save != nil && len(v.Transports) > 0 {
		if _, e := selectedProfiles(v); e != nil {
			return errors.New("transport")
		}
	}
	if !reflect.DeepEqual(m.nodeSettings.Transports, v.Transports) {
		if e := validateSelectedListeners(m.desired, v); e != nil {
			return errors.New("binding")
		}
	}
	for _, tunnel := range m.managedWG {
		for _, peer := range tunnel.Peers {
			if peer.Endpoint.IsValid() && !v.AllowsWG(peer.Endpoint.Addr()) {
				return errors.New("peers")
			}
		}
	}
	if save != nil {
		if e := save(); e != nil {
			return errors.New("storage")
		}
	}
	m.nodeSettings = v
	return nil
}
