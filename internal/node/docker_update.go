package node

import (
	"context"
	"errors"
	"log"
	"os"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

// The supervisor replaces its status file atomically, but a bind mount can
// momentarily expose different files to Lstat and Open. A single unreadable
// heartbeat must not close a maintenance task the host may already be running.
type dockerHostWait struct {
	task  string
	since time.Time
}

func (w *dockerHostWait) expired(id string, now time.Time) bool {
	if w.task != id || w.since.IsZero() {
		w.task, w.since = id, now
		return false
	}
	return now.Sub(w.since) >= 25*time.Second
}

func (n *Node) updateService() (updatecenter.Status, bool) {
	dir := n.o.UpdateBridge
	if dir == "" {
		return updatecenter.Status{}, false
	}
	host, err := updatecenter.Read(dir, updatecenter.Node)
	return host, err == nil && host.Fresh(time.Now()) && host.Mode == updatecenter.Docker
}
func (n *Node) updateBackup(ctx context.Context, id string) (string, error) {
	name, e := updatecenter.SQLiteBackup(ctx, n.db.DB, n.o.Driver.DataDir, updatecenter.Node, id)
	if e != nil {
		log.Printf("无法为版本更新备份 Node 数据: %v", e)
		return "", errors.New("节点更新前备份失败，版本未切换")
	}
	return name, nil
}

// Readiness requires a successful mTLS round trip after restoring listeners.
// Staging and switching are executed entirely by the host's local service.
func (n *Node) dockerHealth(ctx context.Context, reply spec.Reply) {
	h, ok := n.updateService()
	if !ok || !h.CanProve(n.o.UpdateBridge, n.o.Version) {
		return
	}
	var err error
	var backup string
	if h.Phase == updatecenter.Prepare {
		task := reply.Maintenance
		if task == nil || task.ID != h.Task.ID || task.Node != n.o.ID || task.Action != h.Task.Action ||
			((task.Action == "upgrade" || task.Version != "") && task.Version != h.Task.Target) || !time.Now().Before(task.Expires) || reply.Target != nil {
			err = errors.New("未收到有效的节点维护任务")
		} else if err = n.allowUpdate(h.Task.Target, reply); err == nil {
			backup, err = n.updateBackup(ctx, task.ID)
		}
	} else if n.lastError != "" || n.driver.Health() != nil {
		return
	}
	if e := updatecenter.Acknowledge(n.o.UpdateBridge, h, n.o.Version, backup, err); e != nil {
		log.Printf("更新回执不可用: %v", e)
	}
}

func (n *Node) dockerUpdate(task *spec.Maintenance, result *spec.MaintenanceReceipt) bool {
	h, ok := n.updateService()
	// Re-evaluate on the next authenticated heartbeat. Never reuse an old
	// status file for authorization or treat a stale host as a success.
	unavailable := func() bool {
		if !n.dockerWait.expired(task.ID, time.Now()) {
			return false
		}
		result.Error = "本机 Docker 更新程序未连接"
		return true
	}
	if !ok {
		return unavailable()
	}
	defer func() {
		if ok {
			n.dockerWait = dockerHostWait{}
		}
	}()
	if r, found := h.Find(task.ID); found {
		if r.Status != "succeeded" {
			result.Error = r.Detail
		} else if r.Target != n.o.Version {
			result.Error = "实际节点版本与回执不匹配"
		}
		return true
	}
	if h.Task != nil && h.Task.ID == task.ID {
		return false
	}
	// A healthy supervisor may still be validating the running identity.
	// Keep the controller task pending until it publishes an idle generation.
	if h.Phase == "starting" && h.Task == nil {
		return false
	}
	target := task.Version
	if task.Action == "rollback" && target == "" {
		target = h.Previous
	}
	if err := n.allowUpdate(target, spec.Reply{}); err != nil {
		result.Error = err.Error()
		return true
	}
	// A container cannot provide the host with an offline path or a mirror
	// address. Never turn a stricter local policy into host GitHub access.
	var noOrigin, panel bool
	if task.Action != "rollback" && target != h.Previous {
		mode := os.Getenv("HOPAXIS_MIRROR_ONLY")
		if mode != "" && mode != "0" && mode != "1" {
			result.Error = "HOPAXIS_MIRROR_ONLY 仅允许 0 或 1"
			return true
		}
		if n.o.PackageDir != "" && h.Source != "offline" {
			result.Error = "节点已指定离线目录，请先在 Compose 宿主更新服务配置离线安装包"
			return true
		}
		if h.Source != "offline" && h.Source != "mirrors-only" {
			noOrigin = task.NoOrigin || mode == "1"
			supported := updatecenter.DeliveryEnabled(n.o.UpdateBridge, h)
			if noOrigin && !supported {
				result.Error = "禁止回源，请先升级 Compose 宿主更新服务或为宿主配置离线源"
				return true
			}
			panel = supported && mode != "1" && n.negotiated(spec.DeliveryFeature)
		}
	}
	if err := updatecenter.SubmitNode(n.o.UpdateBridge, n.o.Version, task.Action, task.Version, task.ID, h.Generation, noOrigin, panel); err != nil {
		if errors.Is(err, updatecenter.ErrUnavailable) {
			ok = false
			return unavailable()
		}
		// Submit rechecks the mailbox atomically. A heartbeat can race the
		// supervisor accepting this exact request or finishing a restart.
		if errors.Is(err, updatecenter.ErrBusy) || errors.Is(err, updatecenter.ErrStale) {
			if latest, alive := n.updateService(); alive {
				_, done := latest.Find(task.ID)
				if done || latest.Task != nil && latest.Task.ID == task.ID || latest.Phase == "starting" && latest.Task == nil {
					return false
				}
			}
		}
		result.Error = err.Error()
		return true
	}
	return false
}
