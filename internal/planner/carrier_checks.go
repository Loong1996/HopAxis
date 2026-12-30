package planner

import (
	"fmt"
	"net"
	"slices"
	"strconv"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Return every actual managed branch, never a route reaching an unmanaged
// provider mapping. The final business destination is deliberately absent.
func CarrierBranches(t spec.Template) [][]string {
	var out [][]string
	for _, p := range t.Paths {
		if p.Mapping != "" || relayPathCount(p) > spec.MaxRelayPaths {
			continue
		}
		for _, v := range relayVariants(p) {
			chain := append([]string{p.Entry}, v...)
			if t.Policy == nil {
				if len(chain) > 1 {
					out = append(out, chain)
				}
				continue
			}
			for _, exit := range t.Policy.Exits {
				out = append(out, append(slices.Clone(chain), exit))
			}
		}
	}
	return out
}

// Build the ephemeral listeners with the real planner on both ends. They
// never join the business catalog. No fallback branch or customer endpoint
// is carried across. Only the entry and approved exit see the test stream.
func CarrierPlan(p spec.CarrierPath, id, proto string, wgVersion uint64) (spec.Plan, error) {
	empty := spec.Plan{}
	if !idPattern.MatchString(id) || len(id) > 48 || p.Validate() != nil || proto != "tcp" && proto != "udp" || p.Protocol != "both" && p.Protocol != proto || p.Driver == "native" ||
		p.WireGuard == "" && wgVersion != 0 {
		return empty, spec.ErrCarrierPermit
	}
	t := spec.Template{ID: p.Template, Driver: p.Driver, Protocol: proto, Allow: []string{"127.0.0.1"}, Carrier: p.Carrier, StreamProfile: p.Stream,
		FXPV3Options: p.FXPV3Options.Clone(), FXPV3Transport: p.FXPV3Transport, WireGuard: p.WireGuard}
	if proto == "udp" && t.Driver == "fxp-v3" {
		t.FXPV3Transport = ""
		t.FXPV3Options = nil
	}
	path := spec.Path{Entry: p.Nodes[0].ID}
	service := spec.Service{ID: "check-" + id, Owner: "hopaxis-check", TemplateID: t.ID, Target: net.JoinHostPort("127.0.0.1", strconv.Itoa(p.Sink)), Port: p.Nodes[0].Port}
	c := spec.Catalog{Services: []spec.Service{service}}
	for i, point := range p.Nodes {
		n := spec.Node{ID: point.ID, Address: point.Address, Bind: point.Bind, EgressIP: point.Source, Pool: strconv.Itoa(point.Port)}
		if i > 0 {
			path.Hops = append(path.Hops, point.ID)
		}
		if i == 0 && !p.Reverse {
			n.Bind = "127.0.0.1"
		}
		if i == 0 && p.Reverse {
			n.Pool += "," + strconv.Itoa(p.Nodes[1].Port)
			t.Policy = &spec.ExitPolicy{Strategy: "reverse", ReversePort: p.Nodes[1].Port, ReverseAddress: point.Address, Exits: []string{p.Nodes[1].ID}}
		}
		c.Nodes = append(c.Nodes, n)
	}
	if p.Reverse {
		path.Hops = nil
	}
	t.Paths = []spec.Path{path}
	c.Templates = []spec.Template{t}
	plan, err := Build(c, empty)
	if err != nil {
		return empty, fmt.Errorf("临时承载路径不可用。%w", err)
	}
	if len(plan.Routes) != 1 || len(plan.Listeners) != len(p.Nodes)+map[bool]int{true: 1}[p.Reverse] {
		return empty, spec.ErrCarrierPermit
	}
	for i := range plan.Listeners {
		l := &plan.Listeners[i]
		index := p.Index(l.NodeID)
		if index < 0 || l.Meter || l.ExternalProfile != "" || l.Transport != nil || l.Limits != nil || l.NodeLimits != nil {
			return empty, spec.ErrCarrierPermit
		}
		if l.Role == "entry" {
			l.Bind = "127.0.0.1"
			if index != 0 || l.Port != p.Nodes[0].Port || l.FXP == nil && l.Stream == nil && l.Tunnel == nil {
				return empty, spec.ErrCarrierPermit
			}
		} else if l.Strategy == "reverse-accept" {
			if !p.Reverse || index != 0 || l.Port != p.Nodes[1].Port {
				return empty, spec.ErrCarrierPermit
			}
		} else if l.Strategy == "reverse-exit" {
			if !p.Reverse || index != 1 || l.Port != 0 {
				return empty, spec.ErrCarrierPermit
			}
		} else if index == 0 || l.Port != p.Nodes[index].Port {
			return empty, spec.ErrCarrierPermit
		}
		l.WGVersion = wgVersion
	}
	return plan, nil
}
func CarrierListeners(plan spec.Plan, node string) []spec.Listener {
	var out []spec.Listener
	for _, l := range plan.Listeners {
		if l.NodeID == node {
			out = append(out, l)
		}
	}
	return out
}
