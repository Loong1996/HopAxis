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

// ExitPolicy is an explicit opt-in. Exits are Node IDs or @pool selectors in priority
// order. The service independently controls which targets are authorized.
type ExitPolicy struct {
	ProbeFailures  int      `json:"probe_failures,omitempty"`
	ProbeSuccesses int      `json:"probe_successes,omitempty"`
	ProbeSeconds   int      `json:"probe_seconds,omitempty"`
	RetrySeconds   int      `json:"retry_seconds,omitempty"`
	DialTimeoutMS  int      `json:"dial_timeout_ms,omitempty"`
	NoFailback     bool     `json:"no_failback,omitempty"`
	PublishPrivate bool     `json:"publish_private,omitempty"`
	ReverseAddress string   `json:"reverse_address,omitempty"`
	ReversePort    int      `json:"reverse_port,omitempty"`
	Strategy       string   `json:"strategy"`
	Exits          []string `json:"exits"`
}

const NativeExitFeature = "native-exits-v1"
const NativeTCPDown = "native_tcp_down"

// NativeRoute pins an unframed, single-destination forwarding path. Only the
// entry gets the ordered alternatives. UDP check keys are filled at delivery.
type NativeRoute struct {
	ProbeFailures  int               `json:"probe_failures,omitempty"`
	ProbeSuccesses int               `json:"probe_successes,omitempty"`
	ProbeSeconds   int               `json:"probe_seconds,omitempty"`
	Branches       []ExitBranch      `json:"branches,omitempty"`
	Checks         map[string]string `json:"checks,omitempty"`
	RetrySeconds   int               `json:"retry_seconds,omitempty"`
	DialTimeoutMS  int               `json:"dial_timeout_ms,omitempty"`
	NoFailback     bool              `json:"no_failback,omitempty"`
}

func (p ExitPolicy) NativeOptions() NativeRoute {
	return NativeRoute{ProbeSeconds: p.ProbeSeconds, ProbeFailures: p.ProbeFailures, ProbeSuccesses: p.ProbeSuccesses, RetrySeconds: p.RetrySeconds, DialTimeoutMS: p.DialTimeoutMS, NoFailback: p.NoFailback}
}

func (p NativeRoute) ValidOptions(strategy string) bool {
	if p.ProbeSeconds == 0 {
		if p.ProbeFailures != 0 || p.ProbeSuccesses != 0 {
			return false
		}
	} else if p.ProbeSeconds < 5 || p.ProbeSeconds > 3600 || p.ProbeFailures < 0 || p.ProbeFailures > 10 || p.ProbeSuccesses < 0 || p.ProbeSuccesses > 10 {
		return false
	}
	return p.RetrySeconds >= 0 && p.RetrySeconds <= 3600 &&
		(p.DialTimeoutMS == 0 || p.DialTimeoutMS >= 100 && p.DialTimeoutMS <= 10000) &&
		(!p.NoFailback || strategy == "failover")
}

const VendorExitFeature = "native-vendors-v1"
const VendorMeterPrefix = "vendor/"

func (r *NativeRoute) HasVendor() bool {
	if r != nil {
		for _, b := range r.Branches {
			if b.Mapping != "" {
				return true
			}
		}
	}
	return false
}

type ExitBranch struct {
	Mapping     string   `json:"mapping,omitempty"`
	ExpiresAt   int64    `json:"expires_at,omitempty"`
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
