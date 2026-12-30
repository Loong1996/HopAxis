package planner

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestTargetHealthExitSeparation(t *testing.T) {
	c := exitsCatalog()
	c.Templates[0].Protocol = "tcp"
	first := &c.Services[0]
	first.Targets = &spec.TargetPool{Strategy: "failover", Addresses: []string{first.Target, "backup.example.test:5432"}, KeepSessions: true, ProbeSeconds: 10}
	for i := range c.Nodes {
		if c.Nodes[i].ID == "x" || c.Nodes[i].ID == "y" {
			c.Nodes[i].Pool = "23007-23010"
		}
	}
	copy := *first
	copy.ID = "extra"
	copy.Port++
	copy.Targets = nil
	c.Services = append(c.Services, copy)
	p := must(t, c)
	if len(p.Listeners) != 8 {
		t.Fatalf("expected 4 entries, 2 dedicated exits and 2 shared exits, got %d", len(p.Listeners))
	}
	var dedicated []string
	for _, l := range p.Listeners {
		if l.Role == "entry" {
			continue
		}
		if l.DrainService != "" {
			if l.DrainService != c.Services[0].ID || len(l.Tunnel.Targets) != 2 || !l.Requires24() {
				t.Fatal(l)
			}
			dedicated = append(dedicated, l.ID)
		} else if len(l.Tunnel.Targets) != 1 {
			t.Fatal("unrelated service acquired extra targets")
		}
	}
	if len(dedicated) != 2 {
		t.Fatal(dedicated)
	}
	c.Services[0].Target = "new.example.test:443"
	c.Services[0].Targets.Addresses = []string{c.Services[0].Target, "backup.example.test:5432"}
	q := must(t, c, p)
	for _, id := range dedicated {
		var found bool
		for _, l := range q.Listeners {
			if l.ID == id && l.DrainService == c.Services[0].ID {
				found = true
			}
		}
		if !found {
			t.Fatal("no stable dedicated relay", id)
		}
	}
	c.Templates[0].Protocol = "udp"
	reject(t, c, "TCP")
}
