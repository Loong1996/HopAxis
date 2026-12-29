package spec

import (
	"crypto/sha256"
	"encoding/hex"
)

const (
	ExternalServiceFeature = "external-services-v1"
	MaxExternalServices    = 256
)

// ExternalServiceReport is sent only over the authenticated Node channel.
// Neither the local address nor the authorized business destination is
// included. The controller can compare a proposed destination for equality.
// These diagnostics never grant permission to dial.
type ExternalServiceReport struct {
	Invalid  bool                    `json:"invalid,omitempty"`
	Profiles []ExternalServiceStatus `json:"profiles,omitempty"`
}

type ExternalServiceStatus struct {
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Grant    string `json:"grant"`
	Version  string `json:"version"`
	Health   string `json:"health"`
	Active   int    `json:"active,omitempty"`
	Changed  bool   `json:"changed,omitempty"`
}

func ExternalServiceGrant(name, protocol, target string) string {
	sum := sha256.Sum256([]byte(name + "\x00" + protocol + "\x00" + target))
	return hex.EncodeToString(sum[:])
}
