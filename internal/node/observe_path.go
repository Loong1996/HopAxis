package node

import (
	"github.com/Loong1996/HopAxis/v2/internal/observe"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"slices"
	"strings"
	"time"
)

// A host can reuse only a port on which it has just authenticated the
// controller's adjacent-peer challenge. Never trust a browser-selected port.
type ixPortLease struct {
	bind, network string
	port          int
	until         time.Time
	peers         []string
}

func (n *Node) keepIXPort(id string, l ixPortLease, peers []string) {
	if len(peers) != spec.IXSamples || id == "" || !observe.AutomaticProbePort() {
		return
	}
	if n.ixPorts == nil {
		n.ixPorts = make(map[string]ixPortLease)
	}
	if len(n.ixPorts) >= 4096 {
		now := time.Now()
		for k, x := range n.ixPorts {
			if !x.until.After(now) {
				delete(n.ixPorts, k)
			}
		}
		if len(n.ixPorts) >= 4096 {
			return
		}
	}
	l.peers = slices.Clone(peers)
	n.ixPorts[id] = l
}
func (n *Node) useIXPort(c spec.ProbeCommand) bool {
	if !c.Receive || !observe.AutomaticProbePort() || c.IXLease == "" || !n.negotiated(spec.PathProbeFeature) {
		return false
	}
	l, ok := n.ixPorts[c.IXLease]
	if !ok || !time.Now().Before(l.until) || l.port != c.Port || l.port < 1024 || l.port > 65535 || !slices.Contains(l.peers, c.Peer) {
		return false
	}
	if c.Datagram == nil && c.Speed == nil {
		return false
	}
	proto := "tcp"
	if strings.HasPrefix(c.Kind, "udp-") {
		proto = "udp"
	}
	for _, v := range n.applied.Listeners {
		if v.Port == l.port {
			return false
		}
	}
	for _, v := range n.applied.Listeners {
		if v.ID != c.ListenerID || v.NodeID != n.o.ID || v.Bind != l.bind || !v.SpeedSource(c.Peer) {
			continue
		}
		family := "4"
		if strings.Contains(v.Bind, ":") {
			family = "6"
		}
		return l.network == proto+family
	}
	return false
}
