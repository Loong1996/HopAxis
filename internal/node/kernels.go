package node

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const kernelStateKey = "kernel-state/v1"

type kernelLocalState struct {
	Running string              `json:"running,omitempty"`
	Receipt *spec.KernelReceipt `json:"receipt,omitempty"`
	Recent  []string            `json:"recent,omitempty"`
}

type kernelRuntime struct {
	loaded, dirty         bool
	state                 kernelLocalState
	cancel                context.CancelFunc
	done                  chan spec.KernelReceipt
	nextReport, nextProbe time.Time
	generation            int64
}

// Explicit action grants narrow the all-actions switch. A typo disables all
// writes. No fallthrough from HopAxis self-updates or general maintenance.
func kernelPermissions(o Options) []string {
	choices := []string{"install", "upgrade", "remove"}
	if o.KernelActions == "" {
		if o.AllowKernels {
			return choices
		}
		return []string{}
	}
	var allowed []string
	for _, name := range strings.Split(o.KernelActions, ",") {
		name = strings.TrimSpace(name)
		if !slices.Contains(choices, name) || slices.Contains(allowed, name) {
			return []string{}
		}
		allowed = append(allowed, name)
	}
	return allowed
}

func (n *Node) kernelInventory() (spec.KernelInventory, time.Time) {
	arch := runtime.GOARCH
	if arch == "arm" {
		arch = "armv7"
	}
	digest := strings.ToLower(n.o.KernelManifest)
	if !distribution.ValidDigest(digest) {
		digest = ""
	}
	items, t := n.driver.KernelItems(n.o.Version)
	return spec.KernelInventory{OS: runtime.GOOS, Arch: arch, Generation: n.applied.Generation, Manifest: digest, Offline: n.o.PackageDir != "", Allowed: kernelPermissions(n.o), Items: items}, t
}

func (k *kernelRuntime) complete(r spec.KernelReceipt) {
	if r.ID != "" {
		k.state.Running = ""
		k.state.Receipt = &r
		k.state.Recent = append([]string{r.ID}, k.state.Recent...)
		k.state.Recent = k.state.Recent[:min(len(k.state.Recent), 64)]
		k.dirty = true
	}
	k.nextReport = time.Time{}
}

func (n *Node) syncKernels() error {
	k := &n.kernels
	if !k.loaded {
		var v kernelLocalState
		if e := persist.Load(n.db, kernelStateKey, &v); e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		k.loaded, k.state = true, v
		if id := v.Running; id != "" {
			// Recover the two possible crash points on either side of the
			// atomic selector rename without executing a task a second time.
			r := spec.KernelReceipt{ID: id, State: "failed", Error: "节点重启中断内核操作，请刷新状态后重试"}
			if n.driver.KernelCompleted(id) {
				r.State, r.Error = "succeeded", ""
			}
			k.complete(r)
		}
	}
	select {
	case r := <-k.done:
		k.cancel()
		k.cancel, k.done = nil, nil
		k.complete(r)
	default:
	}
	if k.dirty {
		if err := persist.Save(n.db, kernelStateKey, k.state); err != nil {
			return err
		}
		k.dirty = false
	}
	return nil
}

func (n *Node) stopKernels() {
	k := &n.kernels
	if k.done != nil {
		k.cancel()
		k.complete(<-k.done)
		k.done, k.cancel = nil, nil
	}
	if k.loaded && k.dirty {
		_ = n.syncKernels()
	}
}

func (n *Node) kernelReport(r *spec.Report) {
	if n.driver == nil || len(r.Status.Drivers) >= spec.MaxNodeCapabilities {
		return
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.KernelFeature)
	if !slices.Contains(n.features, spec.KernelFeature) || n.db == nil || n.syncKernels() != nil {
		return
	}
	k := &n.kernels
	if time.Now().Before(k.nextReport) && k.generation == r.Applied && k.state.Running == "" && k.state.Receipt == nil {
		return
	}
	inv, checked := n.kernelInventory()
	// A background switch can finish after the heartbeat obtained its first
	// capability snapshot. A success receipt must describe the same binaries.
	if receipt := k.state.Receipt; receipt != nil && receipt.State == "succeeded" {
		caps := n.driver.Capabilities()
		for _, name := range []string{"realm", "gost"} {
			if slices.Contains(caps, name) {
				if !slices.Contains(r.Status.Drivers, name) {
					r.Status.Drivers = append(r.Status.Drivers, name)
				}
			} else {
				r.Status.Drivers = slices.DeleteFunc(r.Status.Drivers, func(v string) bool { return v == name })
			}
		}
	}
	r.Kernels = &spec.KernelReport{KernelInventory: inv, Checked: checked, Running: k.state.Running, Receipt: k.state.Receipt}
	k.nextReport = time.Now().Add(15 * time.Second)
	k.generation = r.Applied
}

func runKernelTask(ctx context.Context, manager *driver.Manager, source kernelSource, inventory spec.KernelInventory, task spec.KernelCommand) spec.KernelReceipt {
	var err error
	if task.Action == "refresh" {
		err = manager.RefreshKernels(ctx)
	} else {
		var archive io.Reader
		if task.NeedsPackage() {
			file, e := source.archive(ctx, task)
			if e == nil {
				defer file.Close()
				archive = file
			} else {
				err = e
			}
		}
		if err == nil {
			err = manager.ChangeKernels(ctx, task, inventory, archive)
		}
	}
	result := spec.KernelReceipt{ID: task.ID, State: "succeeded"}
	switch {
	case err == nil:
	case ctx.Err() != nil:
		result.State, result.Error = "cancelled", "内核操作已取消或超时"
	case errors.Is(err, errKernelSource), errors.Is(err, errKernelDigest):
		result.State, result.Error = "failed", err.Error()
	default:
		result.State, result.Error = "failed", "内核操作失败，已保留或尝试恢复原配置，请核对本机版本、权限和监听状态"
	}
	return result
}

func (n *Node) kernelReply(ctx context.Context, r spec.Reply) error {
	if !slices.Contains(n.features, spec.KernelFeature) || n.driver == nil || n.db == nil {
		return nil
	}
	if err := n.syncKernels(); err != nil {
		return err
	}
	k := &n.kernels
	cmd := r.Kernels
	if k.done != nil {
		if r.Target != nil || r.Maintenance != nil || cmd != nil && cmd.Cancel != "" && cmd.Cancel == k.state.Running {
			k.cancel()
		}
		return nil
	}
	if last := k.state.Receipt; last != nil {
		if cmd == nil || cmd.Ack != last.ID {
			return nil
		}
		k.state.Receipt = nil
		k.dirty = true
		if err := n.syncKernels(); err != nil {
			return err
		}
	}
	if r.Target != nil || r.Maintenance != nil || r.Plugin != nil || r.Probe != nil {
		return nil
	}
	if cmd != nil && cmd.Cancel != "" && len(cmd.Cancel) <= 64 {
		state := "cancelled"
		if n.driver.KernelCompleted(cmd.Cancel) {
			state = "succeeded"
		}
		k.complete(spec.KernelReceipt{ID: cmd.Cancel, State: state})
		return n.syncKernels()
	}
	agent := n.driver
	if cmd == nil || cmd.Task == nil {
		if k.nextProbe.IsZero() {
			k.nextProbe = time.Now().Add(time.Minute)
		}
		if time.Now().Before(k.nextProbe) {
			return nil
		}
		k.nextProbe = time.Now().Add(time.Minute)
		probe, cancel := context.WithTimeout(ctx, 25*time.Second)
		done := make(chan spec.KernelReceipt, 1)
		k.cancel, k.done = cancel, done
		go func() { _ = agent.RefreshKernels(probe); done <- spec.KernelReceipt{} }()
		return nil
	}
	task := *cmd.Task
	task.Targets = slices.Clone(task.Targets)
	if task.ID == "" || len(task.ID) > 64 || slices.Contains(k.state.Recent, task.ID) {
		return nil
	}
	inventory, _ := n.kernelInventory()
	if e := task.Validate(inventory, n.o.ID, n.o.Version, time.Now()); e != nil {
		k.complete(spec.KernelReceipt{ID: task.ID, State: "failed", Error: e.Error()})
		return n.syncKernels()
	}
	source := n.kernelDownloadSource()
	if task.NeedsPackage() && source.local == "" && n.client == nil {
		return errKernelSource
	}
	k.state.Running = task.ID
	k.dirty = true
	if err := n.syncKernels(); err != nil {
		k.state.Running = ""
		return err
	}
	work, cancel := context.WithDeadline(ctx, task.Expires)
	done := make(chan spec.KernelReceipt, 1)
	k.cancel, k.done = cancel, done
	// Copy the transport pointer while on the heartbeat goroutine. A later
	// proxy switch or certificate renewal cannot replace this task's client.
	go func() { done <- runKernelTask(work, agent, source, inventory, task) }()
	return nil
}
