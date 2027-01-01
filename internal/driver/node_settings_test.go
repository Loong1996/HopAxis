//go:build unix

package driver

import (
	"errors"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestNodeSettingsLocalManifest(t *testing.T) {
	write := externalTestFile(t)
	m := externalTestManager(t)
	x := spec.NodeTransport{Name: "local-a", Target: "192.0.2.1:8889", Protocol: "both", Local: "127.0.0.1:29001"}
	write("[" + externalRecord(x.Target, x.Local) + "]")
	save := func() error { return nil }
	test := func(item spec.NodeTransport) error {
		return m.ApplyNodeSettings(spec.NodeSettings{Transports: []spec.NodeTransport{item}}, save)
	}
	if e := test(x); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 3; i++ {
		y := x
		switch i {
		case 0:
			y.Local = "127.0.0.1:29002"
		case 1:
			y.Health = "tcp"
		case 2:
			y.Target = "192.0.2.2:8889"
		}
		if e := test(y); e == nil || e.Error() != "transport" {
			t.Fatal("local ceiling", i, e)
		}
	}
	if e := m.ApplyNodeSettings(spec.NodeSettings{}, func() error { return errors.New("unavailable") }); e == nil || len(m.nodeSettings.Transports) != 1 {
		t.Fatal("failed commit was published")
	}
	write("[]")
	if rows, e := selectedProfiles(m.nodeSettings); e == nil || len(rows) > 0 {
		t.Fatal("broken local manifest expanded panel authority")
	}
}
