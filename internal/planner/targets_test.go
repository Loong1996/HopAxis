package planner

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"reflect"
	"slices"
	"testing"
)

func TestPoolTargetsAndRelayACL(t *testing.T) {
	for _, driver := range []string{"native", "gost"} {
		t.Run(driver, func(t *testing.T) {
			c := direct()
			if driver == "gost" {
				c = south()
				c.Templates[0].Driver = "gost"
			}
			pool := &spec.TargetPool{Strategy: "round_robin", Addresses: []string{"HK.EXAMPLE.ORG:443", "backup.test:443", "b2.test:80"}}
			c.Services[0].Targets = pool
			p := must(t, c)
			if pool.Addresses[0] != "HK.EXAMPLE.ORG:443" {
				t.Fatal("input modified")
			}
			for _, l := range p.Listeners {
				if l.Role == "entry" {
					if l.Targets == nil || l.Targets.Addresses[0] != "hk.example.org:443" {
						t.Fatal("target pool not applied")
					}
				} else if !slices.Equal(l.Tunnel.Targets, []string{"b2.test:80", "backup.test:443", "hk.example.org:443"}) {
					t.Fatal(l.Tunnel.Targets)
				}
			}
			cp := must(t, c, p)
			if len(cp.Changes) > 0 {
				t.Fatalf("unstable pool: %v", cp.Changes)
			}
			pool.Strategy = "ip_hash"
			cp = must(t, c, p)
			if len(cp.Changes) == 0 || reflect.DeepEqual(p.Listeners, cp.Listeners) {
				t.Fatal("pool policy change missing")
			}
			pool.Addresses[1] = "a.example.net:10001"
			reject(t, c, "循环")
			pool.Addresses[1] = "hk.example.org:443"
			reject(t, c, "重复")
			pool.Addresses[1] = "backup.test:443"
			pool.Addresses[0] = "wrong.test:443"
			reject(t, c, "首项")
			pool.Addresses[0] = "hk.example.org:443"
			pool.Strategy = "other"
			reject(t, c, "调度")
		})
	}
}
