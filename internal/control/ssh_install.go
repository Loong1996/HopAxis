package control

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/sshinstall"
)

// No credential-bearing type may be embedded in sshReview, sshItem or
// sshTask. The administrator resubmits the login after seeing the probe.
type sshInput struct {
	KernelActions string                 `json:"kernel_actions,omitempty"`
	RelayFront    bool                   `json:"relay_front,omitempty"`
	Node          string                 `json:"node"`
	Target        string                 `json:"target"`
	Mode          string                 `json:"mode"`
	Controller    string                 `json:"controller"`
	Proxy         string                 `json:"proxy,omitempty"`
	Drivers       bool                   `json:"drivers"`
	Replace       bool                   `json:"replace_unused"`
	Credentials   sshinstall.Credentials `json:"credentials"`
}
type sshCheck struct {
	Version    string     `json:"version"`
	Digest     string     `json:"digest"`
	Authorized bool       `json:"authorized"`
	Rows       []sshInput `json:"rows"`
}
type sshItem struct {
	KernelActions                  string                 `json:"kernel_actions,omitempty"`
	RelayFront                     bool                   `json:"relay_front,omitempty"`
	Node                           string                 `json:"node"`
	Target                         string                 `json:"target"`
	Controller                     string                 `json:"controller"`
	Mode                           string                 `json:"mode"`
	Drivers                        bool                   `json:"drivers"`
	Replace                        bool                   `json:"replace_unused"`
	Proxy                          bool                   `json:"proxy"`
	Relay                          bool                   `json:"relay"`
	RelaySetup                     bool                   `json:"relay_setup"`
	Env                            sshinstall.Environment `json:"environment"`
	Error                          string                 `json:"error,omitempty"`
	review, relayReview, proxyHash string
}
type sshReview struct {
	ID                            string    `json:"review"`
	Version                       string    `json:"version"`
	Digest                        string    `json:"digest"`
	Fingerprint                   string    `json:"fingerprint"`
	Rows                          []sshItem `json:"rows"`
	Expires                       time.Time `json:"expires"`
	session, scope, releaseReview string
}
type sshApproval struct {
	AllowLocal bool   `json:"allow_local,omitempty"`
	Review     string `json:"review"`
	Confirm    bool   `json:"confirm"`
	RelaySetup bool   `json:"relay_setup"`
	Rows       []struct {
		Node        string                 `json:"node"`
		Proxy       string                 `json:"proxy,omitempty"`
		Credentials sshinstall.Credentials `json:"credentials"`
	} `json:"rows"`
}
type sshRuntime struct {
	reconcile chan struct{}
	queue     chan sshWork
	slots     chan struct{}
	policy    string
	checks    map[string]sshReview // guarded by Server.mu
	live      map[string]context.CancelFunc
	context   context.Context
}

func init() {
	register(module{Routes: (*Server).sshRoutes, Run: func(ctx context.Context, s *Server) { s.sshWorker(ctx) }})
}
func (s *Server) initSSH() error {
	policy, e := sshinstall.ReadPolicy(s.options.SSHTargets)
	if e != nil {
		// Loss of optional local authorization must not take forwarding or the
		// controller offline. Reject new work until a verified restart.
		log.Print("SSH 自动接入已停用，请检查本机授权清单")
		policy = sshinstall.Policy{}
	}
	count := max(1, policy.Parallel)
	s.remote = sshRuntime{slots: make(chan struct{}, count), queue: make(chan sshWork, 64), reconcile: make(chan struct{}, 1),
		checks: map[string]sshReview{}, live: map[string]context.CancelFunc{}, policy: packageHash(policy)}
	return s.recoverSSH()
}
func (s *Server) sshPolicy() (sshinstall.Policy, error) {
	p, e := sshinstall.ReadPolicy(s.options.SSHTargets)
	if e != nil || s.remote.policy != packageHash(p) {
		return sshinstall.Policy{}, problem(409, "本机 SSH 授权文件已变化或不可读，请复核后重启控制器")
	}
	return p, nil
}
func (s *Server) sshRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /ssh-installs", func(r *http.Request) (any, error) {
		p, e := s.sshPolicy()
		issue := ""
		if e != nil {
			issue = e.Error()
		}
		jobs, err := loadSSHTasks(s.db)
		if err != nil {
			return nil, err
		}
		address, err := s.installAddressView()
		if err != nil {
			return nil, err
		}
		return map[string]any{"join_address": address, "enabled": len(p.Hosts) > 0, "targets": p.Hosts, "parallel": p.Parallel,
			"issue": issue, "tasks": jobs.public(), "fingerprint": s.fingerprint}, nil
	})
	s.adminRoute(mux, "POST /ssh-installs/preview", s.previewSSH)
	s.adminRoute(mux, "POST /ssh-installs/apply", s.applySSH)
	s.adminRoute(mux, "POST /ssh-installs/{id}/cancel", s.cancelSSH)
}
func sshSession(r *http.Request) string {
	return browserHash(r, cookieName)
}
func (s *Server) sshRelease(version, digest string) (distribution.NodeRelease, string, error) {
	if !distribution.ValidVersion(version) || !distribution.ValidDigest(digest) {
		return distribution.NodeRelease{}, "", problem(422, "请选择已核验的固定版本和 SHA256SUMS")
	}
	v := s.packageView()
	// The local reader can use either verified store. Different selections
	// of the same immutable manifest may have been cached independently.
	if v.Settings.Version != version || v.Settings.Digest == "" || v.Settings.Digest == digest {
		snapshot := distribution.Snapshot{Version: version, Digest: digest, Files: map[string]string{}}
		for _, r := range v.Releases {
			if r.Kind != "local" && r.Kind != "cache" || r.Digest != digest || r.Version != version {
				continue
			}
			for name, hash := range r.Files {
				if h := snapshot.Files[name]; h != "" && h != hash {
					return distribution.NodeRelease{}, "", problem(409, "同一发布清单的文件记录不一致，请重新核验")
				}
				snapshot.Files[name] = hash
			}
			snapshot.MirrorScripts = append(snapshot.MirrorScripts, r.MirrorScripts...)
		}
		if snapshot.Files["join-node.sh"] != "" {
			return distribution.Describe(snapshot, nil), v.Review, nil
		}
	}
	return distribution.NodeRelease{}, "", problem(409, "请先在准备节点安装包中缓存或导入同版文件，SSH 传输仅使用控制器已核验的本地文件")
}
func (i sshItem) install(r sshReview) sshinstall.Install {
	return sshinstall.Install{KernelActions: i.KernelActions, RelayFront: i.RelayFront, Node: i.Node, Controller: i.Controller, Fingerprint: r.Fingerprint, Version: r.Version,
		Digest: r.Digest, Mode: i.Mode, Drivers: i.Drivers, Proxy: i.Proxy, Relay: i.Relay}
}
func (i sshItem) selection() distribution.Selection {
	return distribution.Selection{Architectures: []string{i.Env.Arch}, Native: i.Mode == "native", Docker: i.Mode != "native", Drivers: i.Drivers}
}
func (i sshItem) available(r distribution.NodeRelease) error {
	supported := r.Docker
	if i.Mode == "native" {
		supported = r.Native
		if i.Drivers {
			supported = r.Drivers
		}
	}
	if !slices.Contains(supported, i.Env.Arch) {
		return problem(409, "缺少对应架构、部署方式或所选内核的完整安装包，请先准备文件")
	}
	if _, e := r.Required(i.selection()); e != nil {
		return problem(409, "当前发布包不支持此部署方式")
	}
	return nil
}

// Check the current registration, administrative scope and exact relay choice
// in the writer transaction before a probe, an apply and credential issuance.
func (s *Server) sshBinding(tx *sql.Tx, i *sshItem, host sshinstall.Grant, first bool) (*relayInstallPlan, error) {
	state, e := s.onboardingSnapshot(tx, i.Node)
	if e != nil {
		return nil, e
	}
	if state.NodeKey != "" || state.Phase == "revoked" {
		return nil, problem(409, "该节点已有身份或已撤销，请从节点管理核对换机恢复")
	}
	if state.Phase != "new" && !i.Replace {
		return nil, problem(409, "节点存在未使用的登记令牌，请先确认允许替换")
	}
	relay, e := s.relayInstallPlan(tx, i.Node)
	if e != nil {
		return nil, e
	}
	if first {
		i.review = state.Review
		if relay != nil {
			i.Relay = true
			i.relayReview = relay.Review
			i.Controller = relay.Endpoint
			i.RelaySetup = len(relay.Prepare) > 0
		}
	}
	if i.review != state.Review || i.Relay != (relay != nil) {
		return nil, problem(409, "目录、节点身份或中继授权已变化，请重新预检")
	}
	if relay != nil {
		if i.Proxy || i.RelayFront || relay.Review != i.relayReview || relay.Endpoint != i.Controller ||
			relay.HostFingerprint != "" && relay.HostFingerprint != host.Fingerprint ||
			(len(relay.Prepare) > 0 && !host.RelaySetup) {
			return nil, problem(409, "请复核中继配置、IX 主机指纹和反向授权许可，不能叠加管理代理")
		}
	}
	if !sshinstall.ValidOrigin(i.Controller, i.Relay) {
		return nil, problem(422, "请提供目标机可达的控制器 HTTPS 地址。本机回环只能由已授权的管理中继指定")
	}
	return relay, nil
}
func sshReason(e error) string {
	var f *fail
	if errors.As(e, &f) {
		return f.msg
	}
	return "无法复核当前授权或节点记录，请刷新后重试"
}
func (s *Server) checkSSHRow(ctx context.Context, p sshinstall.Policy, r sshReview, release distribution.NodeRelease, input sshInput, i *sshItem) error {
	g, ok := p.Match(input.Target)
	if !ok || g.JumpOnly || g.Node != "" && g.Node != input.Node || !input.Credentials.Valid(g.Jump != "") {
		return problem(422, "请核对目标授权、节点 ID、目标及跳板的登录凭据")
	}
	if input.Mode != "native" && input.Drivers || !slices.Contains([]string{"native", "compose", "docker"}, input.Mode) {
		return problem(422, "请核对部署方式。Docker 已随镜像包含外置内核")
	}
	if input.Proxy != "" {
		u, err := spec.ProxyAddress(input.Proxy)
		if err != nil || u == nil || u.User != nil || !sshinstall.ValidOrigin("https://"+u.Host, true) ||
			input.Proxy != u.Scheme+"://"+u.Host {
			return problem(422, "代理仅接受不带身份信息的 HTTP、HTTPS、SOCKS5 或 SOCKS5H 地址和端口")
		}
	}
	if !g.Allows(input.KernelActions, input.RelayFront) {
		return problem(403, "目标不允许所选的内核维护或前置权限")
	}
	i.KernelActions, i.RelayFront = input.KernelActions, input.RelayFront
	manager := strings.TrimSuffix(input.Controller, "/")
	if manager != "" && !sshinstall.ValidOrigin(manager, false) {
		return problem(422, "请填写目标机可达的控制器 HTTPS 地址，不能包含机密或回环地址")
	}
	i.Controller = manager
	i.proxyHash = identity.Hash(input.Proxy)
	i.Proxy = input.Proxy != ""
	i.Replace = input.Replace
	i.Drivers = input.Drivers
	s.mu.Lock()
	e := s.db.Update(func(tx *sql.Tx) error {
		busy, e := pendingMaintenance(tx)
		if e != nil {
			return e
		}
		if busy[i.Node] {
			return problem(409, "节点正在维护，请等待任务结束")
		}
		_, e = s.sshBinding(tx, i, g, true)
		return e
	})
	s.mu.Unlock()
	if e != nil {
		return e
	}
	select {
	case s.remote.slots <- struct{}{}:
		defer func() { <-s.remote.slots }()
	case <-ctx.Done():
		return problem(408, "等候预检超时，请减少本批数量后重试")
	}
	test, cancel := context.WithTimeout(ctx, 27*time.Second)
	defer cancel()
	conn, e := sshinstall.Connect(test, p, input.Target, input.Credentials)
	if e != nil {
		return problem(422, e.Error())
	}
	defer conn.Close()
	i.Env, e = conn.Probe(i.install(r))
	if e != nil {
		return problem(422, e.Error())
	}
	return i.available(release)
}

func (s *Server) previewSSH(r *http.Request) (any, error) {
	var q sshCheck
	if err := decode(r, &q); err != nil {
		return nil, err
	}
	if !q.Authorized || len(q.Rows) < 1 || len(q.Rows) > 32 {
		return nil, problem(422, "须确认已获授权的 1 至 32 台主机")
	}
	policy, e := s.sshPolicy()
	if e != nil {
		return nil, e
	}
	if len(policy.Hosts) == 0 {
		return nil, problem(403, "控制器本机尚未授权 SSH 接入")
	}
	release, review, e := s.sshRelease(q.Version, q.Digest)
	if e != nil {
		return nil, e
	}
	check := sshReview{ID: identity.Random(), Version: q.Version, Digest: q.Digest, Fingerprint: s.fingerprint,
		Rows: make([]sshItem, len(q.Rows)), session: sshSession(r), scope: packageHash(policy), releaseReview: review}
	ctx, cancel := context.WithTimeout(r.Context(), 85*time.Second)
	defer cancel()
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for n, row := range q.Rows {
		i := &check.Rows[n]
		i.Node, i.Target, i.Mode = row.Node, row.Target, row.Mode
		if !sshinstall.ValidID(i.Node) || !sshinstall.ValidID(i.Target) || !slices.Contains([]string{"native", "docker", "compose"}, i.Mode) {
			i.Node, i.Target, i.Mode, i.Error = "", "", "", "节点、目标或部署方式无效"
			continue
		}
		g, _ := policy.Match(i.Target)
		if seen["node/"+i.Node] || seen["target/"+i.Target] || seen["host/"+g.Fingerprint] && g.Fingerprint != "" {
			i.Error = "本批次中节点或 SSH 主机重复"
			continue
		}
		seen["node/"+i.Node], seen["target/"+i.Target], seen["host/"+g.Fingerprint] = true, true, true
		wg.Go(func() {
			if err := s.checkSSHRow(ctx, policy, check, release, row, i); err != nil {
				i.Error = sshReason(err)
			}
		})
	}
	wg.Wait()
	if r.Context().Err() != nil {
		return nil, problem(408, "预检已取消")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	if !now.Before(s.sessions[check.session]) {
		return nil, problem(401, "登录已过期")
	}
	for k, v := range s.remote.checks {
		if !now.Before(v.Expires) {
			delete(s.remote.checks, k)
		}
	}
	if len(s.remote.checks) >= 64 {
		return nil, problem(429, "待确认的接入批次过多，请稍后再试")
	}
	if err := s.db.Update(func(tx *sql.Tx) error {
		for _, i := range check.Rows {
			action := "ssh_check"
			if i.Error != "" {
				action = "ssh_check_failed"
			}
			if grant, ok := policy.Match(i.Target); ok {
				if err := audit(tx, "admin", action, grant.ID); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	check.Expires = now.Add(5 * time.Minute)
	if slices.ContainsFunc(check.Rows, func(i sshItem) bool { return i.Error == "" }) {
		s.remote.checks[check.ID] = check
	} else {
		check.ID = ""
	}
	return check, nil
}
