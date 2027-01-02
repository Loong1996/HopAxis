package updatecenter

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// Host state and executable files never live in the shared mailbox. A
// container can request a version, but cannot provide arguments to Docker.
type artifact struct {
	Version string
	Digest  string
}
type transaction struct {
	Request       Request
	Backup        string
	Switching     bool
	ComposeLaunch string `json:",omitempty"`
}
type journal struct {
	Ports     *PortPlan `json:",omitempty"`
	Identity  string
	DataMount string
	Container string `json:",omitempty"`
	Active    artifact
	Previous  artifact
	Pending   *transaction
	History   []Record
}

type platform interface {
	identity() string
	current(context.Context) (artifact, error)
	start(context.Context, artifact) error
	stage(context.Context, string) (artifact, error)
	check(context.Context, artifact) error
	replace(context.Context, artifact) error
	exited() <-chan struct{}
	close()
}
type Host struct {
	Bridge, StateDir, Role, Packages string
	mode                             string
	platform                         platform
	clock                            time.Duration
	timeout                          time.Duration
	mu                               sync.Mutex
	advertised                       Status
	record                           journal
}

func lockHost(dir string) (func(), error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("更新状态目录必须为绝对路径")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() || fi.Mode().Perm()&0077 != 0 {
		return nil, errors.New("请使用独立的私有更新状态目录，权限 0700")
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, ErrBusy
	}
	return func() { f.Close() }, nil
}
func (h *Host) persist() error {
	return writeJSON(h.StateDir, "journal.json", h.record, 0600)
}
func (h *Host) publish(phase, detail string) (Status, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := Status{Role: h.Role, Mode: h.mode, Source: Source(h.Packages), Version: h.record.Active.Version,
		Previous: h.record.Previous.Version, Phase: phase, Error: detail, Updated: time.Now().UTC(),
		History: append([]Record(nil), h.record.History...), Generation: h.advertised.Generation}
	if st.Generation == "" || phase == Idle {
		st.Generation = rand.Text()
		if d, ok := h.platform.(*composePlatform); ok && d.base.host != 0 {
			if err := writeJSON(h.Bridge, portFile, PortState{SyncHost: d.SyncHost != nil, PortPlan: d.ports, Generation: st.Generation, Panel: d.base.host, Supervisor: d.Supervisor}, 0644); err != nil {
				return Status{}, err
			}
		}
		if h.Role == Node && h.mode == Docker {
			if err := writeJSON(h.Bridge, protocolFile, st.Generation, 0644); err != nil {
				return Status{}, err
			}
		}
	}
	if p := h.record.Pending; p != nil {
		req := p.Request
		st.Task = &req
		st.Challenge = rand.Text()
	}
	h.advertised = st
	return st, writeJSON(h.Bridge, stateFile, st, 0644)
}
func (h *Host) beat(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	tick := time.NewTicker(8 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			h.mu.Lock()
			h.advertised.Updated = time.Now().UTC()
			err := writeJSON(h.Bridge, stateFile, h.advertised, 0644)
			h.mu.Unlock()
			if err != nil {
				log.Print("更新服务心跳写入失败，请检查共享目录")
			}
		}
	}
}

var backupFormat = regexp.MustCompile(`^(controller|node)-[a-zA-Z0-9_-]{8,80}\.(db|age)$`)

func validBackup(s Status, name string) bool {
	if s.Task == nil || !backupFormat.MatchString(name) || s.Task.Role != s.Role {
		return false
	}
	prefix := s.Role + "-" + s.Task.ID
	return name == prefix+".db" || s.Role == Controller && name == prefix+".age"
}

func (h *Host) waitProof(ctx context.Context, s Status) (string, error) {
	expire := time.NewTimer(h.timeout)
	defer expire.Stop()
	tick := time.NewTicker(h.clock)
	defer tick.Stop()
	nextProbe := time.Now().Add(3 * time.Second)
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-expire.C:
			return "", errors.New("未在期限内收到应用就绪确认")
		case <-h.platform.exited():
			return "", errors.New("服务进程提前退出")
		case <-tick.C:
			if docker, ok := h.platform.(*composePlatform); ok && s.Phase != Prepare && time.Now().After(nextProbe) {
				if docker.terminated(ctx) {
					return "", errors.New("更新后的容器已退出")
				}
				nextProbe = time.Now().Add(4 * time.Second)
			}
			var p proof
			if readJSON(h.Bridge, proofFile, &p) != nil || !p.matches(s) {
				continue
			}
			if p.Error != "" {
				return "", errors.New("本机未通过备份或健康检查")
			}
			if s.Phase == Prepare && !validBackup(s, p.Backup) {
				return "", errors.New("缺少有效的本机备份回执")
			}
			return p.Backup, nil
		}
	}
}
func (h *Host) finish(outcome, msg string) error {
	p := h.record.Pending
	req := p.Request
	item := Record{ID: req.ID, Action: req.Action, From: req.From, Target: req.Target, Started: req.Created, Finished: time.Now().UTC(), Status: outcome, Detail: msg, Backup: p.Backup}
	history := append([]Record{item}, h.record.History...)
	h.record.History = history[:min(len(history), 20)]
	if d, ok := h.platform.(*composePlatform); ok && p.Switching && d.containerID != "" {
		// Only a validated image transition may replace the original
		// installer container ID used by local maintenance.
		h.record.Container = d.containerID
	}
	h.record.Pending = nil
	if err := h.persist(); err != nil {
		return err
	}
	if d, ok := h.platform.(*composePlatform); ok {
		if req.Action != PublishPorts {
			d.pruneDownload(req.Target, outcome == "succeeded" && req.Target == h.record.Active.Version)
		}
	}
	_, err := h.publish(Idle, "")
	return err
}
func (h *Host) fallback(ctx context.Context, msg string) error {
	old := h.record.Active
	if d, ok := h.platform.(*composePlatform); ok {
		d.ports = h.savedPorts()
	}
	st, err := h.publish(Recover, "")
	if err == nil {
		err = h.platform.replace(ctx, old)
	}
	if err == nil {
		_, err = h.waitProof(ctx, st)
	}
	if err == nil {
		err = h.platform.check(ctx, old)
	}
	if err != nil {
		_, _ = h.publish(Blocked, "旧版本恢复未获确认，请检查宿主服务与备份")
		return fmt.Errorf("更新失败，旧版本恢复未获确认: %w", err)
	}
	return h.finish("reverted", msg)
}
func (h *Host) savedPorts() PortPlan {
	if h.record.Ports != nil {
		return *h.record.Ports
	}
	return PortPlan{}
}
func (h *Host) runTask(ctx context.Context, job deliveryRequest) (result error) {
	req := job.Request
	if n, ok := h.platform.(*native); ok {
		retired := h.record.Previous
		defer func() {
			if result == nil {
				n.prune(h.record, retired)
			}
		}()
	}
	h.record.Pending = &transaction{Request: req}
	if err := h.persist(); err != nil {
		return err
	}
	if _, err := h.publish(Download, ""); err != nil {
		return err
	}
	prev := h.record.Active
	if req.SyncHost {
		if d, ok := h.platform.(*composePlatform); !ok || d.base.host == 0 || d.SyncHost == nil {
			return h.finish("failed", "宿主组件独立更新尚未就绪")
		}
	}
	next := h.record.Previous
	if err := h.platform.check(ctx, prev); err != nil {
		log.Printf("当前版本复核失败: %v", err)
		return h.finish("failed", "当前运行实例与更新记录不符，已取消切换")
	}
	if req.Action == PublishPorts {
		d, ok := h.platform.(*composePlatform)
		if !ok || d.base.host == 0 || req.PortPlan == d.ports {
			return h.finish("failed", "未找到需要变更的受管端口")
		}
		next = prev
	}
	// Re-applying the exact previous version must not overwrite its only
	// rollback copy. It is pinned by the journal and reverified below.
	if (req.Action == "upgrade" || req.Action == "downgrade") && next.Version != req.Target {
		if h.Packages != "" {
			if err := directory(h.Packages); err != nil {
				return h.finish("failed", "离线源不可用，当前版本未变。请检查发布目录")
			}
		}
		var err error
		stageCtx := ctx
		if d, ok := h.platform.(*composePlatform); ok {
			stageCtx = d.deliveryContext(ctx, job)
		}
		next, err = h.platform.stage(stageCtx, req.Target)
		if err != nil {
			log.Printf("更新包校验失败: %v", err)
			return h.finish("failed", "获取或校验发布制品失败，运行版本未变。请核对下载源、架构和清单")
		}
	}
	if next.Version != req.Target || next.Digest == "" {
		return h.finish("failed", "目标版本不匹配，运行版本未变")
	}
	// Verify the saved rollback copy before asking the service to drain.
	if verify, ok := h.platform.(interface {
		verify(context.Context, artifact) error
	}); ok {
		if err := verify.verify(ctx, next); err != nil {
			return h.finish("failed", "目标程序或镜像已变更或丢失，未停止当前实例")
		}
	}
	if docker, ok := h.platform.(*composePlatform); ok {
		if req.Action == PublishPorts {
			if err := docker.checkPorts(req.PortPlan); err != nil {
				return h.finish("failed", err.Error())
			}
			docker.ports = req.PortPlan
		}
		err := docker.checkOverlay(ctx, next)
		docker.ports = h.savedPorts()
		if err != nil {
			log.Printf("更新配置预检失败: %v", err)
			return h.finish("failed", "未重建容器。请核对 Compose 启动参数、.env、角色和数据卷。")
		}
	}
	st, err := h.publish(Prepare, "")
	if err != nil {
		return err
	}
	backup, err := h.waitProof(ctx, st)
	if err != nil {
		return h.finish("failed", "未确认切换前备份或仍有进行中的作业，已取消切换")
	}
	h.record.Pending.Backup = backup
	if err = h.platform.check(ctx, prev); err != nil {
		return h.finish("failed", "切换前运行实例已变更，已取消切换")
	}
	if d, ok := h.platform.(*composePlatform); ok {
		// The backup may have taken long enough for .env to change. Avoid
		// recording a switch (or trying to undo it) if no service was touched.
		if req.Action == PublishPorts {
			if err := d.checkPorts(req.PortPlan); err != nil {
				return h.finish("failed", err.Error())
			}
			d.ports = req.PortPlan
		}
		if err = d.checkOverlay(ctx, next); err != nil {
			d.ports = h.savedPorts()
			return h.finish("failed", "备份后 Compose 配置已变化，请核对 .env 和服务配置。未重建容器。")
		}
		h.record.Pending.ComposeLaunch = d.launchDigest
	}
	h.record.Pending.Switching = true
	if err = h.persist(); err != nil {
		return err
	}
	st, err = h.publish(Switch, "")
	if err != nil {
		return err
	}
	if err = h.platform.replace(ctx, next); err == nil {
		_, err = h.waitProof(ctx, st)
	}
	if err == nil {
		err = h.platform.check(ctx, next)
	}
	if err != nil {
		log.Printf("候选版本未通过验证: %v", err)
		if ctx.Err() != nil {
			return ctx.Err()
		} // next startup must recover
		return h.fallback(ctx, "目标版本未就绪，已恢复切换前的程序和数据卷")
	}
	if req.Action == PublishPorts {
		h.record.Ports = nil
		if req.PortPlan != (PortPlan{}) {
			h.record.Ports = &req.PortPlan
		}
		return h.finish("succeeded", "管理端口映射已更新，面板已通过健康检查")
	}
	h.record.Previous = prev
	h.record.Active = next
	if req.SyncHost {
		d := h.platform.(*composePlatform)
		if e := d.SyncHost(ctx, d.DockerConfig, next.Version); e != nil {
			log.Printf("宿主组件同步未完成: %v", e)
			return h.finish("succeeded", "面板已升级，宿主组件同步未完成，请在宿主机补装")
		}
		return h.finish("succeeded", "面板和命令已更新，监管程序已安排独立升级，请用 hopaxis status 核实")
	}
	return h.finish("succeeded", "目标版本已启动并通过健康检查")
}
func (h *Host) run(ctx context.Context) error {
	if h.Role != Node && h.Role != Controller {
		return errors.New("未知的服务角色")
	}
	if err := directory(h.Bridge); err != nil {
		return err
	}
	// A disconnected offline release disk cannot prevent local recovery.
	if h.Packages != "" && !filepath.IsAbs(h.Packages) {
		return errors.New("离线源须为绝对路径")
	}
	if h.clock <= 0 {
		h.clock = time.Second
	}
	if h.timeout <= 0 {
		h.timeout = 90 * time.Second
	}
	unlock, err := lockHost(h.StateDir)
	if err != nil {
		return err
	}
	defer unlock()
	defer h.platform.close()
	e := readJSON(h.StateDir, "journal.json", &h.record)
	if errors.Is(e, os.ErrNotExist) {
		current, err := h.platform.current(ctx)
		if err != nil {
			return err
		}
		h.record = journal{Identity: h.platform.identity(), Active: current}
		if d, ok := h.platform.(*composePlatform); ok {
			h.record.DataMount = d.dataMount
		}
		if err := h.persist(); err != nil {
			return err
		}
	} else if e != nil {
		return e
	}
	if h.record.Identity != h.platform.identity() || !ValidVersion(h.record.Active.Version) || h.record.Active.Digest == "" {
		return errors.New("服务身份或受管版本与更新记录不匹配")
	}
	if d, ok := h.platform.(*composePlatform); ok {
		if h.record.DataMount == "" {
			return errors.New("容器数据卷未受管")
		}
		d.dataMount = h.record.DataMount
		d.ports = h.savedPorts()
		if d.ports != (PortPlan{}) && (h.Role != Controller || !d.ports.Valid(0)) {
			return ErrStale
		}
		if p := h.record.Pending; p != nil && p.Switching {
			if !imageID.MatchString(p.ComposeLaunch) {
				return errors.New("上次切换缺少容器启动配置摘要，请在宿主机核对原实例后恢复")
			}
			d.launchDigest = p.ComposeLaunch
			d.base = d.panelBase()
			if p.Request.Action == PublishPorts && d.base.host == 0 {
				return ErrStale
			}
		}
	}
	if _, err = h.publish("starting", ""); err != nil {
		return err
	}
	heartbeat, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go h.beat(heartbeat, done)
	defer func() {
		cancel()
		<-done
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.advertised.Phase != Blocked {
			h.advertised.Updated = time.Time{}
			_ = writeJSON(h.Bridge, stateFile, h.advertised, 0644)
		}
	}()
	if p := h.record.Pending; p != nil && p.Switching {
		if err = h.fallback(ctx, "上次版本切换被中断，已恢复切换前版本"); err != nil {
			return err
		}
	} else {
		if err = h.platform.start(ctx, h.record.Active); err != nil {
			return err
		}
		if p != nil {
			if err = h.finish("failed", "上次更新在切换前中断，请重新确认"); err != nil {
				return err
			}
		} else if _, err = h.publish(Idle, ""); err != nil {
			return err
		}
	}
	tick := time.NewTicker(h.clock)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-h.platform.exited():
			return errors.New("受管服务已退出")
		case <-tick.C:
			if d, ok := h.platform.(*composePlatform); ok && d.base.host != 0 {
				h.mu.Lock()
				st := h.advertised
				h.mu.Unlock()
				d.pollDatabase(ctx, st)
			}
			var req deliveryRequest
			if readJSON(h.Bridge, requestFile, &req) != nil {
				continue
			}
			h.mu.Lock()
			current := h.advertised
			h.mu.Unlock()
			if current.Phase != Idle || req.validate(current, time.Now()) != nil ||
				(req.NoOrigin || req.Panel) && (h.Role != Node || h.mode != Docker || req.Action == "rollback") {
				continue
			}
			if _, dup := current.Find(req.ID); dup {
				continue
			}
			if err := h.runTask(ctx, req); err != nil {
				return err
			}
		}
	}
}
