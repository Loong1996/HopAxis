package updater

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Preparation runs off the heartbeat goroutine. It may populate the cache
// but cannot change the journal, executable, policy or applied assignment.
// Stage rechecks the approved digest and current task after the next exchange.
type Prepared struct {
	dir, version, name, digest, task string
}
type preparedKey struct{}

func (p *Prepared) Close() {
	if p != nil && p.dir != "" {
		os.RemoveAll(p.dir)
		p.dir = ""
	}
}
func (p *Prepared) Context(parent context.Context) context.Context {
	if p == nil {
		return parent
	}
	return context.WithValue(parent, preparedKey{}, p)
}
func Prepare(ctx context.Context, dir, local string, task spec.Maintenance, proxy string, d Delivery) (*Prepared, error) {
	if task.ID == "" || task.ID != d.ID || !release(task.Version) || task.Action != "upgrade" && task.Action != "downgrade" {
		return nil, errors.New("无效预取任务")
	}
	state, err := read(dir)
	if err != nil || state.Candidate != "" {
		return nil, errors.New("升级记录异常或已有切换任务")
	}
	if state.version(state.Previous) == task.Version {
		d.event("hopaxis-linux-"+nativeArch(), "previous", "ready", "", 0, 0)
		return nil, nil
	}
	if _, err = Preflight(dir); err != nil {
		return nil, err
	}
	base, err := os.MkdirTemp(dir, ".download-")
	if err != nil {
		return nil, errors.New("预取目录不可写")
	}
	p := &Prepared{dir: base, task: task.ID, name: "hopaxis-linux-" + nativeArch(), version: task.Version}
	d.DataDir = dir
	if err = fetch(WithDelivery(ctx, d), base, local, p.version, p.name, proxy); err != nil {
		p.Close()
		return nil, err
	}
	staged := artifactPath(base, p.version, p.name)
	if !preparedRoom(dir, staged, false) {
		p.Close()
		d.event(p.name, "local", "failed", "", 0, 0)
		return nil, insufficientSpace
	}
	p.digest, err = programDigest(staged, true)
	if err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}
func nativeArch() string {
	if runtime.GOARCH == "arm" {
		return "armv7"
	}
	return runtime.GOARCH
}
func (p *Prepared) stage(ctx context.Context, dir, version, name string) error {
	if p.version != version || p.name != name || !validDigest(p.digest) || p.dir == "" {
		return errors.New("预取内容不符合目标版本和架构")
	}
	file := artifactPath(p.dir, version, name)
	return localSource(p.dir).stage(ctx, dir, version, filepath.Base(file), p.digest)
}
