package cli

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
	"golang.org/x/sys/unix"
)

// The only source is the invoking installer's recorded native binary. Never
// obtain executable bytes or commands from the container's writable mailbox.
type supervisorSite struct {
	root, role, project, folder, base, unit, program, stamp, candidate string
	owner, containerUser                                               uint32
	run                                                                func(context.Context, string, ...string) (string, error)
	version                                                            func(context.Context, string) (string, error)
	limit                                                              time.Duration
}

func newSupervisorSite(root, role, cli string) *supervisorSite {
	project, folder := "hopaxis-panel", "/opt/hopaxis"
	if role == updatecenter.Node {
		project, folder = "hopaxis-node", "/etc/hopaxis/compose-node"
	}
	base := root + "/var/lib/hopaxis-updates/" + project + "/" + role
	unit := root + "/etc/systemd/system/hopaxis-update-" + project + "-" + role + ".service"
	stamp := base + "/supervisor.sha256"
	if role == updatecenter.Node {
		stamp = root + "/etc/hopaxis/.installed-hopaxis-update-node-supervisor"
	}
	return &supervisorSite{root: root, role: role, project: project, folder: root + folder,
		base: base, unit: unit, program: base + "/supervisor", stamp: stamp, candidate: cli,
		containerUser: 65532, run: supervisorCommand, version: supervisorVersion, limit: 45 * time.Second}
}

func (h *hostUpgrade) refreshSupervisor(ctx context.Context) error {
	if h.native || h.dir != "/opt/hopaxis" || (h.role != updatecenter.Controller && h.role != updatecenter.Node) {
		return errors.New("仅支持默认目录的独立 Compose 监管服务，请指定 update node --supervisor 或 update controller --supervisor")
	}
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return errors.New("请在已安装更新服务的 Linux 宿主机用 root 执行")
	}
	self, err := os.Executable()
	if err != nil || self != "/usr/local/bin/hopaxis" && self != "/usr/local/bin/hopaxis-cli" || !supervisorSameFile(self, "/proc/self/exe") {
		return errors.New("请先使用本版 install.sh --commands-only 补装本机维护命令，然后按提示执行")
	}
	return newSupervisorSite("", h.role, self).refresh(ctx, h)
}

func supervisorSameFile(a, b string) bool {
	i, e := os.Stat(a)
	j, f := os.Stat(b)
	return e == nil && f == nil && os.SameFile(i, j)
}

func supervisorCommand(ctx context.Context, path string, args ...string) (string, error) {
	timeout := 12 * time.Second
	if len(args) > 0 && (args[0] == "start" || args[0] == "stop") {
		timeout = 100 * time.Second
	}
	cx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cx, path, args...)
	cmd.Env = []string{"PATH=" + hostPath, "LC_ALL=C", "SYSTEMD_COLORS=0"}
	cmd.Dir = "/"
	cmd.WaitDelay = time.Second
	raw, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("无法运行 %s %s，请检查监管服务和本机安装记录", filepath.Base(path), args[0])
	}
	return strings.TrimSpace(string(raw)), nil
}

func supervisorVersion(ctx context.Context, path string) (string, error) {
	f, err := elf.Open(path)
	if err != nil {
		return "", errors.New("宿主监管程序不是可识别的 Linux 发布文件")
	}
	defer f.Close()
	want := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64, "armv7": elf.EM_ARM}[updatecenter.Arch()]
	if want == 0 || f.Machine != want || f.Data != elf.ELFDATA2LSB || (f.Class == elf.ELFCLASS32) != (want == elf.EM_ARM) {
		return "", errors.New("宿主监管程序与本机架构不符")
	}
	v, e := supervisorCommand(ctx, path, "version")
	if e != nil || !updatecenter.ValidVersion(v) {
		return "", errors.New("无法核实监管程序正式版本")
	}
	return v, nil
}

// All traversed service and install directories belong to the administrator.
// Only the last directory of the fixed mailbox is intentionally container-owned.
func (s *supervisorSite) directory(path string) error {
	for p := path; p != s.root; p = filepath.Dir(p) {
		info, e := os.Lstat(p)
		uid := s.owner
		if p == s.base+"/mailbox" {
			uid = s.containerUser
		}
		if e != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 || info.Sys().(*syscall.Stat_t).Uid != uid {
			return fmt.Errorf("请核对目录所有者、权限及符号链接 %s", p)
		}
		if p == "/" {
			break
		}
	}
	return nil
}

func (s *supervisorSite) file(path string, executable bool) (*os.File, error) {
	if e := s.directory(filepath.Dir(path)); e != nil {
		return nil, e
	}
	f, e := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	i, e := f.Stat()
	if e != nil || !i.Mode().IsRegular() || i.Sys().(*syscall.Stat_t).Uid != s.owner || i.Sys().(*syscall.Stat_t).Nlink != 1 ||
		i.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky|0022) != 0 || executable && i.Mode().Perm()&0100 == 0 {
		f.Close()
		return nil, fmt.Errorf("安装文件权限、属主或链接数异常 %s", path)
	}
	return f, nil
}

func (s *supervisorSite) read(path string) (string, error) {
	f, e := s.file(path, false)
	if e != nil {
		return "", e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if e != nil || len(b) > 1<<20 {
		return "", fmt.Errorf("无法读取安装记录 %s", path)
	}
	return string(b), nil
}

func supervisorHash(raw string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(raw))) }
func supervisorHex(raw string, n int) bool {
	if len(raw) != n {
		return false
	}
	_, e := hex.DecodeString(raw)
	return e == nil && raw == strings.ToLower(raw)
}

func (s *supervisorSite) binary(path, record string, dst io.Writer) (string, error) {
	expected, err := s.read(record)
	if err != nil {
		return "", err
	}
	f, err := s.file(path, true)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	n, e := io.Copy(io.MultiWriter(hash, dst), io.LimitReader(f, 512<<20))
	sum := hex.EncodeToString(hash.Sum(nil))
	if e != nil || n == 0 || n >= 512<<20 || strings.TrimSuffix(expected, "\n") != sum {
		return "", fmt.Errorf("程序与安装摘要不一致 %s", path)
	}
	return sum, nil
}

func (s *supervisorSite) files() string {
	path := s.folder + "/compose.yaml"
	if s.role == updatecenter.Controller {
		path += "|" + s.base + "/bridge.json"
	}
	return path
}

func (s *supervisorSite) startCommand() string {
	return fmt.Sprintf("%s update-host --project %s --service %s --file %s --state %s/private --bridge %s/mailbox",
		s.program, s.project, s.role, strings.ReplaceAll(s.files(), "|", " --file "), s.base, s.base)
}

func (s *supervisorSite) unitText() string {
	title := "HopAxis local image update service"
	env := ""
	if s.role == updatecenter.Node {
		title = "HopAxis managed node image updates"
		env = "Environment=COMPOSE_DISABLE_ENV_FILE=1\nEnvironment=DOCKER_CONFIG=" + s.base + "/private\n"
	}
	return fmt.Sprintf(`[Unit]
Description=%s
After=docker.service
Requires=docker.service
[Service]
Type=exec
UMask=0077
Environment=DOCKER_HOST=unix:///var/run/docker.sock
%sEnvironmentFile=-%s/source.env
WorkingDirectory=%s
ExecStart=%s
Restart=on-failure
RestartSec=10s
PrivateTmp=true
NoNewPrivileges=true
[Install]
WantedBy=multi-user.target
`, title, env, s.base, s.folder, s.startCommand())
}

func (s *supervisorSite) ctl(ctx context.Context, op string) (string, error) {
	bin := "/usr/bin/systemctl"
	if _, e := os.Stat(bin); os.IsNotExist(e) {
		bin = "/bin/systemctl"
	}
	args := []string{op, "--system", "--no-pager", "--no-ask-password", filepath.Base(s.unit)}
	if op == "show" {
		args = append(args, "--property=FragmentPath,DropInPaths,NeedDaemonReload,LoadState,ActiveState,MainPID")
	}
	return s.run(ctx, bin, args...)
}

func (s *supervisorSite) checkUnit(ctx context.Context, running bool) error {
	raw, e := s.read(s.unit)
	if e != nil || raw != s.unitText() {
		return errors.New("不属于标准专用更新服务，不能替换共享程序或自定义单元")
	}
	out, e := s.ctl(ctx, "show")
	if e != nil {
		return e
	}
	values := map[string]string{}
	for _, row := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(row, "=")
		if ok {
			values[k] = v
		}
	}
	if values["FragmentPath"] != s.unit || values["LoadState"] != "loaded" || values["NeedDaemonReload"] != "no" || values["DropInPaths"] != "" {
		return errors.New("监管单元未加载、含额外覆盖或与磁盘不一致")
	}
	if !running {
		if values["ActiveState"] != "inactive" || values["MainPID"] != "0" {
			return errors.New("监管进程未完全停止")
		}
		return nil
	}
	pid, e := strconv.Atoi(values["MainPID"])
	proc := s.root + "/proc/" + strconv.Itoa(pid)
	if e != nil || pid <= 1 || values["ActiveState"] != "active" || !supervisorSameFile(s.program, proc+"/exe") {
		return errors.New("未确认当前监管进程使用受管程序，请先核对 systemd 状态")
	}
	args, e := os.ReadFile(proc + "/cmdline")
	if e != nil || string(args) != strings.ReplaceAll(s.startCommand(), " ", "\x00")+"\x00" {
		return errors.New("监管进程实际使用的启动参数与受管单元不一致")
	}
	return nil
}

// Track exactly the install records and control-plane identity seen during
// confirmation. The mutable heartbeat timestamp is deliberately excluded.
type supervisorPlan struct {
	binding, active, generation    string
	from, to, oldDigest, newDigest string
}

func (s *supervisorSite) binding() (string, string, error) {
	private, box := s.base+"/private", s.base+"/mailbox"
	for _, p := range []string{s.folder, s.base, private, box} {
		if e := s.directory(p); e != nil {
			return "", "", e
		}
		st, e := os.Lstat(p)
		if e != nil || st.Mode().Perm() != 0700 {
			return "", "", fmt.Errorf("需保留安装器的 0700 目录 %s", p)
		}
	}
	var evidence []string
	read := func(path string) (string, error) {
		v, e := s.read(path)
		if e == nil {
			evidence = append(evidence, supervisorHash(v))
		}
		return v, e
	}
	yaml, e := read(s.folder + "/compose.yaml")
	if e != nil {
		return "", "", e
	}
	var initial, image string
	if s.role == updatecenter.Node {
		dir := s.root + "/etc/hopaxis/.node-install/"
		req, e := read(dir + "request")
		fields := strings.Split(req, "\n")
		if e != nil || len(fields) < 11 || fields[0] != "docker" || fields[1] != "1" || fields[3] != updatecenter.Arch() || !supervisorHex(fields[6], 64) {
			return "", "", errors.New("需要本机同架构的一键 Compose Node 安装记录")
		}
		initial = fields[2]
		for p, expected := range map[string]string{
			dir + "compose.sha256": supervisorHash(yaml),
			s.root + "/etc/hopaxis/.installed-" + filepath.Base(s.unit): supervisorHash(s.unitText()),
		} {
			raw, e := s.read(p)
			if e != nil || strings.TrimSpace(raw) != expected {
				return "", "", errors.New("节点安装文件或更新服务摘要已改变")
			}
		}
		m, e := read(dir + "manifest")
		if e != nil || !supervisorHex(strings.TrimSpace(m), 64) {
			return "", "", errors.New("缺少节点发行清单摘要")
		}
		raw, e := read(dir + "image")
		if e != nil {
			return "", "", e
		}
		image = strings.TrimSpace(raw)
		var doc struct {
			Services map[string]struct {
				Image       string
				Command     []string
				Environment map[string]string
				Volumes     []struct{ Source, Target string }
			}
		}
		if json.Unmarshal([]byte(yaml), &doc) != nil || len(doc.Services) != 1 {
			return "", "", errors.New("节点 Compose 记录异常")
		}
		node := doc.Services["node"]
		if grant := node.Environment["HOPAXIS_KERNEL_MANIFEST"]; grant != "" && grant != strings.TrimSpace(m) {
			return "", "", errors.New("节点发行清单与部署记录不符")
		}
		found := false
		for _, v := range node.Volumes {
			if v.Source == box && v.Target == "/run/hopaxis-update" {
				found = true
			}
		}
		if len(node.Command) < 9 || node.Command[0] != "node" || node.Command[3] != "--id" || node.Command[4] != fields[4] ||
			node.Command[5] != "--controller" || node.Command[6] != fields[5] || node.Command[7] != "--fingerprint" || node.Command[8] != fields[6] ||
			node.Image != "ghcr.io/loong1996/hopaxis:"+strings.TrimPrefix(initial, "v") ||
			node.Environment["HOPAXIS_UPDATE_BRIDGE"] != "/run/hopaxis-update" || !found {
			return "", "", errors.New("节点接入身份或监管服务挂载不符")
		}
	} else {
		row, e := read(s.folder + "/.install")
		p := strings.Fields(row)
		if e != nil || len(p) != 10 || !supervisorHex(p[0], 32) || !supervisorHex(p[6], 64) || p[9] != supervisorHash(yaml) ||
			!strings.Contains(yaml, `io.hopaxis.install: "`+p[0]+`"`) || !strings.Contains(yaml, "image: ghcr.io/loong1996/hopaxis:"+strings.TrimPrefix(p[1], "v")+"\n") {
			return "", "", errors.New("面板不属于原一键安装或 Compose 摘要已改变")
		}
		initial, image = p[1], p[8]
		if sums, e := read(s.folder + "/.panel-sums"); !os.IsNotExist(e) && (e != nil || supervisorHash(sums) != p[6]) {
			return "", "", errors.New("面板本机发行清单摘要与安装记录不符")
		}
		raw, e := read(s.base + "/bridge.json")
		expected := `{"services":{"controller":{"environment":{"HOPAXIS_UPDATE_BRIDGE":"/run/hopaxis-update"},"volumes":["` + box + `:/run/hopaxis-update"]}}}`
		if e != nil || strings.TrimSpace(raw) != expected {
			return "", "", errors.New("面板更新通信配置已改变")
		}
	}
	if !updatecenter.ValidVersion(initial) || !strings.HasPrefix(image, "sha256:") || !supervisorHex(strings.TrimPrefix(image, "sha256:"), 64) {
		return "", "", errors.New("安装版本或镜像 ID 无效")
	}
	if _, e := read(private + "/lock"); e != nil {
		return "", "", errors.New("请核对受管更新锁文件和数据目录")
	}
	if _, e := read(s.base + "/source.env"); e != nil && !os.IsNotExist(e) {
		return "", "", e
	}
	if _, e := os.Lstat(s.folder + "/.env"); !os.IsNotExist(e) {
		return "", "", errors.New("存在手工 Compose 环境设置，请单独核对")
	}
	raw, e := read(private + "/journal.json")
	var state struct {
		Identity, DataMount, Container string
		Ports                          updatecenter.PortPlan
		Pending                        any
		Active                         struct{ Version, Digest string }
	}
	identity := "docker/" + s.project + "/" + s.role + "/" + s.role + "/" + s.files() + "/" + box
	if e != nil || json.Unmarshal([]byte(raw), &state) != nil || state.Pending != nil || state.Identity != identity ||
		state.DataMount != "volume:"+s.project+"-data" || !updatecenter.ValidVersion(state.Active.Version) ||
		!strings.HasPrefix(state.Active.Digest, "sha256:") || !supervisorHex(strings.TrimPrefix(state.Active.Digest, "sha256:"), 64) {
		return "", "", errors.New("受管项目、数据卷不符或仍有任务，请先核对更新中心")
	}
	overlay, e := read(private + "/image.override.json")
	if os.IsNotExist(e) {
		if state.Container != "" || state.Active.Version != initial || state.Active.Digest != image {
			return "", "", errors.New("安装镜像与更新记录不符")
		}
	} else {
		tag := "hopaxis-local-update:" + strings.TrimPrefix(state.Active.Digest, "sha256:")
		if !state.Ports.Valid(0) || (s.role != updatecenter.Controller && state.Ports != (updatecenter.PortPlan{})) {
			return "", "", errors.New("端口覆盖记录无效")
		}
		raw, _ := json.Marshal(state.Ports.Overlay(s.role, tag))
		expected := string(raw)
		if e != nil || strings.TrimSpace(overlay) != expected || !supervisorHex(state.Container, 64) {
			return "", "", errors.New("镜像覆盖文件或受管容器身份不符")
		}
	}
	return strings.Join(evidence, ""), state.Active.Version, nil
}

func (s *supervisorSite) cliRecord() string {
	return s.root + "/etc/hopaxis/.installed-" + filepath.Base(s.candidate)
}

func (s *supervisorSite) plan(ctx context.Context, running bool) (supervisorPlan, error) {
	var p supervisorPlan
	if err := s.checkUnit(ctx, running); err != nil {
		return p, err
	}
	var e error
	if p.binding, p.active, e = s.binding(); e != nil {
		return p, e
	}
	if p.oldDigest, e = s.binary(s.program, s.stamp, io.Discard); e != nil {
		return p, e
	}
	if p.newDigest, e = s.binary(s.candidate, s.cliRecord(), io.Discard); e != nil {
		return p, e
	}
	if p.from, e = s.version(ctx, s.program); e != nil {
		return p, e
	}
	if p.to, e = s.version(ctx, s.candidate); e != nil {
		return p, e
	}
	box := s.base + "/mailbox"
	st, e := updatecenter.Read(box, s.role)
	if e != nil || st.Mode != updatecenter.Docker || st.Version != p.active || st.Phase != updatecenter.Idle || st.Task != nil || st.Error != "" || running && !st.Fresh(time.Now()) {
		return p, errors.New("更新服务未在线空闲或与运行版本不一致，请先核对更新中心")
	}
	p.generation = st.Generation
	// The mailbox can retain the last completed request. A submission for
	// this generation has not been acknowledged yet; never restart over it.
	if e = s.checkRequest(box, p.generation); e != nil {
		return p, e
	}
	return p, nil
}

func (s *supervisorSite) checkRequest(box, generation string) error {
	f, e := os.OpenFile(box+"/request.json", os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	defer f.Close()
	var req updatecenter.Request
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() > 64<<10 || json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&req) != nil ||
		req.Role != s.role || req.Generation == "" || req.Generation == generation {
		return errors.New("监管服务收到新请求或请求记录异常，请稍后再试")
	}
	return nil
}

func supervisorLock(path string, directory bool) (*os.File, error) {
	flags := os.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK
	if directory {
		flags |= unix.O_DIRECTORY
	}
	f, e := os.OpenFile(path, flags, 0)
	if e != nil {
		return nil, e
	}
	i, e := f.Stat()
	if e != nil || (!directory && !i.Mode().IsRegular()) || unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		f.Close()
		return nil, updatecenter.ErrBusy
	}
	return f, nil
}

func supervisorSync(path string) error {
	d, e := os.Open(filepath.Dir(path))
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}

type supervisorSwap struct {
	path, pending string
	staged        os.FileInfo
	saved         bool
}

func (x *supervisorSwap) prepare(mode os.FileMode, write func(io.Writer) error) error {
	f, e := os.CreateTemp(filepath.Dir(x.path), ".supervisor-*")
	if e != nil {
		return e
	}
	x.pending = f.Name()
	if e = write(f); e == nil {
		e = f.Chmod(mode)
	}
	if e == nil {
		e = f.Sync()
	}
	if e == nil {
		x.staged, e = f.Stat()
	}
	return errors.Join(e, f.Close())
}

func (x *supervisorSwap) backup() string { return x.path + ".before-supervisor" }
func (x *supervisorSwap) install() error {
	if e := os.Link(x.path, x.backup()); e != nil {
		return e
	}
	x.saved = true
	if e := supervisorSync(x.path); e != nil {
		return e
	}
	if e := os.Rename(x.pending, x.path); e != nil {
		return e
	}
	x.pending = ""
	return supervisorSync(x.path)
}

func (x *supervisorSwap) finish(restore bool) error {
	if !x.saved {
		return nil
	}
	if restore && x.pending == "" {
		i, e := os.Lstat(x.path)
		if e != nil || !os.SameFile(i, x.staged) {
			return fmt.Errorf("文件已改变，请核实原副本 %s", x.backup())
		}
		if e = os.Rename(x.backup(), x.path); e != nil {
			return e
		}
	} else if e := os.Remove(x.backup()); e != nil {
		return e
	}
	x.saved = false
	return supervisorSync(x.path)
}

func (s *supervisorSite) start(ctx context.Context, p supervisorPlan) error {
	if _, e := s.ctl(ctx, "start"); e != nil {
		return e
	}
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	wait, cancel := context.WithTimeout(ctx, s.limit)
	defer cancel()
	for {
		st, e := updatecenter.Read(s.base+"/mailbox", s.role)
		if e == nil && st.Mode == updatecenter.Docker && st.Generation != p.generation && st.Fresh(time.Now()) &&
			st.Version == p.active && st.Phase == updatecenter.Idle && st.Task == nil &&
			st.Error == "" && s.checkUnit(wait, true) == nil {
			return nil
		}
		select {
		case <-wait.Done():
			return errors.New("未收到新监管进程的空闲心跳")
		case <-tick.C:
		}
	}
}

func (s *supervisorSite) refresh(ctx context.Context, h *hostUpgrade) error {
	// Share the installer's project lock for inspection and replacement.
	if e := s.directory(s.folder); e != nil {
		return e
	}
	project, e := supervisorLock(s.folder, true)
	if e != nil {
		return e
	}
	defer project.Close()
	bin, stamp := supervisorSwap{path: s.program}, supervisorSwap{path: s.stamp}
	for _, x := range []*supervisorSwap{&bin, &stamp} {
		if _, e = os.Lstat(x.backup()); !os.IsNotExist(e) {
			return fmt.Errorf("存在未完成的监管补装，请核对 %s", x.backup())
		}
	}
	p, e := s.plan(ctx, true)
	if e != nil {
		return e
	}
	if h.version != "" && p.to != h.version {
		return errors.New("目标版本必须与本机维护命令版本一致，请先用 --commands-only 安装指定版本")
	}
	fmt.Printf("宿主机监管程序 %s · %s · %s → %s\n业务镜像保留 %s，仅重启 %s\n", s.project, updatecenter.Arch(), p.from, p.to, p.active, filepath.Base(s.unit))
	if p.oldDigest == p.newDigest && p.from == p.to {
		fmt.Println("监管程序已是本机命令版本。")
		return nil
	}
	if !updatecenter.Newer(p.to, p.from) {
		return errors.New("拒绝降级或替换同版本不同摘要的监管程序")
	}
	if h.check {
		fmt.Println("预检通过，未停止服务或改写程序。")
		return nil
	}
	if !h.yes {
		answer, err := hostAnswer("请确认只更新该宿主监管程序，输入 yes 继续", "", false)
		if err != nil {
			return err
		}
		if answer != "yes" {
			return errors.New("已取消监管程序升级")
		}
	}
	defer func() {
		for _, x := range []*supervisorSwap{&bin, &stamp} {
			if x.pending != "" {
				_ = os.Remove(x.pending)
			}
		}
	}()
	mode := os.FileMode(0700)
	if s.role == updatecenter.Node {
		mode = 0755
	}
	e = bin.prepare(mode, func(w io.Writer) error {
		got, err := s.binary(s.candidate, s.cliRecord(), w)
		if err != nil {
			return err
		}
		if got != p.newDigest {
			return updatecenter.ErrStale
		}
		return nil
	})
	if e != nil {
		return e
	}
	e = stamp.prepare(0600, func(w io.Writer) error {
		_, err := io.WriteString(w, p.newDigest+"\n")
		return err
	})
	if e != nil {
		return e
	}
	if v, e := s.version(ctx, bin.pending); e != nil || v != p.to {
		return errors.New("待安装的监管程序无法在宿主目录运行")
	}
	if fresh, e := s.plan(ctx, true); e != nil || fresh != p {
		return errors.New("审核后安装记录、服务或任务已变化，请重新预检")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// The operation may lose the caller's connection. Never strand a stopped
	// unit merely because the caller cancelled after confirmation.
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
	defer cancel()
	if _, e = s.ctl(commit, "stop"); e != nil {
		_, resume := s.ctl(commit, "start")
		return errors.Join(e, resume)
	}
	started := false
	change := func() error {
		lock, err := supervisorLock(s.base+"/private/lock", false)
		if err != nil {
			return err
		}
		defer lock.Close()
		if fresh, err := s.plan(commit, false); err != nil || fresh != p {
			return errors.New("停机期间监管状态变化，拒绝替换")
		}
		if err = bin.install(); err != nil {
			return err
		}
		if err = stamp.install(); err != nil {
			return err
		}
		expected := p
		expected.from, expected.oldDigest = p.to, p.newDigest
		if actual, e := s.plan(commit, false); e != nil || actual != expected {
			return errors.New("替换后文件或服务记录不符")
		}
		return nil
	}
	e = change()
	if e == nil {
		started = true
		e = s.start(commit, p)
	}
	if e != nil {
		rollback, release := context.WithTimeout(context.Background(), 4*time.Minute)
		defer release()
		if started {
			if _, err := s.ctl(rollback, "stop"); err != nil {
				return errors.Join(e, err, errors.New("新监管服务未确认停止，已保留 .before-supervisor 副本"))
			}
		}
		if bin.saved || stamp.saved {
			lock, err := supervisorLock(s.base+"/private/lock", false)
			if err != nil {
				return errors.Join(e, err, errors.New("监管锁冲突，已保留原副本"))
			}
			err = errors.Join(bin.finish(true), stamp.finish(true))
			lock.Close()
			if err != nil {
				return errors.Join(e, err, errors.New("未能还原监管文件，请立即核实"))
			}
		}
		if err := s.start(rollback, p); err != nil {
			return errors.Join(e, err, errors.New("未能确认原监管服务恢复，请检查服务日志"))
		}
		return fmt.Errorf("已恢复原监管服务。%w", e)
	}
	if e = errors.Join(bin.finish(false), stamp.finish(false)); e != nil {
		return fmt.Errorf("监管程序已升级，请检查备份清理。%w", e)
	}
	fmt.Printf("监管程序已升级到 %s，业务版本保持 %s。\n", p.to, p.active)
	return nil
}
