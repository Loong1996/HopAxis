package wgtunnel

import (
	"errors"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Managed profiles must use the multi-peer form. The static file is never
// opened here. Validation and host-route scoping are identical for both.
func Managed(p Profile) (*Network, error) {
	if !spec.WireGuardName(p.Name) || len(p.Peers) == 0 {
		return nil, errors.New("托管 WireGuard 需要名称和对端")
	}
	return start(p)
}

// Invalidate the authenticated peer set while preserving the isolated stack
// and relay sockets so unrelated listeners can keep serving traffic.
func (n *Network) BlockManaged() error {
	n.grants = nil
	if n.device.IpcSet("replace_peers=true\n") != nil {
		return errors.New("recovery")
	}
	return nil
}

func (n *Network) AdapterReady() bool {
	return n != nil && (n.runtime == nil || n.runtime.Alive())
}
