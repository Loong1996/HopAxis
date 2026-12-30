package driver

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func syntheticBundle(t *testing.T, fault string) *bytes.Buffer {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	writer := tar.NewWriter(gz)
	names := []string{"realm", "gost", "LICENSE.realm", "LICENSE.gost"}
	switch fault {
	case "duplicate":
		names = append(names, "realm")
	case "path":
		names[0] = "../executable"
	case "missing":
		names = names[:3]
	case "extra":
		names = append(names, "config")
	}
	for _, name := range names {
		payload := []byte{127, 69, 76, 70, 2, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 2, 0, 183, 0}
		if fault == "arch" && name == "realm" {
			payload[18] = 62
		}
		h := &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0777, Size: int64(len(payload))}
		if fault == "link" && name == "gost" {
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, "/unknown", 0
			payload = nil
		}
		if err := writer.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(writer.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return &data
}
func TestKernelArchiveBoundaries(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	targets := []spec.KernelTarget{{Driver: "realm"}}
	for _, fault := range []string{"duplicate", "link", "path", "missing", "extra", "arch", "cancelled"} {
		t.Run(fault, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if fault == "cancelled" {
				cancel()
			}
			if _, e := unpackKernel(ctx, root, syntheticBundle(t, fault), "arm64", targets); e == nil {
				t.Fatal("unsafe archive accepted")
			}
			files, e := os.ReadDir(dir)
			if e != nil || len(files) != 0 {
				t.Fatalf("staging leak %v %v", files, e)
			}
		})
	}
	result, e := unpackKernel(t.Context(), root, syntheticBundle(t, ""), "arm64", targets)
	if e != nil || len(result) != 1 || result["realm"].Digest == "" {
		t.Fatal(e, result)
	}
	folder := filepath.Join(dir, result["realm"].ID)
	for _, name := range []string{"realm", "LICENSE.realm"} {
		info, err := os.Stat(filepath.Join(folder, name))
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatalf("unsafe staged file %s", name)
		}
	}
	if _, err := os.Stat(filepath.Join(folder, "gost")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("installed an unselected worker")
	}
}

func TestKernelSelectorAndHints(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	set, e := unpackKernel(t.Context(), root, syntheticBundle(t, ""), "arm64", []spec.KernelTarget{{Driver: "realm"}})
	if e != nil {
		t.Fatal(e)
	}
	idx := kernelIndex{Last: rand.Text(), Current: set}
	if e = persistKernelIndex(root, idx); e != nil {
		t.Fatal(e)
	}
	back, e := loadKernelIndex(dir)
	if e != nil || back.Last != idx.Last || back.Current["realm"] != set["realm"] {
		t.Fatal("selector recovery", e)
	}
	idx.Current["realm"] = kernelEntry{ID: "../realm", Version: RealmVersion, Digest: set["realm"].Digest}
	if e = persistKernelIndex(root, idx); e != nil {
		t.Fatal(e)
	}
	if _, e = loadKernelIndex(dir); e == nil {
		t.Fatal("accepted unsafe pointer")
	}
	if e = root.Remove(kernelIndexName); e != nil {
		t.Fatal(e)
	}
	if e = root.Symlink("elsewhere", kernelIndexName); e != nil {
		t.Fatal(e)
	}
	if _, e = loadKernelIndex(dir); e == nil {
		t.Fatal("accepted symlink pointer")
	}
}

func TestKernelReloadConcurrency(t *testing.T) {
	m, err := New(Options{DataDir: t.TempDir(), RealmPath: filepath.Join(t.TempDir(), "no-realm"), GOSTPath: filepath.Join(t.TempDir(), "no-gost")})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	done := make(chan error, 1)
	go func() { done <- m.RefreshKernels(t.Context()) }()
	for range 40 {
		items, checked := m.KernelItems("dev")
		if checked.IsZero() || len(items) != len(spec.KernelNames()) || !slices.Contains(m.Capabilities(), "gost-relay") {
			t.Fatal("invalid concurrent snapshot")
		}
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(m.RefreshKernels(ctx), context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}
