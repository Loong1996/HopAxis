package control

import (
	"context"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The console also allows adding a new template and its first live rule in
// one preview. Resolve only the upstream names of these pairs, not targets.
// No temporary listeners, probe credentials, persisted answers or jobs are
// created by preview. Called with Server.mu; never hold it across DNS.
func (s *Server) prepareIXDraft(cur snapshot, c spec.Catalog) (snapshot, ixBook, error) {
	c, err := planner.ResolveCatalog(c)
	if err != nil {
		return cur, nil, problem(422, err.Error())
	}
	live := map[string]bool{}
	for _, svc := range c.Services {
		if !svc.Disabled {
			live[svc.TemplateID] = true
		}
	}
	c.Templates = slices.DeleteFunc(slices.Clone(c.Templates), func(t spec.Template) bool { return !live[t.ID] })
	links := planner.AutomaticIX(c)
	domains := map[string]bool{}
	for k, e := range links {
		if net.ParseIP(e.Domain) != nil || len(cur.Plan.IXSources[k]) > 0 {
			continue
		}
		if _, ok := getNode(cur.Catalog, e.From); !ok {
			continue
		}
		domains[e.Domain] = true
	}
	if len(domains) > 8 {
		return cur, nil, problem(422, "请先保存模板，等待域名自动解析后再批量开通线路")
	}
	if len(domains) == 0 {
		return cur, nil, problem(422, "请先保存上游节点和模板，等待自动核验出站源 IP")
	}
	if s.ix.drafts >= 4 {
		return cur, nil, problem(429, "正在解析节点域名，请稍后重新预览")
	}
	work := ixDNSWork{resolver: s.ix.resolver, domains: slices.Sorted(maps.Keys(domains))}
	s.ix.drafts++
	s.mu.Unlock()
	now := time.Now().UTC()
	results := work.lookup(context.Background(), now)
	s.mu.Lock()
	s.ix.drafts--
	fresh, err := current(s.db)
	if err != nil {
		return fresh, nil, err
	}
	if fresh.Revision != cur.Revision {
		return fresh, nil, problem(409, "配置已有更新，请刷新后重新预览")
	}
	var seeds ixBook
	for k, e := range links {
		if len(fresh.Plan.IXSources[k]) > 0 {
			continue
		}
		i, exists := slices.BinarySearch(work.domains, e.Domain)
		if !exists {
			continue
		}
		v := ixState{edge: e, want: ixRecord{From: e.From, To: e.To}}
		f := results[i].IPv4
		if strings.Contains(e.Bind, ":") {
			f = results[i].IPv6
		}
		if !v.rememberDNS(f, now) {
			continue
		}
		if fresh.Plan.IXSources == nil {
			fresh.Plan.IXSources = map[string][]string{}
		}
		if seeds == nil {
			seeds = ixBook{}
		}
		seeds[k] = v.want
		fresh.Plan.IXSources[k] = v.want.sources()
	}
	return fresh, seeds, nil
}

func (work ixDNSWork) lookup(ctx context.Context, now time.Time) []access.Record {
	if work.resolver == nil {
		work.resolver = net.DefaultResolver
	}
	queries, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	results := make([]access.Record, len(work.domains))
	for i, domain := range work.domains {
		wg.Go(func() { results[i] = access.Record{}.Refresh(queries, work.resolver, domain, now) })
	}
	wg.Wait()
	return results
}
