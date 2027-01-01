package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

func TestRefreshStandaloneCommand(t *testing.T) {
	f := fakeSupervisor(t, updatecenter.Controller, true)
	s := f.s
	s.candidate = s.root + "/usr/local/bin/hopaxis"
	const old = "v2.10.0"
	const next = "v2.14.0"
	f.put(s.candidate, old, 0755)
	f.put(s.cliRecord(), supervisorHash(old)+"\n", 0600)
	change := func(bin string) error { return s.refreshCommand(t.Context(), strings.NewReader(bin), next) }
	if change("wrong") == nil {
		t.Fatal("accepted wrong binary")
	}
	marker := s.root + "/etc/hopaxis/node.env"
	f.put(marker, "", 0600)
	if change(next) == nil {
		t.Fatal("native shared launcher replaced")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	f.put(s.unit, "ExecStart="+s.candidate+" update-host", 0644)
	if change(next) == nil {
		t.Fatal("old shared supervisor launcher replaced")
	}
	if e := os.Remove(s.unit); e != nil {
		t.Fatal(e)
	}
	if err := change(next); err != nil {
		t.Fatal(err)
	}
	if digest, e := s.standaloneCommand(); e != nil || digest != supervisorHash(next) {
		t.Fatal("wrong receipt", e)
	}
	f.put(s.candidate, "foreign", 0755)
	if change(next) == nil {
		t.Fatal("modified CLI overwritten")
	}
}
