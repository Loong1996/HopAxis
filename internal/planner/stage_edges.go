package planner

import (
	"errors"
	"net/netip"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func (b *builder) bindStageEdges(c spec.Catalog, p *spec.Plan) error {
	services := map[string]spec.Service{}
	for _, s := range c.Services {
		if strings.HasPrefix(s.Owner, "forward-group/") && strings.HasPrefix(s.ID, "ha-fg-") {
			services[s.ID] = s
		} else if s.NextStage != "" {
			return errors.New("仅转发组可声明内部衔接段")
		}
	}
	if len(services) == 0 {
		return nil
	}
	refs := map[string][]spec.Route{}
	for _, r := range p.Routes {
		if _, ok := services[r.ServiceID]; ok {
			refs[r.ServiceID] = append(refs[r.ServiceID], r)
		}
	}
	listeners := make(map[string]*spec.Listener, len(p.Listeners))
	for i, l := range p.Listeners {
		listeners[l.ID] = &p.Listeners[i]
		if s, ok := services[l.ServiceID]; ok && l.Role == "entry" && strings.HasPrefix(s.TemplateID, "ha-fg-") && l.SpeedAllowed() {
			p.Listeners[i].GroupReceiver = true
		}
	}
	for _, r := range p.Routes {
		s := services[r.ServiceID]
		if s.NextStage == "" {
			continue
		}
		target, ok := services[s.NextStage]
		if !ok || s.ID == s.NextStage || s.Owner != target.Owner || !strings.HasPrefix(target.TemplateID, "ha-fg-") || len(refs[s.NextStage]) != 1 {
			return errors.New("转发组引用的下游子规则已变化")
		}
		dest := refs[s.NextStage][0]
		src, dst := listeners[r.ListenerIDs[len(r.ListenerIDs)-1]], listeners[dest.ListenerIDs[0]]
		if src == nil || dst == nil || src.NodeID == dst.NodeID || dst.Role != "entry" || s.Target != b.dialEndpoint(src.NodeID, dst.ID) {
			return errors.New("转发组的内部连接地址已变化，请先暂停并同步路径")
		}
		n := b.nodes[src.NodeID]
		if n == nil || !n.source.IsValid() || !slices.Contains(dst.Allow, netip.PrefixFrom(n.source, n.source.BitLen()).String()) {
			return errors.New("转发组的相邻来源授权已变化，请先暂停并同步路径")
		}
		if !src.SpeedAllowed() || !dst.SpeedAllowed() || len(r.Exits) > 1 || len(r.RelayPaths) > 0 {
			continue
		}
		edge := spec.StageEdge{Listener: dst.ID, Endpoint: s.Target}
		if !slices.Contains(src.StageEdges, edge) {
			src.StageEdges = append(src.StageEdges, edge)
		}
	}
	return nil
}
