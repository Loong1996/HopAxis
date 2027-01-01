package driver

import (
	"errors"
	"maps"
	"net/netip"
	"os"
	"reflect"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
	"github.com/Loong1996/HopAxis/v2/internal/wgtunnel"
)

func ManagedWGAllowed() bool {
	return nodegrant.Enabled(nodegrant.ManagedWG)
}

func trustedWGPeer(addr netip.Addr) bool {
	if addr.Is4In6() || addr.Zone() != "" || (!addr.IsLoopback() && !addr.IsGlobalUnicast()) {
		return false
	}
	scope, configured := os.LookupEnv("HOPAXIS_MANAGED_WG_PEERS")
	// Managed endpoints come from the controller's explicit member and edge
	// approval. The controller binds the outer IP and port to that member.
	// An existing local allowlist (including a blank one) only narrows it.
	if !configured {
		return addr.IsGlobalUnicast()
	}
	for _, part := range strings.Split(scope, ",") {
		part = strings.TrimSpace(part)
		if p, e := netip.ParsePrefix(part); e == nil && p.Bits() > 0 && p.Contains(addr) {
			return true
		}
		if ip, e := netip.ParseAddr(part); e == nil && ip == addr {
			return true
		}
	}
	return false
}

func (m *Manager) WGReserved(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, dynamic := m.managedWG[name]
	return m.wire[name] != nil && !dynamic
}

// Change a single isolated network. Never close a local file profile, another
// network, or a network which still has active listeners.
func (m *Manager) SetManagedWG(name string, next *wgtunnel.Profile) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("closed")
	}
	prev, owned := m.managedWG[name]
	if !owned && m.wire[name] != nil {
		if next == nil {
			return nil
		}
		return errors.New("static")
	}
	if next == nil && !owned {
		return nil
	}
	if next != nil {
		if next.Transport == "forwardxwg" && !wgtunnel.FXWGAvailable() {
			return errors.New("component")
		}
		if !ManagedWGAllowed() || next.Name != name {
			return errors.New("permission")
		}
		for _, p := range next.Peers {
			if p.Endpoint.IsValid() && (!trustedWGPeer(p.Endpoint.Addr()) || !m.nodeSettings.AllowsWG(p.Endpoint.Addr())) {
				return errors.New("endpoint")
			}
		}
		if owned && reflect.DeepEqual(prev, *next) {
			return nil
		}
		if !owned && len(m.managedWG) >= 16 {
			return errors.New("limit")
		}
		for other, old := range m.wire {
			if other != name && (old.Local == next.Local || next.ListenPort != 0 && old.ListenPort == next.ListenPort) {
				return errors.New("conflict")
			}
		}
	}
	for _, c := range m.desired {
		if c.WireGuard == name {
			return errors.New("in_use")
		}
		if next != nil && next.ListenPort != 0 && c.Port == int(next.ListenPort) && c.udp() {
			return errors.New("conflict")
		}
	}
	if m.wire == nil {
		m.wire = wgtunnel.Networks{}
	}
	if m.managedWG == nil {
		m.managedWG = map[string]wgtunnel.Profile{}
	}
	defer func() { m.gostWGGrants = m.wire.GOSTWGGrants() }()
	drop := func() {
		if owned {
			wgtunnel.Networks{name: m.wire[name]}.Close()
			delete(m.managedWG, name)
			delete(m.wire, name)
		}
	}
	if next == nil {
		drop()
		return nil
	}
	samePort := owned && prev.ListenPort != 0 && prev.ListenPort == next.ListenPort
	if samePort {
		drop()
	}
	n, e := wgtunnel.Managed(*next)
	if e != nil {
		if samePort {
			old, restore := wgtunnel.Managed(prev)
			if restore != nil {
				return errors.New("recovery")
			}
			m.wire[name] = old
			m.managedWG[name] = prev
		}
		return errors.New("start")
	}
	if !samePort {
		drop()
	}
	m.wire[name] = n
	m.managedWG[name] = *next
	return nil
}

func (m *Manager) BlockManagedWG(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("closed")
	}
	if _, ok := m.managedWG[name]; !ok {
		return nil
	}
	if err := m.wire[name].BlockManaged(); err != nil {
		return err
	}
	p := m.managedWG[name]
	p.Blocked = true
	m.managedWG[name] = p
	m.gostWGGrants = map[string]string{}
	for id, network := range m.wire {
		if id != name {
			maps.Copy(m.gostWGGrants, wgtunnel.Networks{id: network}.GOSTWGGrants())
		}
	}
	return nil
}

func (m *Manager) AdapterReady(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.wire[name].AdapterReady()
}
