package spec

import "net/netip"

const ManagedWGFeature = "wg-managed-v1"
const ForwardxWGFeature = "forwardxwg-v1"
const MimicFeature = "mimic-0.7.1"

// Only public material crosses the management connection. Keys are generated
// after an authenticated prepare and never sent back as part of an assignment.
type ManagedWGPeer struct {
	Node     string         `json:"node"`
	Public   string         `json:"public"`
	Address  netip.Addr     `json:"address"`
	Endpoint netip.AddrPort `json:"endpoint,omitzero"`
	Dial     []uint16       `json:"dial,omitempty"`
	Accept   []uint16       `json:"accept,omitempty"`
	Carrier  []uint16       `json:"carrier,omitempty"`
}
type ManagedWGCommand struct {
	Transport     string          `json:"transport,omitempty"`
	Compatibility [4]uint32       `json:"compatibility,omitzero"`
	Name          string          `json:"name"`
	Version       uint64          `json:"version"`
	Epoch         uint64          `json:"epoch"`
	Action        string          `json:"action"`
	Local         netip.Addr      `json:"local,omitzero"`
	Listen        uint16          `json:"listen,omitempty"`
	MTU           int             `json:"mtu,omitempty"`
	Public        string          `json:"public,omitempty"`
	Peers         []ManagedWGPeer `json:"peers,omitempty"`
}
type ManagedWGReceipt struct {
	Name    string `json:"name"`
	Version uint64 `json:"version"`
	State   string `json:"state"`
	Public  string `json:"public,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// Rebuilt from authenticated controller state on every plan. The planner
// never accepts a claim from a user-supplied template about peer readiness.
type ManagedWGRoute struct {
	Version uint64
	Local   netip.Addr
	Listen  uint16
	Allowed map[string][]uint16
	GOST    map[string][]uint16
}
type ManagedWGRoutes map[string]map[string]ManagedWGRoute
