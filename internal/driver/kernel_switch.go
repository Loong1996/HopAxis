package driver

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var errKernelArchive = errors.New("外置内核包缺失、架构错误或归档格式不符")
var errKernelCheck = errors.New("外置内核程序版本或权限检查失败，保留原版本")

func kernelELF(file *os.File, arch string) bool {
	var hdr [20]byte
	if _, e := file.ReadAt(hdr[:], 0); e != nil {
		return false
	}
	machines := map[string]byte{"amd64": 62, "arm64": 183, "armv7": 40}
	class := byte(2)
	if arch == "armv7" {
		class = 1
	}
	return machines[arch] != 0 && string(hdr[:4]) == "\x7fELF" && hdr[4] == class && hdr[5] == 1 && hdr[6] == 1 &&
		(hdr[16] == 2 || hdr[16] == 3) && hdr[17] == 0 && hdr[18] == machines[arch] && hdr[19] == 0
}

func removeKernelObject(root *os.Root, name string, entry kernelEntry) {
	if !kernelObject.MatchString(entry.ID) || KernelVersion(name) == "" {
		return
	}
	info, err := root.Lstat(entry.ID)
	if err != nil || !info.IsDir() {
		return
	}
	// Only files published by this installer. Never remove a user's system
	// executable, a mount or an unrelated object under a data volume.
	for _, asset := range []string{name, "LICENSE." + name} {
		_ = root.Remove(filepath.Join(entry.ID, asset))
	}
	_ = root.Remove(entry.ID)
}

// The caller already checked the whole compressed archive against a locally
// pinned manifest. Do not extract arbitrary archive names, links, owners or modes.
func unpackKernel(ctx context.Context, root *os.Root, raw io.Reader, arch string, targets []spec.KernelTarget) (out map[string]kernelEntry, err error) {
	if raw == nil {
		return nil, errKernelArchive
	}
	gz, e := gzip.NewReader(raw)
	if e != nil {
		return nil, errKernelArchive
	}
	defer gz.Close()
	bounded := io.LimitedReader{R: gz, N: 260 << 20}
	reader := tar.NewReader(&bounded)
	pending := map[string]kernelEntry{}
	defer func() {
		if err != nil {
			for name, obj := range pending {
				removeKernelObject(root, name, obj)
			}
		}
	}()
	for _, t := range targets {
		if KernelVersion(t.Driver) == "" || pending[t.Driver].ID != "" {
			return nil, errKernelArchive
		}
		obj := kernelEntry{ID: rand.Text(), Version: KernelVersion(t.Driver)}
		if root.Mkdir(obj.ID, 0700) != nil {
			return nil, errKernelStore
		}
		pending[t.Driver] = obj
	}
	seen := map[string]bool{}
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		h, e := reader.Next()
		if e == io.EOF {
			break
		}
		if e != nil || h.Typeflag != tar.TypeReg || h.Size < 1 || seen[h.Name] {
			return nil, errKernelArchive
		}
		seen[h.Name] = true
		name := strings.TrimPrefix(h.Name, "LICENSE.")
		license := name != h.Name
		if KernelVersion(name) == "" || h.Size > 128<<20 || license && h.Size > 1<<20 {
			return nil, errKernelArchive
		}
		obj, ok := pending[name]
		if !ok {
			continue
		}
		path := filepath.Join(obj.ID, h.Name)
		file, e := root.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, errKernelStore
		}
		digest := sha256.New()
		n, e := io.Copy(io.MultiWriter(file, digest), reader)
		if !license && e == nil {
			if !kernelELF(file, arch) {
				e = errKernelArchive
			} else {
				e = file.Chmod(0700)
			}
			obj.Digest = hex.EncodeToString(digest.Sum(nil))
			pending[name] = obj
		}
		if errors.Join(e, file.Sync(), file.Close()) != nil || n != h.Size {
			return nil, errKernelArchive
		}
	}
	if _, e := io.Copy(io.Discard, &bounded); e != nil || bounded.N <= 0 || len(seen) != 4 {
		return nil, errKernelArchive
	}
	return pending, nil
}

func (m *Manager) KernelCompleted(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return id != "" && m.kernels.state.Last == id
}

func (m *Manager) ChangeKernels(ctx context.Context, task spec.KernelCommand, inventory spec.KernelInventory, archive io.Reader) error {
	k := &m.kernels
	k.mu.Lock()
	defer k.mu.Unlock()
	if runtime.GOOS != "linux" || k.root == "" || k.invalid || task.Action == "refresh" {
		return errKernelStore
	}
	if task.ID != "" && k.state.Last == task.ID {
		return nil
	}
	if err := task.Validate(inventory, task.Node, task.Release, time.Now()); err != nil {
		return err
	}
	disk, err := loadKernelIndex(k.root)
	if err != nil || !reflect.DeepEqual(disk, k.state) {
		return errKernelStore
	}
	if err = os.MkdirAll(k.root, 0700); err != nil {
		return errKernelStore
	}
	root, err := os.OpenRoot(k.root)
	if err != nil {
		return errKernelStore
	}
	defer root.Close()
	var staged map[string]kernelEntry
	if task.NeedsPackage() {
		staged, err = unpackKernel(ctx, root, archive, task.Arch, task.Targets)
		if err != nil {
			return err
		}
	}
	committed := false
	defer func() {
		if !committed {
			for name, obj := range staged {
				removeKernelObject(root, name, obj)
			}
		}
	}()
	previous := k.state
	next := kernelIndex{Last: task.ID, Current: map[string]kernelEntry{}, Previous: map[string]kernelEntry{}}
	maps.Copy(next.Current, previous.Current)
	maps.Copy(next.Previous, previous.Previous)
	for _, target := range task.Targets {
		name := target.Driver
		switch task.Action {
		case "rollback":
			next.Current[name], next.Previous[name] = previous.Previous[name], previous.Current[name]
		case "remove":
			delete(next.Current, name)
			delete(next.Previous, name)
		default:
			item, _ := inventory.Find(name)
			if old := previous.Current[name]; old.ID != "" && item.State == "ready" {
				next.Previous[name] = old
			}
			next.Current[name] = staged[name]
		}
	}
	binaries, items := k.scan(ctx, next)
	for _, t := range task.Targets {
		row, ok := (spec.KernelInventory{Items: items}).Find(t.Driver)
		if !ok || task.Action != "remove" && (!row.Managed || row.State != "ready" || row.Version != t.Version) {
			return errKernelCheck
		}
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errKernelStore
	}
	inventory.Items = m.kernelItemsLocked(task.Release)
	if err = task.Validate(inventory, task.Node, task.Release, time.Now()); err != nil {
		return err
	}
	// Publish only after validating every selected member. Changing an active
	// kernel rebinds exactly its reviewed listeners, with rollback on failure.
	if err = m.switchKernelWorkers(ctx, task, binaries, func() error { return persistKernelIndex(root, next) }); err != nil {
		return err
	}
	m.binaries, k.items, k.state, k.checked = binaries, items, next, time.Now().UTC()
	committed = true
	for _, table := range []map[string]kernelEntry{previous.Current, previous.Previous} {
		for name, obj := range table {
			if next.Current[name].ID != obj.ID && next.Previous[name].ID != obj.ID {
				removeKernelObject(root, name, obj)
			}
		}
	}
	return nil
}

// Caller holds m.mu. Unlike applying a configuration revision, a kernel change
// must never reconfigure NAT, alter routing, or restart unrelated workers.
func (m *Manager) switchKernelWorkers(ctx context.Context, task spec.KernelCommand, binaries map[string]string, commit func() error) error {
	selected := map[string]bool{}
	for _, target := range task.Targets {
		selected[target.Driver] = true
	}
	changed := map[string]*worker{}
	old := map[string]*worker{}
	rollback := func(cause error) error {
		for _, w := range changed {
			w.close()
		}
		restore, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		for id, w := range old {
			prior, e := start(restore, m.desired[id], w.flow, m.slots)
			if e != nil {
				delete(m.running, id)
				m.fault = errors.New("内核切换回退失败，正在重试原监听")
				cause = errors.Join(cause, m.fault)
				continue
			}
			prior.serve()
			m.running[id] = prior
		}
		return cause
	}
	for _, id := range slices.Sorted(maps.Keys(m.desired)) {
		c := m.desired[id]
		if !selected[spec.ListenerKernel(c.Listener)] {
			continue
		}
		w := m.running[id]
		if !task.Restart || w == nil || task.Action == "remove" || KernelVersion(c.Driver) == "" || binaries[c.Driver] == "" {
			return rollback(errors.New("内核正在使用或受影响监听已改变"))
		}
		if err := ctx.Err(); err != nil {
			return rollback(err)
		}
		old[id] = w
		w.close()
		updated := *c
		updated.binary = binaries[c.Driver]
		next, err := start(ctx, &updated, w.flow, m.slots)
		if err != nil {
			return rollback(errors.New("新内核启动失败，已执行回退"))
		}
		changed[id] = next
	}
	if err := ctx.Err(); err != nil {
		return rollback(err)
	}
	for _, w := range changed {
		if w.health() != nil {
			return rollback(errKernelCheck)
		}
	}
	if commit() != nil {
		return rollback(errKernelStore)
	}
	for id, w := range changed {
		m.desired[id] = w.cfg
		m.running[id] = w
		w.serve()
	}
	return nil
}
