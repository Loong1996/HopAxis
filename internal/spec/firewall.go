package spec

import (
	"maps"
	"slices"
	"strings"
)

// Only a projection of the confirmed listener set enters the privileged
// service. No TLS material, account data or user-space target reaches it.
const FirewallFeature = "host-net-v1-"

type FirewallRule struct {
	ID       string
	Driver   string
	Bind     string
	Port     int
	Protocol string
	Allow    []string
	Target   string `json:",omitempty"`
	Meter    bool   `json:",omitempty"`
}

func FilterRule(l Listener) (FirewallRule, bool) {
	if l.Driver != "nftables" && l.Driver != "iptables" && !ManagedNAT(l.Driver) {
		return FirewallRule{}, false
	}
	r := FirewallRule{ID: l.ID, Driver: l.Driver, Bind: l.Bind, Port: l.Port, Protocol: l.Protocol, Allow: l.Allow}
	if ManagedNAT(l.Driver) {
		if l.AccessGroup != "" || l.Transport != nil && l.Transport.ProxyReceive {
			r.Allow = []string{"0.0.0.0/0"}
		}
	} else {
		r.Target, r.Meter = l.Target, l.Meter
	}
	return r, true
}
func FirewallRules(listeners []Listener) []FirewallRule {
	rules := map[string]FirewallRule{}
	for _, l := range listeners {
		if r, ok := FilterRule(l); ok {
			rules[r.ID] = r
		}
	}
	var out []FirewallRule
	for _, id := range slices.Sorted(maps.Keys(rules)) {
		out = append(out, rules[id])
	}
	return out
}

// A node may present this approval on the local host channel. A signature
// binds the scope, fresh enrollment key, host installation and generation.
type HostPermit struct {
	Instance   string `json:"instance"`
	Peer       string `json:"peer"`
	Generation int64  `json:"generation"`
	Until      int64  `json:"until"`
	Public     []byte `json:"public"`
	Signature  []byte `json:"signature"`
}

func FirewallInstance(drivers []string) string {
	var found string
	for _, d := range drivers {
		if !strings.HasPrefix(d, FirewallFeature) {
			continue
		}
		if found != "" || len(d) != len(FirewallFeature)+32 || strings.Trim(d[len(FirewallFeature):], "0123456789abcdef") != "" {
			return ""
		}
		found = d
	}
	return found
}
