package updater

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Exercise the exact Linux service layout without chown, privileged test
// processes, or any access to the host's actual /var/lib directories.
type serviceEntry struct {
	os.FileInfo
	mode os.FileMode
	uid  uint32
}

func (e serviceEntry) Mode() os.FileMode { return e.mode }
func (e serviceEntry) IsDir() bool       { return e.mode.IsDir() }
func (e serviceEntry) Sys() any          { return &syscall.Stat_t{Uid: e.uid} }

func TestSystemdNodeDirectory(t *testing.T) {
	const target = "/var/lib/private/hopaxis/node"
	const relative = "../private/hopaxis/node"
	user := uint32(os.Geteuid())
	root := serviceEntry{mode: os.ModeDir | 0755}
	link := serviceEntry{mode: os.ModeSymlink | 0777}
	node := serviceEntry{mode: os.ModeDir | 0700, uid: user}
	layout := map[string]serviceEntry{
		"/var": root, "/var/lib": root, "/var/lib/hopaxis": root,
		"/var/lib/private": root, "/var/lib/private/hopaxis": root, target: node,
	}
	lstat := func(path string) (os.FileInfo, error) {
		if item, ok := layout[path]; ok {
			return item, nil
		}
		return nil, os.ErrNotExist
	}
	for _, accepted := range []string{relative, target} {
		if !systemdNodeDirectory(link, accepted, lstat) {
			t.Fatal("rejected systemd state directory", accepted)
		}
	}
	for _, bad := range []string{"", "node", "/tmp/node", "../private/hopaxis/controller", target + "/.",
		"../../lib/private/hopaxis/node", "../private/../private/hopaxis/node"} {
		if systemdNodeDirectory(link, bad, lstat) {
			t.Fatal("accepted unexpected link", bad)
		}
	}
	if systemdNodeDirectory(serviceEntry{mode: link.mode, uid: 1000}, relative, lstat) ||
		systemdNodeDirectory(root, relative, lstat) {
		t.Fatal("accepted link with wrong owner or type")
	}
	for path, original := range layout {
		if user != 0 {
			// Both owners are valid for ordinary data directories. A
			// systemd link and its private target have distinct owners.
			wrongOwner := user
			if path == target {
				wrongOwner = 0
			}
			layout[path] = serviceEntry{mode: original.mode, uid: wrongOwner}
			if systemdNodeDirectory(link, relative, lstat) {
				t.Fatal("accepted wrong owner on", path)
			}
		}
		for _, bad := range []serviceEntry{
			link, {mode: 0700}, {mode: os.ModeDir | 0770}, {mode: os.ModeDir | 0702},
			{mode: os.ModeDir | os.ModeSetgid | 0700}, {mode: original.mode, uid: user + 1},
		} {
			layout[path] = bad
			if systemdNodeDirectory(link, relative, lstat) {
				t.Fatalf("accepted unsafe %s %s uid=%d", path, bad.mode, bad.uid)
			}
		}
		delete(layout, path)
		if systemdNodeDirectory(link, relative, lstat) {
			t.Fatal("accepted missing path", path)
		}
		layout[path] = original
	}
	layout[target] = serviceEntry{mode: os.ModeDir | 0750, uid: user}
	if systemdNodeDirectory(link, relative, lstat) {
		t.Fatal("accepted a group-readable private target")
	}
}

func TestNodeDirectoryRefusesOtherSymlinks(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "private", "hopaxis", "node")
	link := filepath.Join(base, "hopaxis", "node")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../private/hopaxis/node", link); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "/", "/."} {
		if _, err := read(target + suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := read(link + suffix); err == nil {
			t.Fatal("accepted a non-systemd state symlink", suffix)
		}
	}
}
