package spec

import (
	"errors"
	"net/netip"
)

// PrimaryAddresses is derived from the authenticated Node's interface sample
// by the controller. It is never part of a listener or probe assignment.
type PrimaryAddresses struct {
	IPv4   PrimaryAddress `json:"ipv4"`
	IPv6   PrimaryAddress `json:"ipv6"`
	Reason string         `json:"reason,omitempty"`
}

type PrimaryAddress struct {
	Candidates []string `json:"candidates,omitempty"`
	Selected   string   `json:"selected,omitempty"`
	Fallback   bool     `json:"fallback,omitempty"`
}

// A preference may be saved before an interface comes up. It cannot be used
// until that address is actually observed in a fresh sample.
func (n Node) ValidatePrimary() error {
	for i, raw := range []string{n.PrimaryIPv4, n.PrimaryIPv6} {
		if raw == "" {
			continue
		}
		ip, err := netip.ParseAddr(raw)
		if err != nil || ip.Is4() != (i == 0) || ip.Is4In6() || ip.Zone() != "" || !ip.IsGlobalUnicast() {
			return errors.New("主地址须为对应地址族的单播 IP，不含端口、区域或掩码")
		}
	}
	return nil
}
