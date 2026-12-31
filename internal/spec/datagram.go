package spec

import (
	"slices"
	"strings"
)

const (
	DatagramKind  = "udp-check"
	DatagramCount = 8
)

// Sent only to Nodes advertising RouteProbeFeature. A datagram check has
// either one adjacent managed peer or the exact fixed business destination.
// The distributed command cannot include arbitrary packet contents.
type DatagramBinding struct {
	Family       string   `json:"family,omitempty"`
	Generation   int64    `json:"generation"`
	Operation    string   `json:"operation"`
	NextListener string   `json:"next_listener,omitempty"`
	ExtraPeers   []string `json:"extra_peers,omitempty"`
	External     bool     `json:"external,omitempty"`
}

type DatagramMeasurement struct {
	Verdict  string  `json:"verdict"` // reply, refused or silent
	Sent     int     `json:"sent"`
	Received int     `json:"received"`
	RTT      float64 `json:"rtt_ms,omitempty"`
	Jitter   float64 `json:"jitter_ms,omitempty"`
}

func (l Listener) ProbePeers(ips []string) bool {
	return len(ips) < MaxIXSources && !slices.ContainsFunc(ips, func(s string) bool { return !l.SpeedSource(s) })
}

// Never send a synthetic payload around a private transport, dynamic
// destination selector, policy-bound self-service target or managed peer.
func (l Listener) UDPDestination(endpoint string) bool {
	if !l.SpeedAllowed() || l.SelfTargets != nil || l.Targets != nil || l.GroupReceiver || len(l.StageEdges) > 0 ||
		l.RelayHop || l.FXPRelayNext != "" || len(l.RelayChain) > 0 || len(l.Alternatives) > 0 || l.Strategy != "" ||
		l.ExternalProfile != "" || endpoint == "" || l.Target != endpoint || strings.HasPrefix(l.Driver, "iptables") || strings.HasPrefix(l.Driver, "nftables") {
		return false
	}
	if l.FXP != nil && l.FXP.Endpoint != "" || l.Tunnel != nil && (l.Tunnel.Endpoint != "" || len(l.Tunnel.Targets) > 0) {
		return false
	}
	return l.Protocol == "udp" || l.Protocol == "both" || l.Tunnel != nil && (l.Tunnel.Protocol == "udp" || l.Tunnel.Protocol == "both")
}
