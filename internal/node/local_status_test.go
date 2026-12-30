package node

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func TestLocalStatusLongPathAndRecovery(t *testing.T) {
	o := Options{ID: "entry", Fingerprint: strings.Repeat("e", 64), Version: "dev"}
	o.Driver.DataDir = filepath.Join(t.TempDir(), strings.Repeat("测试", 20))
	if err := os.Mkdir(o.Driver.DataDir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(o.Driver.DataDir, statusSocket)
	if len(path) < 108 {
		t.Fatal("expected long socket address")
	}
	begin := func(enrolled bool) *localStatus {
		t.Helper()
		local, err := listenLocal(o, enrolled)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSocket == 0 || info.Mode().Perm() != 0600 {
			t.Fatal("socket must remain private inside the data directory", err)
		}
		return local
	}
	r := LocalCheck{ID: o.ID, Fingerprint: o.Fingerprint, Version: o.Version}
	want := func(s string, ok bool) {
		t.Helper()
		p, e := CheckLocal(o.Driver.DataDir, r)
		if p != s || (e == nil) != ok {
			t.Fatalf("expected %q success=%v, got %q %v", s, ok, p, e)
		}
	}
	local := begin(false)
	want("pending", false)
	r.Retry = identity.Random()
	want("pending", true)
	local.registered()
	want("incompatible", false)
	r.Retry = ""
	local.heartbeat([]string{"native"}, true)
	want("online", true)
	local.close()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("socket leaked", err)
	}
	// Simulate a killed process leaving its socket behind.
	name, release, err := localAddress(path)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: name})
	release()
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()
	restarted := begin(true)
	want("enrolled", false)
	restarted.heartbeat([]string{"native"}, true)
	r.Since = time.Now().Unix() + 1
	want("enrolled", false)
	r.Since = 0
	want("online", true)
	// Neither shutdown nor a subsequent start may unlink a replacement file.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	restarted.close()
	if s, err := listenLocal(o, true); err == nil {
		s.close()
		t.Fatal("accepted an occupied local socket path")
	}
	if val, err := os.ReadFile(path); err != nil || string(val) != "keep" {
		t.Fatal("unrelated file changed", err)
	}
}

func TestLocalStatusMissingDoesNotSendEmptyToken(t *testing.T) {
	file := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(file, []byte(" \n"), 0600); err != nil {
		t.Fatal(err)
	}
	n := Node{o: Options{ID: "test", TokenFile: file, LocalStatus: true}}
	if err := n.register(t.Context()); !errors.Is(err, errWaitingToken) {
		t.Fatalf("empty credential should wait locally, got %v", err)
	}
}
