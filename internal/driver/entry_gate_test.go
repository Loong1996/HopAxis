package driver

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestEntryGateConnectionLifecycle(t *testing.T) {
	m := manager(t, Options{})
	a, b := rule(t, "a", echo(t)), rule(t, "b", echo(t))
	apply(t, m, a, b)
	client := dial(t, "tcp", endpoint(a))
	defer client.Close()
	if e := roundtrip(client, []byte("first")); e != nil {
		t.Fatal(e)
	}
	denied := func() {
		t.Helper()
		c := dial(t, "tcp", endpoint(a))
		defer c.Close()
		if roundtrip(c, []byte("denied")) == nil {
			t.Fatal("gate bypass")
		}
		ping(t, endpoint(b), 38)
	}
	g := spec.EntryGate{Quota: []string{"a"}}
	m.SetEntryGate(g)
	denied()
	if e := roundtrip(client, []byte("live")); e != nil {
		t.Fatal("active stream lost", e)
	}
	g.Stop = []string{"a"}
	m.SetEntryGate(g)
	if roundtrip(client, []byte("group off")) == nil {
		t.Fatal("manual stop ignored")
	}
	g.Stop = nil
	m.SetEntryGate(g)
	denied()
	m.SetEntryGate(spec.EntryGate{})
	ping(t, endpoint(a), 73)
}
