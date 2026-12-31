// Package nodegrant holds the installation-independent defaults shared by
// the node, its drivers and the host helper. An allowed feature still needs
// its dependencies and an explicit operation from the controller.
package nodegrant

import "os"

const (
	Support    = "HOPAXIS_ALLOW_SUPPORT"
	Stream     = "HOPAXIS_ALLOW_STREAM"
	Kernels    = "HOPAXIS_ALLOW_KERNELS"
	Updates    = "HOPAXIS_ALLOW_UPDATES"
	Relays     = "HOPAXIS_ALLOW_MANAGEMENT_RELAYS"
	ManagedWG  = "HOPAXIS_ALLOW_MANAGED_WG"
	ForwardxWG = "HOPAXIS_ALLOW_FORWARDXWG"
	Mimic      = "HOPAXIS_ALLOW_MIMIC"
	Ingress    = "HOPAXIS_ALLOW_INGRESS"
	NFT        = "HOPAXIS_ENABLE_NFT"
	IPTables   = "HOPAXIS_ENABLE_IPTABLES"
	BBR        = "HOPAXIS_ALLOW_BBR"
	BBRPersist = "HOPAXIS_ALLOW_BBR_PERSIST"
)

// Unknown permissions must never inherit an opt-out default. Explicit blanks
// fail closed just like zero. Power-off and FXP plaintext remain opt-in.
func Enabled(key string) bool {
	switch key {
	case Support, Stream, Kernels, Updates, Relays, ManagedWG, ForwardxWG, Mimic, Ingress, NFT, IPTables, BBR, BBRPersist:
		value, defined := os.LookupEnv(key)
		return !defined || value == "1"
	}
	return false
}
