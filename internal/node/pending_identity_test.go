package node

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func TestRecoveryIdentityOnlySameUnusedKey(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := persist.Open(dir, "node", nodeSchema)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	csr, key, err := identity.CSR("a", "")
	if err != nil {
		t.Fatal(err)
	}
	req, _ := x509.ParseCertificateRequest(csr)
	expected := identity.Hash(string(req.RawSubjectPublicKeyInfo))
	pin := identity.Hash("pinned")
	a := enrollment{ID: "a", Pin: pin, Pair: identity.Pair{Key: key}}
	save := func() {
		t.Helper()
		if err := persist.Save(db, "identity", a); err != nil {
			t.Fatal(err)
		}
	}
	save()
	check := func(id, controller, bound string, ok bool) {
		t.Helper()
		got, e := RecoveryIdentity(dir, id, controller, bound)
		if ok && (e != nil || got != expected) || !ok && (e == nil || got != "") {
			t.Fatalf("recovery %v: %v", ok, e)
		}
	}
	check("a", pin, "", true)
	check("wrong", pin, "", false)
	check("a", identity.Hash("unrelated"), "", false)
	check("a", pin, identity.Hash("another key"), false)
	check("a", pin, expected, true)
	ca, err := identity.Authority("recovery-test")
	if err != nil {
		t.Fatal(err)
	}
	if a.Pair.Cert, err = ca.Client("a", csr); err != nil {
		t.Fatal(err)
	}
	save()
	check("a", pin, "", false)
	check("a", pin, expected, true)
	if _, err = db.Exec("INSERT INTO outbox(seq,payload) VALUES(1,?)", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	check("a", pin, expected, false)
	var after enrollment
	if err = persist.Load(db, "identity", &after); err != nil || after != a {
		t.Fatal("changed local identity")
	}
}
