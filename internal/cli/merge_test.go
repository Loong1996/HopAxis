package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/control"
)

func TestMergeLocalFormat(t *testing.T) {
	db := "SQLite format 3\x00" + strings.Repeat("b", 4096)
	json := `{"nodes":[{"id":"base"}]}`
	sealed := "age-encryption.org/v1\n" + strings.Repeat("p", 50)
	private := "private-synthetic-fixture"
	for _, v := range []struct {
		body    string
		request control.MergeRequest
		allowed bool
	}{
		{db, control.MergeRequest{Format: "catalog", Source: "trustedName"}, false},
		{db, control.MergeRequest{Format: "backup", Passphrase: private}, false},
		{db, control.MergeRequest{Format: "backup"}, false},
		{db, control.MergeRequest{Format: "backup", Plain: true}, true},
		{json, control.MergeRequest{Format: "catalog"}, false},
		{json, control.MergeRequest{Format: "catalog", Source: "old"}, true},
		{sealed, control.MergeRequest{Format: "backup", Plain: true}, false},
		{sealed, control.MergeRequest{Format: "backup", Passphrase: private}, true},
		{sealed, control.MergeRequest{Format: "backup", Plain: true, Passphrase: private}, false},
	} {
		e := mergeLocalFormat(bytes.NewReader([]byte(v.body)), int64(len(v.body)), v.request)
		if (e == nil) != v.allowed {
			t.Error(v.request.Format, v.allowed, e)
		}
	}
	dir := t.TempDir()
	pwd := filepath.Join(dir, "otp")
	if e := os.WriteFile(pwd, []byte(private), 0600); e != nil {
		t.Fatal(e)
	}
	if v, e := mergeSecret(pwd); e != nil || v != private {
		t.Fatal("private file rejected", e)
	}
	alias := filepath.Join(dir, "alias")
	if e := os.Symlink(pwd, alias); e != nil {
		t.Fatal(e)
	}
	if _, e := mergeSecret(alias); e == nil {
		t.Fatal("accepted a symlink")
	}
	if e := os.Chmod(pwd, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e := mergeSecret(pwd); e == nil {
		t.Fatal("accepted a public secret file")
	}
}
