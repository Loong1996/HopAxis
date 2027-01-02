package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

type upgradeCall func(path string, body, out any) error

var needLoginOTP = errors.New("请输入登录动态码")

func (h *hostUpgrade) api(ctx context.Context, c *http.Client) upgradeCall {
	return func(path string, body, out any) error {
		method := http.MethodGet
		var raw []byte
		if body != nil {
			method = http.MethodPost
			p, e := json.Marshal(body)
			if e != nil {
				return e
			}
			raw = p
		}
		req, e := http.NewRequestWithContext(ctx, method, h.address+"/api/v2/"+path, bytes.NewReader(raw))
		if e != nil {
			return e
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, e := c.Do(req)
		if errors.Is(e, identity.ErrControllerPin) {
			return errors.New("管理地址的公钥与本机记录不符，已停止。若为 Caddy 等 HTTPS 反代，请先核对站点再加 --controller https://面板域名 --system-ca 或 --ca 站点CA文件，也可在面板操作")
		}
		if e != nil {
			return e
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			if resp.StatusCode == 428 && path == "login" {
				return needLoginOTP
			}
			var msg struct{ Error string }
			_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&msg)
			return fmt.Errorf("%s HTTP %d %q", path, resp.StatusCode, msg.Error)
		}
		if out == nil {
			_, e = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
			return e
		}
		return json.NewDecoder(io.LimitReader(resp.Body, 128<<20)).Decode(out)
	}
}

// Passwords and MFA codes never enter argv, the environment or a temporary file.
func hostAnswer(prompt, file string, secret bool) (string, error) {
	if file != "" {
		f, e := os.Open(file)
		if e != nil {
			return "", e
		}
		defer f.Close()
		st, e := f.Stat()
		if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 512 {
			return "", errors.New("请使用仅本人可读的凭据文件（chmod 600）")
		}
		p, e := io.ReadAll(io.LimitReader(f, 513))
		v := strings.TrimRight(string(p), "\r\n")
		if e != nil || len(p) > 512 || v == "" || strings.ContainsAny(v, "\x00\r\n") {
			return "", errors.New("凭据文件无效")
		}
		return v, nil
	}
	tty, e := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if e != nil {
		return "", errors.New("需要交互式 SSH 终端，自动化请用 --password-file 和需要的验证文件、--yes")
	}
	defer tty.Close()
	if secret {
		mode := func(args ...string) (string, error) {
			cmd := exec.Command("/bin/stty", args...)
			if _, err := os.Stat("/bin/stty"); err != nil {
				cmd = exec.Command("/usr/bin/stty", args...)
			}
			cmd.Env = []string{"PATH=" + hostPath}
			cmd.Stdin = tty
			b, e := cmd.Output()
			return strings.TrimSpace(string(b)), e
		}
		old, e := mode("-g")
		if e != nil || old == "" {
			return "", errors.New("无法隐藏终端输入，请使用权限 0600 的凭据文件")
		}
		if _, e = mode("-echo"); e != nil {
			return "", e
		}
		defer func() { _, _ = mode(old); fmt.Fprintln(tty) }()
	}
	fmt.Fprint(tty, prompt, " ")
	line, e := bufio.NewReader(io.LimitReader(tty, 513)).ReadString('\n')
	if e != nil {
		return "", errors.New("输入已取消或过长")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

type runningNode struct {
	ID, Version      string
	Online, Diverged bool
	Drivers          []string
}

type runningState struct {
	Version  string
	Revision int64
	Nodes    []runningNode
}
type hostJob struct{ ID, Node, Version, Action, Status, Result string }

func (h *hostUpgrade) update(ctx context.Context, c *http.Client) error {
	fmt.Printf("管理地址 %q · %s\n", h.address, h.role)
	pass, err := hostAnswer("主管理员密码（隐藏输入）", h.password, true)
	if err != nil {
		return err
	}
	call := h.api(ctx, c)
	login := map[string]string{"password": pass}
	if h.otp != "" {
		login["otp"], err = hostAnswer("", h.otp, true)
		if err != nil {
			return err
		}
	}
	err = call("login", login, nil)
	if errors.Is(err, needLoginOTP) && h.otp == "" {
		login["otp"], err = hostAnswer("登录动态码或恢复码（隐藏输入）", "", true)
		if err == nil {
			err = call("login", login, nil)
		}
	}
	if err != nil {
		return err
	}
	defer func() {
		bye, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = h.api(bye, c)("logout", struct{}{}, nil)
	}()
	var s runningState
	if err = call("state", nil, &s); err != nil {
		return err
	}
	if h.role == "node" {
		return h.nodeUpdate(ctx, c, s)
	}
	return h.panelUpdate(ctx, c, s, pass)
}

func (h *hostUpgrade) approve() error {
	if h.yes {
		return nil
	}
	answer, e := hostAnswer("已核对安装范围与停机窗口？输入 yes 继续，直接回车取消", "", false)
	if e != nil {
		return e
	}
	if answer != "yes" {
		return errors.New("已取消升级")
	}
	return nil
}
func (h *hostUpgrade) wait(ctx context.Context, c *http.Client, poll func(upgradeCall) (bool, error)) error {
	wait, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	call := h.api(wait, c)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		done, err := poll(call)
		if done || err != nil {
			return err
		}
		select {
		case <-tick.C:
		case <-wait.Done():
			return errors.New("未收到最终回执，任务可能仍在运行，请在管理面板核对后再操作")
		}
	}
}

// Servers before v2.11 have no preflight endpoint. A legacy node can
// still be upgraded, but its local execution permissions are unknown.
func (h *hostUpgrade) preflightNode(call upgradeCall, panel, current string) error {
	if !updatecenter.ValidVersion(panel) || updatecenter.Newer("v2.11.0", panel) {
		fmt.Println("旧面板不支持目录预检，请核对本机执行权限和空间。")
		return nil
	}
	var v struct{ Node, Version, State string }
	if e := call("maintenance/preflight/"+url.PathEscape(h.id), nil, &v); e != nil {
		return e
	}
	if v.Node != h.id || v.Version != current {
		return errors.New("节点身份或版本已变化，请重新预检")
	}
	switch v.State {
	case "image":
		fmt.Println("已接入宿主更新服务。")
	case "ok":
		fmt.Println("节点程序目录、执行权限、架构和空间预检通过。")
	case "legacy":
		fmt.Println("旧节点未上报目录检查结果，遇到版本不匹配时请在节点维护中检查原机执行权限。")
	case "noexec":
		return errors.New("节点程序目录禁止执行（noexec），请在节点维护中选择升级预检并按提示修复")
	case "space":
		return errors.New("升级空间不足，请清理无关文件后重试")
	case "arch":
		return errors.New("本机架构没有受支持的升级包")
	default:
		return errors.New("节点升级预检未通过，请在节点维护中核对最新状态")
	}
	return nil
}

func (h *hostUpgrade) nodeUpdate(ctx context.Context, c *http.Client, s runningState) error {
	idx := slices.IndexFunc(s.Nodes, func(n runningNode) bool { return n.ID == h.id })
	if idx < 0 {
		return errors.New("本机节点尚未登记到该面板")
	}
	n := s.Nodes[idx]
	if h.version == "" {
		h.version = s.Version
	}
	if !updatecenter.ValidVersion(h.version) || !updatecenter.ValidVersion(n.Version) {
		return errors.New("无法确定正式版本，请核对节点心跳并指定 --version v2.x.y")
	}
	fmt.Printf("节点 %q · %s → %s · 由节点维护按本机及面板更新源策略执行\n", h.id, n.Version, h.version)
	if n.Version == h.version {
		fmt.Println("已是目标版本。")
		return nil
	}
	if !updatecenter.Newer(h.version, n.Version) {
		return errors.New("更新目标低于当前节点版本，请使用回滚入口")
	}
	if !n.Online || n.Diverged || !slices.Contains(n.Drivers, "maint-v1") || !slices.Contains(n.Drivers, "updates-v1") {
		return errors.New("节点未在线、配置存在分歧或没有授权更新，请查看节点维护的升级预检")
	}
	if err := h.preflightNode(h.api(ctx, c), s.Version, n.Version); err != nil {
		return err
	}
	if h.check {
		return nil
	}
	if err := h.approve(); err != nil {
		return err
	}
	call := h.api(ctx, c)
	var jobs []hostJob
	if err := call("maintenance", nil, &jobs); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, j := range jobs {
		seen[j.ID] = true
	}
	body := map[string]any{"action": "upgrade", "nodes": []string{h.id}, "version": h.version, "accelerate": h.accelerate,
		"expected": map[string]any{h.id: map[string]string{"current": n.Version}}}
	if err := call("maintenance", body, nil); err != nil {
		return err
	}
	fmt.Println("节点维护已提交，等待节点上报最终版本。")
	id := ""
	return h.wait(ctx, c, func(get upgradeCall) (bool, error) {
		var latest []hostJob
		if get("maintenance", nil, &latest) != nil {
			return false, nil
		}
		for _, j := range latest {
			if j.Node != h.id || j.Action != "upgrade" || j.Version != h.version || seen[j.ID] || j.ID == "" || id != "" && j.ID != id {
				continue
			}
			id = j.ID
			switch j.Status {
			case "pending":
				return false, nil
			case "succeeded":
				if j.Result != h.version {
					return false, errors.New("节点回执版本不一致")
				}
				fmt.Println("节点已确认", h.version)
				return true, nil
			default:
				return false, fmt.Errorf("节点维护 %q · %q", j.Status, j.Result)
			}
		}
		return false, nil
	})
}

func (h *hostUpgrade) panelUpdate(ctx context.Context, c *http.Client, s runningState, pass string) error {
	type statusView struct {
		SyncHost  bool `json:"sync_host"`
		Connected bool
		Current   string
		Settings  struct {
			Error   string
			Checked time.Time `json:"checked_at"`
			Release updatecenter.Release
		}
		Host updatecenter.Status
	}
	var info statusView
	call := h.api(ctx, c)
	if err := call("updates", nil, &info); err != nil {
		return err
	}
	if h.version == "" {
		// An immediate update after --check must honor the controller's
		// five-second index throttle. Reuse only a successful, fresh result.
		age := time.Since(info.Settings.Checked)
		if age < 0 || age >= 5*time.Second || info.Settings.Error != "" || !updatecenter.ValidVersion(info.Settings.Release.Version) {
			info = statusView{}
			if err := call("updates/check", struct{}{}, &info); err != nil {
				return fmt.Errorf("检查失败，可用 --version 指定正式版本。%w", err)
			}
		}
		if info.Settings.Error != "" {
			return fmt.Errorf("检查更新失败 %q", info.Settings.Error)
		}
		h.version = info.Settings.Release.Version
	}
	if h.syncHost && !info.SyncHost {
		return errors.New("请先使用 --repair-host 补装独立宿主命令和监管服务")
	}
	if info.Current != s.Version || !updatecenter.ValidVersion(s.Version) || !updatecenter.ValidVersion(h.version) {
		return errors.New("无法核实当前或目标面板版本")
	}
	if info.SyncHost && updatecenter.Newer(h.version, s.Version) {
		fmt.Println("包括独立宿主机命令和监管服务，面板健康检查通过后同步。")
	}
	fmt.Printf("面板 %s → %s · 更新源 %q · 切换时面板短暂中断\n", s.Version, h.version, info.Host.Source)
	if h.version == s.Version {
		fmt.Println("已是目标版本。")
		return nil
	}
	if !updatecenter.Newer(h.version, s.Version) {
		return errors.New("只允许升级至较新版本，请在更新中心办理回滚")
	}
	if !info.Connected {
		if h.docker {
			return errors.New("Docker 宿主更新服务未连接，请核对 systemctl status hopaxis-update-hopaxis-panel-controller.service，未接入时请按更新中心说明运行 setup-updates.sh docker controller")
		}
		return errors.New("面板更新服务未连接，请核对 systemctl status hopaxis-controller，未接入时请运行 sh setup-updates.sh native controller --apply")
	}
	if h.check {
		return nil
	}
	var plan struct {
		Ticket, Current, Version string
		MFA                      bool
	}
	if err := call("updates/preview", map[string]any{"action": "upgrade", "revision": s.Revision, "current": s.Version, "version": h.version}, &plan); err != nil {
		return err
	}
	if plan.Ticket == "" || plan.Current != s.Version || plan.Version != h.version {
		return errors.New("版本预览不一致，请重新核对")
	}
	if err := h.approve(); err != nil {
		return err
	}
	otp := ""
	if plan.MFA {
		code, e := hostAnswer("等动态码刷新后输入新的复核码（隐藏输入）", h.approval, true)
		if e != nil {
			return e
		}
		otp = code
	}
	var reply struct{ ID, Target string }
	payload := map[string]any{"ticket": plan.Ticket, "password": pass, "otp": otp, "confirm": true}
	if info.SyncHost {
		payload["sync_host"] = true
	}
	if err := call("updates/apply", payload, &reply); err != nil {
		return err
	}
	if reply.ID != plan.Ticket || reply.Target != h.version {
		return errors.New("面板回执不一致，请核实更新中心")
	}
	fmt.Println("面板升级已提交，等待备份和健康检查。服务重启时请保留此终端。")
	return h.wait(ctx, c, func(get upgradeCall) (bool, error) {
		// The browser session may expire across a controller restart.
		status, err := updatecenter.Read(h.bridge, updatecenter.Controller)
		if err != nil {
			var current struct{ Host updatecenter.Status }
			if get("updates", nil, &current) != nil {
				return false, nil
			}
			status = current.Host
		}
		if record, ok := status.Find(reply.ID); ok {
			if record.Status != "succeeded" || record.Target != h.version || status.Version != h.version {
				return false, fmt.Errorf("面板更新 %q · %q", record.Status, record.Detail)
			}
			if info.SyncHost {
				if p, e := updatecenter.ReadPorts(h.bridge, status); e == nil && p.Supervisor != h.version {
					if time.Since(record.Finished) < 105*time.Second && !strings.Contains(record.Detail, "同步未完成") {
						return false, nil
					}
					return false, fmt.Errorf("面板已更新到 %s，宿主监管程序仍为 %s，请使用 --repair-host 修复", h.version, p.Supervisor)
				} else if e != nil {
					return false, nil
				}
				if strings.Contains(record.Detail, "同步未完成") {
					return false, errors.New(record.Detail)
				}
				fmt.Println("面板、宿主机命令和监管服务已同步", h.version)
			} else {
				fmt.Println("面板已通过健康检查", h.version)
			}
			return true, nil
		}
		return false, nil
	})
}
