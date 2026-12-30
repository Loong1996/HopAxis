package planner

import (
	"fmt"
	"slices"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func checkStream(t spec.Template) error {
	if t.StreamProfile == "" {
		return nil
	}
	if !spec.WireGuardName(t.StreamProfile) || t.Driver != "nginx" || t.WireGuard != "" || t.ExternalProfile != "" || t.Carrier != "" || t.Policy != nil && t.Policy.Strategy == "reverse" {
		return fmt.Errorf("独立 Stream 监听只支持 Nginx 正向转发")
	}
	if !t.Transport.StreamCompatible(t.Protocol) {
		return fmt.Errorf("Stream 仅支持向 TCP 业务目标发送 PROXY 头，外层 TLS 请在隧道版本中设置")
	}
	for _, p := range t.Paths {
		if len(p.HopCandidates) != 0 || p.Mapping != "" || t.Policy == nil && len(p.Hops) != 1 || t.Policy != nil && len(p.Hops) != 0 {
			return fmt.Errorf("Nginx Stream 需指定一个固定出口或独立的出口组")
		}
	}
	return nil
}
func (b *builder) expandStream(t spec.Template, p spec.Path, entry *spec.Listener, policy string) spec.Route {
	exits := p.Hops
	if t.Policy != nil {
		entry.Strategy = t.Policy.Strategy
		exits = t.Policy.Exits
	}
	r := spec.Route{ServiceID: entry.ServiceID, Target: entry.Target, Entry: p.Entry}
	entry.Stream = &spec.StreamLink{Ref: t.StreamProfile}
	for _, id := range exits {
		// Every logical tunnel has its own fixed endpoint and can be stopped
		// independently. A later certificate version prefers the same port.
		scope := identity("stream", policy, entry.ID, id)
		end := b.transit(t, scope, b.nodes[id], b.nodes[p.Entry], entry.Target, "")
		b.listeners[end].Stream = &spec.StreamLink{Ref: t.StreamProfile}
		if r.ListenerIDs == nil {
			r.ListenerIDs = []string{entry.ID, end}
		}
		r.Exits = append(r.Exits, spec.ExitBranch{NodeID: id, ListenerID: end})
	}
	return r
}
func (b *builder) resolveStream(r *spec.Route, l *spec.Listener) error {
	seen := map[string]bool{}
	for i := range r.Exits {
		x := &r.Exits[i]
		x.Endpoint = b.dialEndpoint(l.NodeID, x.ListenerID)
		if seen[x.Endpoint] {
			return fmt.Errorf("Nginx 出口地址重复")
		}
		seen[x.Endpoint] = true
	}
	l.Stream.Branches = slices.Clone(r.Exits)
	return nil
}
