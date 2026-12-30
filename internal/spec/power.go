package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
)

const PowerFeature = "power-off-v1"

// Boot identity is used only by the authenticated protection handshake.
// No management address or stable machine ID is published.
func BootProof() string {
	b, e := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if e != nil {
		return ""
	}
	id := strings.TrimSpace(string(b))
	if len(id) != 36 {
		return ""
	}
	h := sha256.Sum256([]byte("hopaxis/power/boot/" + id))
	return hex.EncodeToString(h[:])
}

type PowerReport struct {
	Permit    string `json:"permit,omitempty"`
	Boot      string `json:"boot,omitempty"`
	Interface string `json:"interface,omitempty"`
	Minimum   uint64 `json:"minimum,omitempty"`
	Sample    int64  `json:"sample,omitempty"`
	State     string `json:"state"`
	Ready     string `json:"ready,omitempty"`
	Receipt   string `json:"receipt,omitempty"`
	Outcome   string `json:"outcome,omitempty"`
}
type PowerChallenge struct {
	ID        string `json:"id"`
	Node      string `json:"node"`
	Period    string `json:"period"`
	Reset     string `json:"reset"`
	Boot      string `json:"boot"`
	Permit    string `json:"permit"`
	Interface string `json:"interface"`
	Threshold uint64 `json:"threshold"`
	Reading   uint64 `json:"reading"`
	Expires   int64  `json:"expires"`
	Execute   bool   `json:"execute,omitempty"`
}
