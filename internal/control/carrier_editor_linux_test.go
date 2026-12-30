//go:build linux && hopaxis_isolated

package control

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The test harness and ephemeral material live only on the networkless
// container's tmpfs. Browser actions use the normal dashboard and API.
// A local trigger can only replay random data to our own confirmed listeners.
func TestCarrierEditorLab(t *testing.T) {
	if os.Getenv("HOPAXIS_LAB_EDITOR") != "1" {
		t.Skip("run scripts/test_carrier_editor.py")
	}
	root, err := os.MkdirTemp("", "hopaxis-editor-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	if err = os.WriteFile("/tmp/active-test", []byte(root), 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove("/tmp/active-test")
	emit := func(path string, v any) {
		raw, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		tmp := filepath.Join(root, "temporary")
		if e = os.WriteFile(tmp, raw, 0600); e != nil {
			t.Fatal(e)
		}
		if e = os.Rename(tmp, filepath.Join(root, path)); e != nil {
			t.Fatal(e)
		}
	}
	l := newPathLab(t, "a", "b", "ix", "second", "x", "y")
	l.ready(spec.StreamFeature)
	if os.Getenv("HOPAXIS_TEST_FXP") == "yes" {
		l.ready(spec.FXPRouteFeature)
	}
	for i := range 2 {
		l.c.Nodes[i].Pool = "20001-20004"
		ca, e := identity.Authority("local-test")
		if e != nil {
			t.Fatal(e)
		}
		srv, e := ca.Server("relay.test", "relay.test")
		if e != nil {
			t.Fatal(e)
		}
		emit(fmt.Sprintf("pem%d", i), map[string]string{"certificate": srv.Cert + ca.Cert, "key": srv.Key})
	}
	l.c.EntryGroups = []spec.EntryGroup{{ID: "fronts", Name: "入口组", Nodes: []string{"a", "b"}}}
	l.c.ExitGroups = []spec.ExitGroup{{ID: "ends", Name: "出口组", Nodes: []string{"x", "y"}}}
	l.apply()
	u, err := url.Parse(l.server.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil || host != "127.0.0.1" {
		t.Fatal("requires loopback")
	}
	emit("ready", map[string]string{"port": port, "target": l.target})
	count := 0
	for deadline := time.Now().Add(280 * time.Second); time.Now().Before(deadline); {
		time.Sleep(120 * time.Millisecond)
		file := filepath.Join(root, "request")
		raw, e := os.ReadFile(file)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			t.Fatal(e)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if string(raw) == "finish" {
			if count < 2 {
				t.Fatal("no browser checks")
			}
			t.Logf("%d browser-driven checks, %d TCP/UDP bytes", count, l.sent.Load())
			return
		}
		if string(raw) != "echo" {
			t.Fatal("unexpected fixture action")
		}
		st, e := l.s.state("", true)
		if e != nil || len(st.Plan.Routes) == 0 {
			t.Fatal("no confirmed entry", e)
		}
		before := l.sent.Load()
		for _, r := range st.Plan.Routes {
			if r.Target != l.target || r.Entry != "a" && r.Entry != "b" {
				t.Fatal("unexpected endpoint")
			}
			l.transfer(r.Endpoint, true)
		}
		count++
		if l.sent.Load()-before != int64(len(st.Plan.Routes))*2048 {
			t.Fatal("duplicate or lost data")
		}
		emit(fmt.Sprintf("reply%d", count), map[string]any{"routes": len(st.Plan.Routes), "listeners": len(st.Plan.Listeners), "bytes": l.sent.Load() - before, "revision": st.Revision})
	}
	t.Fatal("browser timeout")
}
