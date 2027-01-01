package evidence

import (
	"bytes"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func check(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func TestEncryptedArchive(t *testing.T) {
	dir := t.TempDir()
	a, e := Open(dir, "secret")
	check(t, e)
	now := time.Now().UnixMilli()
	p := Path{Public: "[2001:db8::7]:30011", Account: "account-user", Service: "before", IX: "@ix", Mapping: "port2"}
	v := spec.ConnectionEvent{Session: "livesession", Peer: "192.0.2.8:44509", Local: "192.0.2.5:4001", Protocol: "tcp", Phase: "closed"}
	row := Row{Kind: "connection", Event: &v, Paths: []Path{p}, At: now - 1000, Until: now}
	for range 2 {
		check(t, a.Append("one", []byte("same"), []Row{row}))
	}
	if a.Append("one", []byte("other"), []Row{row}) == nil {
		t.Fatal("credential reuse accepted")
	}
	var sealed []byte
	check(t, a.QueryRow("SELECT sealed FROM records").Scan(&sealed))
	for _, s := range []string{v.Peer, p.Account, p.Public} {
		if bytes.Contains(sealed, []byte(s)) {
			t.Fatal("plaintext in archive")
		}
	}
	f := Filter{From: now - 50, Until: now + 2, IP: "2001:db8::7", Port: 44509, Account: "account-user", Service: "before", IX: "port2"}
	rows, e := a.Search(f, 5)
	check(t, e)
	if len(rows) != 1 || rows[0].Event.Peer != v.Peer {
		t.Fatal(rows)
	}
	check(t, a.Hold([]int64{rows[0].Seq}, "case", false))
	check(t, a.Purge(now+1))
	check(t, a.Close())
	if other, e := Open(dir, "wrong"); e == nil {
		other.Close()
		t.Fatal("wrong credential opened archive")
	}
	a, e = Open(dir, "secret")
	check(t, e)
	defer a.Close()
	f.Case = "case"
	rows, e = a.Search(f, 10)
	check(t, e)
	if len(rows) != 1 {
		t.Fatal("hold removed")
	}
	if a.Hold([]int64{rows[0].Seq}, "wrong", true) == nil {
		t.Fatal("incorrect release")
	}
	check(t, a.Hold([]int64{rows[0].Seq}, "case", true))
	check(t, a.Purge(now+1))
	sum, e := a.Summary()
	check(t, e)
	if sum.Total != 0 {
		t.Fatal(sum)
	}
	check(t, a.Append("two", []byte("test"), []Row{row}))
	_, e = a.Exec("UPDATE records SET sealed=randomblob(100)")
	check(t, e)
	f.Case = ""
	if _, e = a.Search(f, 10); e == nil {
		t.Fatal("tampering not detected")
	}
}

func TestPortHistory(t *testing.T) {
	a, e := Open(t.TempDir(), "key")
	check(t, e)
	defer a.Close()
	p := Path{Entry: "front", Public: "server.example.org:2345", Protocol: "both", Service: "test", Account: "old"}
	check(t, a.Bindings("first", 1, 100, []Path{p}))
	check(t, a.Bindings("first", 2, 120, []Path{p}))
	p.Account = "new"
	check(t, a.Bindings("first", 3, 200, []Path{p}))
	rows, e := a.Search(Filter{From: 125, Until: 199, Port: 2345, Protocol: "udp"}, 10)
	check(t, e)
	if len(rows) != 1 || rows[0].Paths[0].Account != "old" || rows[0].Until != 200 {
		t.Fatal(rows)
	}
	rows, e = a.Search(Filter{From: 201, Until: 220, Port: 2345, Protocol: "tcp"}, 10)
	check(t, e)
	if len(rows) != 1 || rows[0].Paths[0].Account != "new" || rows[0].At != 200 {
		t.Fatal(rows)
	}
	check(t, a.Purge(500))
	rows, e = a.Search(Filter{From: 510, Until: 600}, 10)
	check(t, e)
	if len(rows) != 1 || rows[0].At != 200 {
		t.Fatal("current lease purged")
	}
}
