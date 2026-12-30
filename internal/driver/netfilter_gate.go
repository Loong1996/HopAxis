package driver

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func (c *config) managedNAT() bool { return spec.ManagedNAT(c.Driver) }

func hasNetfilterGate(set map[string]*config) bool {
	for _, c := range set {
		if c.managedNAT() {
			return true
		}
	}
	return false
}

// Reserve the advertised tuple for the life of the rule. Only packets
// translated by the original-tuple rule may reach the private sockets.
// The normal worker performs admission, expiry, quota, shaping and metering
// before dialing, including for each UDP association. Never DNAT directly to
// a user's target on this path.
func (w *worker) bindNetfilterGate(ctx context.Context) error {
	c := w.cfg
	addr := func(i int) netip.AddrPort { return netip.AddrPortFrom(c.address.Addr(), uint16(c.servicePorts[i])) }
	var err error
	if w.tcp != nil {
		w.publicTCP, w.tcp = w.tcp, nil
		if c.Transport != nil && c.Transport.FastOpen {
			w.tcp, err = fastListen(ctx, "tcp4", addr(0).String())
		} else {
			w.tcp, err = net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(addr(0)))
		}
		if err != nil {
			return err
		}
		if c.servicePorts[0] == 0 {
			c.servicePorts[0] = w.tcp.Addr().(*net.TCPAddr).Port
		}
	}
	if w.udp != nil {
		w.publicUDP, w.udp = w.udp, nil
		socket, e := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(addr(1)))
		if e != nil {
			return e
		}
		w.udp = socket
		if c.servicePorts[1] == 0 {
			c.servicePorts[1] = w.udp.LocalAddr().(*net.UDPAddr).Port
		}
	}
	return nil
}

func (c *config) gateSources() []string {
	// Dynamic groups and PROXY trust are evaluated by the worker. No bytes
	// reach the destination until the original peer is authorized.
	if c.AccessGroup != "" || c.Transport != nil && c.Transport.ProxyReceive {
		return []string{"0.0.0.0/0"}
	}
	return c.Allow
}
func (c *config) managedNFTRules(b *strings.Builder, table string) {
	for i, p := range []string{"tcp", "udp"} {
		gate := c.servicePorts[i]
		if gate == 0 {
			continue
		}
		bind := c.address.Addr()
		public := fmt.Sprintf("ip daddr %s %s dport %d", bind, p, c.Port)
		for _, a := range c.gateSources() {
			fmt.Fprintf(b, "add rule ip %s guard %s ip saddr %s return\n", table, public, a)
		}
		fmt.Fprintf(b, "add rule ip %s guard %s drop\n", table, public)
		fmt.Fprintf(b, "add rule ip %s pre %s dnat to %s:%d\n", table, public, bind, gate)
		original := fmt.Sprintf("ct status dnat ct direction original ct original ip daddr %s ct original protocol %s ct original proto-dst %d", bind, p, c.Port)
		// Block old direct DNAT flows after conversion, and reject a direct
		// connection to the private port, even from another local process.
		fmt.Fprintf(b, "add rule ip %s direct %s drop\n", table, original)
		fmt.Fprintf(b, "add rule ip %s admission ip daddr %s %s dport %d %s return\n", table, bind, p, gate, original)
		fmt.Fprintf(b, "add rule ip %s admission ip daddr %s %s dport %d drop\n", table, bind, p, gate)
	}
}
func (c *config) managedIPTRules(b *strings.Builder, prefix, table string, blocked bool) {
	for i, p := range []string{"tcp", "udp"} {
		gate := c.servicePorts[i]
		if gate == 0 {
			continue
		}
		bind := c.address.Addr()
		match := fmt.Sprintf("-p %s -d %s --dport %d", p, bind, c.Port)
		if table == "nat" {
			for _, a := range c.gateSources() {
				fmt.Fprintf(b, "-A %sP %s -s %s -j DNAT --to-destination %s:%d\n", prefix, match, a, bind, gate)
			}
			continue
		}
		orig := fmt.Sprintf("-m conntrack --ctstate DNAT --ctdir ORIGINAL --ctorigdst %s --ctorigdstport %d", bind, c.Port)
		if !blocked {
			for _, a := range c.gateSources() {
				fmt.Fprintf(b, "-A %sG %s -s %s -j RETURN\n", prefix, match, a)
			}
			fmt.Fprintf(b, "-A %sI -p %s -d %s --dport %d %s -j RETURN\n", prefix, p, bind, gate, orig)
		}
		fmt.Fprintf(b, "-A %sG %s -j DROP\n", prefix, match)
		fmt.Fprintf(b, "-A %sI -p %s -d %s --dport %d -j DROP\n", prefix, p, bind, gate)
		fmt.Fprintf(b, "-A %sF -p %s %s -j DROP\n", prefix, p, orig)
	}
}
