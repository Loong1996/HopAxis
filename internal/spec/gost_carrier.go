package spec

import (
	"crypto/sha256"
	"encoding/base64"
	"net/netip"
	"slices"
)

// GOSTWireGuardFeature covers only Relay over an explicitly authorized
// userspace WireGuard link. The TLS-based carriers retain their v1 behavior.
const GOSTWireGuardFeature = "gost-wg-tcp-v1"

func GOSTWireGuardCarrier(carrier string) bool {
	return carrier == "tcp" || carrier == "mux-tcp"
}

func (t *Tunnel) WireGuardCarrier() bool {
	return t != nil && GOSTWireGuardCarrier(t.Carrier)
}

func (t *Tunnel) HasCredentials() bool {
	return t.Username != "" || t.Password != "" || t.CA != "" || t.Cert != "" || t.Key != "" || t.ServerName != ""
}

// Both Nodes independently report an exact, directional grant and a digest
// of the ordered *public* keys. No private key or preshared key is reported.
func GOSTWGGrant(profile string, from netip.Addr, to netip.AddrPort, accept bool) string {
	role := "dial"
	if accept {
		role = "accept"
	}
	key := sha256.Sum256([]byte(role + "\x00" + profile + "\x00" + from.String() + "\x00" + to.String()))
	return base64.RawURLEncoding.EncodeToString(key[:])
}

func GOSTWGPeers(from, to []byte) string {
	h := sha256.New()
	h.Write(from)
	h.Write(to)
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (n NodeStatus) ValidGOSTWGGrants() bool {
	if len(n.GOSTWGGrants) == 0 {
		return true
	}
	// The local file supports up to 16 profiles with 4096 grants each.
	if len(n.GOSTWGGrants) > 16*4096 || !slices.Contains(n.Drivers, GOSTWireGuardFeature) {
		return false
	}
	valid := func(s string) bool {
		if len(s) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
			return false
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
		return err == nil && len(raw) == sha256.Size
	}
	for key, value := range n.GOSTWGGrants {
		if !valid(key) || !valid(value) {
			return false
		}
	}
	return true
}
