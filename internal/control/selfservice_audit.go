package control

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Job revisions contain the actual configuration. Record a compact,
// non-reversible link to both versions without copying customer hosts,
// protected resource IDs or DNS restrictions into the event log.
func selfAuditObject(account, id, job string, before, after spec.Catalog) string {
	sources := map[string]bool{}
	summarize := func(c spec.Catalog) string {
		var rows []spec.Service
		for _, v := range c.Services {
			if v.Owner != "selfservice-"+account || id != "" && id != v.ID {
				continue
			}
			rows = append(rows, v)
			sources[selfSourceID(v)] = true
		}
		return fmt.Sprintf("%d:%s", len(rows), memberHash(rows))
	}
	previous, next := summarize(before), summarize(after)
	names := []string{}
	for source := range sources {
		names = append(names, source)
	}
	slices.Sort(names)
	name := strings.Join(names, ",")
	if len(name) > 128 {
		name = fmt.Sprintf("%d:%s", len(names), memberHash(names))
	}
	return fmt.Sprintf("%s/%s/%s source=%s before=%s after=%s", account, id, job, name, previous, next)
}
