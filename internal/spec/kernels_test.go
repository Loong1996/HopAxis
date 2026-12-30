package spec

import (
	"crypto/rand"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestKernelCommandLocalPolicy(t *testing.T) {
	inv := KernelInventory{OS: "linux", Arch: "arm64", Allowed: []string{"install"}, Manifest: strings.Repeat("a", 64), Items: []KernelStatus{{Driver: "realm", State: "missing", Latest: "2.9.6"}}}
	now := time.Now()
	base := KernelCommand{ID: rand.Text(), Node: "a", Arch: inv.Arch, Release: "dev", Manifest: inv.Manifest, Action: "install", Expected: inv.Fingerprint(), Expires: now.Add(time.Minute), Targets: []KernelTarget{{Node: "a", Driver: "realm", Version: "2.9.6"}}}
	if err := base.Validate(inv, "a", "dev", now); err != nil {
		t.Fatal(err)
	}
	for _, fault := range []string{"unapproved", "different_host", "bad_driver", "bad_version", "expired", "unexpected_action", "dup", "restart", "ready", "wrong_arch", "different_approval", "in_use"} {
		t.Run(fault, func(t *testing.T) {
			v, c := inv, base
			v.Items = slices.Clone(v.Items)
			c.Targets = slices.Clone(c.Targets)
			switch fault {
			case "unapproved":
				v.Allowed = nil
			case "different_host":
				c.Targets[0].Node = "b"
			case "bad_driver":
				c.Targets[0].Driver = "../realm"
			case "bad_version":
				c.Targets[0].Version = "2.9.7"
			case "expired":
				c.Expires = now
			case "unexpected_action":
				c.Action = "shell"
			case "dup":
				c.Targets = append(c.Targets, c.Targets[0])
			case "restart":
				c.Restart = true
			case "ready":
				v.Items[0].State = "ready"
			case "wrong_arch":
				v.Arch, c.Arch = "ppc64le", "ppc64le"
			case "different_approval":
				c.Manifest = strings.Repeat("b", 64)
			case "in_use":
				v.Items[0].Managed = true
				v.Items[0].Active = 1
				v.Allowed = []string{"remove"}
				c.Action, c.Targets[0].Version, c.Restart = "remove", "", true
			}
			c.Expected = v.Fingerprint()
			if c.Validate(v, "a", "dev", now) == nil {
				t.Fatal("unexpected authorization")
			}
		})
	}
}
