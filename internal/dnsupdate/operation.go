package dnsupdate

import "net/netip"

// Operation crosses a private, one-request pipe in the split edition.
type Operation struct {
	Credential Credential
	Rule       Rule
	Family     string
	Addresses  []netip.Addr
	Clear      bool
	Active     []netip.Addr
}
