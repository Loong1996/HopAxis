package control

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/sshinstall"
)

func (s *Server) sshWorker(ctx context.Context) {
	var running sync.WaitGroup
	defer running.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case w := <-s.remote.queue:
			running.Go(func() { s.runSSH(w) })
		case <-s.remote.reconcile:
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			s.mu.Lock()
			err := s.recoverSSH()
			s.mu.Unlock()
			if err != nil {
				log.Print("无法核对 SSH 任务，请检查控制器存储；稍后自动重试")
				s.checkSSHAgain()
			}
		}
	}
}

func (s *Server) runSSH(w sshWork) {
	var cause string
	select {
	case <-w.ctx.Done():
		cause = "任务已取消或控制器已停止"
	case s.remote.slots <- struct{}{}:
		ctx, cancel := context.WithTimeout(w.ctx, 15*time.Minute)
		cause = s.installSSH(ctx, w)
		if ctx.Err() != nil {
			cause = "SSH 安装超时或连接已取消，请核对实际状态后再试"
		}
		cancel()
		<-s.remote.slots
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.remote.live[w.id]()
	delete(s.remote.live, w.id)
	if s.remote.context.Err() != nil {
		return
	} // The new controller reconciles.
	if err := s.db.Update(func(tx *sql.Tx) error {
		items, err := loadSSHTasks(tx)
		if err != nil {
			return err
		}
		t := items.get(w.id)
		if t == nil || !t.active() {
			return nil
		}
		if err := s.settleSSH(tx, t, cause); err != nil {
			return err
		}
		return items.save(tx)
	}); err != nil {
		log.Print("SSH 任务状态保存失败，将重新核对登记和心跳")
		s.checkSSHAgain()
	}
}

// A successful probe is not a durable privilege. Re-read both local
// grants and the exact package scope at each boundary that may change
// the remote machine, especially after waiting for an IX tunnel.
func (s *Server) sshAuthority(ctx context.Context, w sshWork) (sshinstall.Policy, distribution.NodeRelease, error) {
	var zero distribution.NodeRelease
	if ctx.Err() != nil {
		return sshinstall.Policy{}, zero, problem(409, "接入任务已取消")
	}
	policy, e := s.sshPolicy()
	if e != nil || packageHash(policy) != w.check.scope {
		return policy, zero, problem(409, "本机 SSH 授权已改变，请重新核对")
	}
	g, ok := policy.Match(w.item.Target)
	if !ok || !g.Allows(w.item.KernelActions, w.item.RelayFront) || g.Node != "" && g.Node != w.item.Node || w.item.RelaySetup && !g.RelaySetup {
		return policy, zero, problem(409, "目标或操作不在本机 SSH 授权范围")
	}
	release, review, e := s.sshRelease(w.check.Version, w.check.Digest)
	if e != nil || review != w.check.releaseReview || w.item.available(release) != nil {
		return policy, zero, problem(409, "已核验的安装包或分发设置发生变化，请重新预检")
	}
	return policy, release, nil
}

func (s *Server) installSSH(ctx context.Context, w sshWork) string {
	if ctx.Err() != nil || !time.Now().Before(w.check.Expires.Add(10*time.Minute)) {
		return "队列等待超过授权期限，请重新预检"
	}
	var policy sshinstall.Policy
	var release distribution.NodeRelease
	var g sshinstall.Grant
	var relay *relayInstallPlan
	validate := func(step string) error {
		var e error
		if policy, release, e = s.sshAuthority(ctx, w); e != nil {
			return e
		}
		g, _ = policy.Match(w.item.Target)
		return s.editSSH(w.id, func(tx *sql.Tx, t *sshStored) error {
			var err error
			relay, err = s.sshBinding(tx, &w.item, g, false)
			if err != nil {
				return err
			}
			if relay != nil && len(relay.Prepare) > 0 && !w.item.RelaySetup {
				return problem(409, "中继需要新的持续授权，请重新预检")
			}
			t.record("running", step)
			return nil
		})
	}
	if e := validate("connect"); e != nil {
		return sshReason(e)
	}
	conn, e := sshinstall.Connect(ctx, policy, w.item.Target, w.credentials)
	if e != nil {
		return e.Error()
	}
	defer conn.Close()
	in := w.item.install(w.check)
	env, e := conn.Probe(in)
	if e != nil {
		return e.Error()
	}
	if env.Arch != w.item.Env.Arch || env.Existing != w.item.Env.Existing {
		return "目标机架构或安装记录已改变，请重新预检"
	}
	files, e := s.sshArtifacts(release, w.item.selection(), env.FreeKiB)
	if e != nil {
		return sshReason(e)
	}
	defer closeSSHFiles(files)
	if ctx.Err() != nil {
		return "操作已取消"
	}
	if e := validate("prepare"); e != nil {
		return sshReason(e)
	}
	if relay != nil {
		for i, script := range relay.Prepare {
			if i > 0 {
				if err := validate("prepare"); err != nil {
					return sshReason(err)
				}
			}
			if e := conn.EnrollRelay([]string{script}); e != nil {
				return e.Error()
			}
		}
		if e := s.waitSSHRelay(ctx, w.item); e != nil {
			return sshReason(e)
		}
	}
	if e := validate("transfer"); e != nil {
		return sshReason(e)
	}
	hooks := sshinstall.Hooks{
		Proxy: w.proxy,
		Confirm: func() error {
			if err := validate("authorization"); err != nil {
				return errors.New(sshReason(err))
			}
			return nil
		},
		Issue: func() (string, error) {
			if _, _, err := s.sshAuthority(ctx, w); err != nil {
				return "", errors.New(sshReason(err))
			}
			token, err := s.issueSSH(w, g)
			if err != nil {
				return "", errors.New(sshReason(err))
			}
			return token, nil
		},
		Stage: func(phase string) error {
			err := s.editSSH(w.id, func(_ *sql.Tx, t *sshStored) error {
				t.record("running", phase)
				return nil
			})
			if err != nil {
				return errors.New(sshReason(err))
			}
			return nil
		},
	}
	if e = conn.Deploy(in, env, files, hooks); e != nil {
		return e.Error()
	}
	return ""
}
func (s *Server) waitSSHRelay(ctx context.Context, i sshItem) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		ready := false
		s.mu.Lock()
		e := s.db.Update(func(tx *sql.Tx) error {
			var e error
			ready, e = s.relayInstallReady(tx, i.Node, i.relayReview)
			return e
		})
		s.mu.Unlock()
		if e != nil || ready {
			return e
		}
		select {
		case <-ctx.Done():
			return problem(409, "尚未收到前置的管理中继就绪回执，请检查授权、路由和隧道")
		case <-ticker.C:
		}
	}
}

func closeSSHFiles(files []sshinstall.Artifact) {
	for _, f := range files {
		f.File.Close()
	}
}
func (s *Server) sshArtifacts(release distribution.NodeRelease, sel distribution.Selection, freeKiB int64) ([]sshinstall.Artifact, error) {
	names, err := release.Required(sel)
	failure := problem(409, "安装包不可用，请在分发目录重新核验完整文件、架构和脚本版本")
	if err != nil {
		return nil, failure
	}
	var files []sshinstall.Artifact
	var total int64
	for _, name := range append([]string{distribution.ManifestName}, names...) {
		f, e := s.openNodePackage(release.Version, release.Digest, name)
		if e != nil {
			closeSSHFiles(files)
			return nil, failure
		}
		hash := release.Files[name]
		if name == distribution.ManifestName {
			hash = release.Digest
		}
		info, e := f.Stat()
		if e != nil {
			f.Close()
			closeSSHFiles(files)
			return nil, failure
		}
		files = append(files, sshinstall.Artifact{Name: name, File: f, Size: info.Size(), Digest: hash})
		if name == "join-node.sh" {
			body, e := io.ReadAll(io.NewSectionReader(f, 0, info.Size()))
			if e != nil || !bytes.Contains(body, []byte("HOPAXIS_INPUT")) || !bytes.Contains(body, []byte("--automated")) {
				closeSSHFiles(files)
				return nil, problem(409, "该版接入脚本不支持受保护的 SSH 输入，请准备兼容版本")
			}
		}
		total += info.Size()
	}
	if freeKiB < 98304+2*(total/1024) {
		closeSSHFiles(files)
		return nil, problem(409, "远端临时空间不足，请预留两份安装包空间后重试")
	}
	return files, nil
}

func (s *Server) checkSSHAgain() {
	select {
	case s.remote.reconcile <- struct{}{}:
	default:
	}
}
func (s *Server) recoverSSH() error {
	index, e := pendingSSH(s.db)
	if e != nil || len(index) == 0 {
		return e
	}
	return s.db.Update(func(tx *sql.Tx) error {
		items, e := loadSSHTasks(tx)
		if e != nil {
			return e
		}
		for i := range items {
			t := &items[i]
			if !t.active() || s.remote.live[t.ID] != nil {
				continue
			}
			if err := s.settleSSH(tx, t, "登录凭据未保存，控制器重启后请重新预检以继续"); err != nil {
				return err
			}
		}
		return items.save(tx)
	})
}
func (s *Server) settleSSH(tx *sql.Tx, t *sshStored, cause string) error {
	now := time.Now().UTC()
	state, err := s.onboardingSnapshot(tx, t.Node)
	if err != nil {
		return err
	}
	// A cancelled or interrupted task can only withdraw its OWN unconsumed
	// token. A certificate, a replacement token or an existing service stays.
	if t.IssueHash != "" && state.NodeKey == "" {
		var digest, cert string
		var expires int64
		e := tx.QueryRow("SELECT token,expires,cert FROM nodes WHERE id=?", t.Node).Scan(&digest, &expires, &cert)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		if cert == "" && identity.Matches(digest, t.IssueHash) {
			if _, e := tx.Exec("DELETE FROM nodes WHERE id=?", t.Node); e != nil {
				return e
			}
		}
		t.IssueHash = ""
	}
	enrolled := t.NodeKey != "" && t.NodeKey == state.NodeKey
	matches := enrolled && state.Online && state.LastSeen != nil && !state.LastSeen.Before(t.Created) && !state.Issue &&
		strings.TrimPrefix(t.Version, "v") == strings.TrimPrefix(state.Version, "v") && slices.Contains(state.Drivers, "native")
	if matches && (t.Drivers || t.Mode != "native") {
		matches = slices.Contains(state.Drivers, "realm") && slices.Contains(state.Drivers, "gost")
	}
	if matches && t.RelayFront {
		matches = slices.Contains(state.Drivers, spec.ManagementRelayFrontFeature)
	}
	if matches && t.KernelActions != "" {
		var snap kernelSnapshot
		if err := loadKernelData(tx, kernelSnapshotKey(t.Node), &snap); err != nil {
			return err
		}
		matches = snap.Identity == t.NodeKey && !snap.Seen.Before(t.Created) && snap.Inventory.Manifest == t.Digest &&
			slices.Equal(snap.Inventory.Allowed, strings.Split(t.KernelActions, ","))
	}
	switch {
	case matches:
		t.record("succeeded", "online")
		t.Error = ""
	case t.Status == "cancelling":
		t.record("cancelled", "cancelled")
		t.Error = "已取消后续步骤，已创建的服务和有效身份均保留"
	case enrolled && now.Before(t.Updated.Add(90*time.Second)):
		if t.Status != "verifying" {
			t.record("verifying", "registered")
		}
		s.checkSSHAgain()
		return nil
	default:
		t.record("failed", "failed")
		if enrolled {
			cause = "身份已登记，尚未确认版本、驱动、本机授权和认证心跳。请检查原机服务，勿重复登记"
		}
		if cause == "" {
			cause = "没有匹配本次任务的认证心跳，请检查现有身份与网络"
		}
		t.Error = cause
	}
	return audit(tx, "admin", "ssh_"+t.Status, t.Node+"/"+t.ID)
}
