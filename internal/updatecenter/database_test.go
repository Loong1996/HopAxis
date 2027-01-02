package updatecenter

import (
	"strings"
	"testing"
	"time"
)

func TestManagedDatabaseMailbox(t *testing.T) {
	dir := t.TempDir()
	st := Status{Role: Controller, Mode: Docker, Phase: Idle, Generation: "test-docker-setup", Version: "v2.17.0", Updated: time.Now()}
	if err := writeJSON(dir, stateFile, st, 0600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"v2.16.0", "v2.17.0"} {
		if err := writeJSON(dir, portFile, PortState{Panel: 9800, Generation: st.Generation, Supervisor: v}, 0600); err != nil {
			t.Fatal(err)
		}
		if _, ok := CanProvision(dir); ok != (v == "v2.17.0") {
			t.Fatal("supervisor negotiation", v)
		}
	}
	if _, err := Provision(dir, "mysql:latest"); err == nil {
		t.Fatal("arbitrary image")
	}
	q, err := Provision(dir, "mysql")
	if err != nil || q.State != "pending" {
		t.Fatal(q, err)
	}
	if again, e := Provision(dir, "mysql"); e != nil || again != q {
		t.Fatal("duplicate request")
	}
	if _, e := Provision(dir, "postgres"); e == nil {
		t.Fatal("competing request")
	}
	d := composePlatform{DockerConfig: DockerConfig{Project: "hopaxis-panel", StateDir: t.TempDir()}, base: panelBase{host: 9800, marker: "installation"}}
	for _, driver := range []string{"mysql", "postgres"} {
		args, e := d.databaseArgs(driver)
		if e != nil {
			t.Fatal(e)
		}
		cmd := " " + strings.Join(args, " ") + " "
		if !strings.Contains(cmd, " --network none ") || strings.Contains(cmd, " --publish ") || strings.Contains(cmd, " -p ") || !strings.Contains(cmd, "volume-subpath=managed/"+driver+",") || strings.Contains(cmd, "PASSWORD=") {
			t.Fatal("managed database is not private")
		}
	}
}
