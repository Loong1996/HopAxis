package planner

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestScalePlanner(t *testing.T) {
	if os.Getenv("HOPAXIS_SCALE") != "1" {
		t.Skip("set HOPAXIS_SCALE=1 to run the large catalog test")
	}
	const services = 10000
	for _, nodes := range []int{1, 1000} {
		t.Run(fmt.Sprintf("%d-nodes", nodes), func(t *testing.T) {
			var c spec.Catalog
			for i := range nodes {
				id := fmt.Sprintf("n%04d", i)
				c.Nodes = append(c.Nodes, spec.Node{ID: id, Address: id + ".test", Pool: "20000-29999"})
				c.Templates = append(c.Templates, spec.Template{ID: id, Driver: "native", Protocol: "tcp", Meter: true,
					Paths: []spec.Path{{Entry: id}}, Allow: []string{"192.0.2.0/24"}})
			}
			for i := range services {
				c.Services = append(c.Services, spec.Service{ID: fmt.Sprintf("s%05d", i), TemplateID: c.Nodes[i/(services/nodes)].ID,
					Target: fmt.Sprintf("198.51.100.1:%d", 10000+i)})
			}
			build := func(label string, old spec.Plan, changes int) spec.Plan {
				t.Helper()
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				start := time.Now()
				p, err := Build(c, old)
				elapsed := time.Since(start)
				runtime.ReadMemStats(&after)
				t.Logf("%s duration=%v alloc=%.2fMiB", label, elapsed, float64(after.TotalAlloc-before.TotalAlloc)/(1<<20))
				if err != nil {
					t.Fatal(err)
				}
				if len(p.Listeners) != services || len(p.Routes) != services || len(p.Changes) != changes {
					t.Fatalf("%s: listeners=%d routes=%d changes=%d", label, len(p.Listeners), len(p.Routes), len(p.Changes))
				}
				for i, r := range p.Routes {
					if r.Entry != c.Services[i].TemplateID || r.ServiceID != c.Services[i].ID || r.Target != c.Services[i].Target ||
						r.Port != 20000+i%(services/nodes) {
						t.Fatalf("route %d changed entry, target or port: %+v", i, r)
					}
				}
				return p
			}
			first := build("initial", spec.Plan{}, services)
			if len(first.Order) != nodes || len(build("unchanged", first, 0).Order) != 0 {
				t.Fatal("unexpected node rollout order")
			}
			last := &c.Services[services-1]
			last.Target = "203.0.113.1:443"
			if changed := build("one change", first, 1); !slices.Equal(changed.Order, []string{last.TemplateID}) {
				t.Fatalf("unexpected affected nodes: %v", changed.Order)
			}
			if nodes == 1000 {
				for i := services; i < spec.MaxServices; i++ {
					c.Services = append(c.Services, spec.Service{ID: fmt.Sprintf("s%05d", i), TemplateID: c.Nodes[i%nodes].ID,
						Target: fmt.Sprintf("198.51.100.1:%d", 10000+i)})
				}
				if p, err := Build(c, first); err != nil || len(p.Listeners) != spec.MaxServices {
					t.Fatalf("catalog at limit: listeners=%d error=%v", len(p.Listeners), err)
				}
				c.Services = append(c.Services, spec.Service{ID: "overflow", TemplateID: c.Nodes[0].ID, Target: "203.0.113.2:443"})
				if p, err := Build(c, first); err == nil || len(p.Listeners) != 0 || len(p.Routes) != 0 {
					t.Fatal("expected rejection without a partial plan above the catalog limit")
				}
			}
		})
	}
}
