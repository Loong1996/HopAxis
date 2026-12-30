package spec

import "strings"

// MaxRelayPaths bounds the Cartesian product of explicit per-hop choices,
// including the primary chain. Exit selection is independent.
const MaxRelayPaths = 8

// RequiresChainV2 covers combinations that older entry Nodes cannot safely
// apply. Ordinary Relay servers continue to use the existing wire protocol.
func (l Listener) RequiresChainV2() bool {
	return l.Strategy == "chain-fixed" || len(l.RelayPaths) > 0 || strings.HasPrefix(l.Strategy, "chain-backup-") ||
		l.Targets != nil && (l.Strategy != "" || l.WireGuard != "")
}

const ReverseWGFeature = "wg-reverse-v1"
const ExitSelectionFeature = "exit-selection-v2"

// ExitMode keeps routing policy independent of managed chain prefixes.
func ExitMode(raw string) string {
	return strings.TrimPrefix(strings.TrimPrefix(raw, "chain-"), "backup-")
}
func UsesSourceSelection(strategy string) bool {
	switch ExitMode(strategy) {
	case "random", "ip_hash":
		return true
	}
	return false
}

// ExitPolicy is an explicit opt-in. Exits are managed Node IDs in priority
// order. The service independently controls which targets are authorized.
type ExitPolicy struct {
	PublishPrivate bool     `json:"publish_private,omitempty"`
	ReverseAddress string   `json:"reverse_address,omitempty"`
	ReversePort    int      `json:"reverse_port,omitempty"`
	Strategy       string   `json:"strategy"`
	Exits          []string `json:"exits"`
}

type ExitBranch struct {
	ListenerIDs []string `json:"listener_ids,omitempty"`
	Via         []string `json:"via,omitempty"`
	NodeID      string   `json:"node_id"`
	Endpoint    string   `json:"endpoint"`
	ListenerID  string   `json:"listener_id"`
}

// RelayBranch is one complete standby path for the same public entry.
// ListenerIDs and Via follow Route's conventions, including the primary
// exit. Exits is present only when an exit policy was explicitly selected.
type RelayBranch struct {
	ListenerIDs []string     `json:"listener_ids"`
	Via         []string     `json:"via"`
	Exits       []ExitBranch `json:"exits,omitempty"`
}

// RelayPath carries one standby chain to its entry. The same ordered exits
// are dialed from a different final relay, so their endpoints can differ.
type RelayPath struct {
	RelayChain []Tunnel `json:"relay_chain"`
	Exits      []Tunnel `json:"exits"`
}

// ExitStatus describes the last successful selection, not a claim that an
// arbitrary downstream application is currently reachable.
type ExitStatus struct {
	PreferredTarget int    `json:"preferred_target,omitempty"`
	FailedTargets   uint16 `json:"failed_targets,omitempty"`
	CheckedTargets  int64  `json:"checked_targets,omitempty"`
	State           string `json:"state,omitempty"`
	Retried         bool   `json:"retried,omitempty"`
	ListenerID      string `json:"listener_id"`
	ServiceID       string `json:"service_id"`
	Connected       bool   `json:"connected"`
	Branch          int    `json:"branch"`
	RelayPath       int    `json:"relay_path,omitempty"`
	LatencyMS       int64  `json:"latency_ms"`
}
