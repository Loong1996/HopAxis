package updatecenter

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

// DockerConfig is supplied only by the operator on the Docker host.
// Compose inputs and their environment are as trusted as a local deployment.
type DockerConfig struct {
	SyncHost                                           func(context.Context, DockerConfig, string) error
	Supervisor                                         string
	Project, Service, Role, Bridge, StateDir, Packages string
	Files                                              []string
	CheckSetup                                         bool
}
type composePlatform struct {
	base                          panelBase
	ports                         PortPlan
	panelFingerprint              string
	archiveVersion, archiveDigest string
	DockerConfig
	arch         string
	docker       string
	dataMount    string
	launchDigest string
	containerID  string
}

const bridgeMount = "/run/hopaxis-update"
const registry = "ghcr.io/loong1996/hopaxis"

var serviceName = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{0,62}$")
var imageID = regexp.MustCompile("^sha256:[0-9a-f]{64}$")

type dockerLabels map[string]string
type imageDetails struct {
	ID                    string `json:"Id"`
	OS                    string `json:"Os"`
	Architecture, Variant string
	Config                struct {
		User       string
		Labels     dockerLabels
		Entrypoint []string
	}
}
type containerDetails struct {
	Image      string
	HostConfig engineHostConfig
	Config     struct {
		User       string
		Cmd        []string
		Entrypoint []string
		Labels     dockerLabels
		Env        []string
	}
	State  struct{ Running bool }
	Mounts []struct {
		Type, Source, Name, Destination string
		RW                              bool
	}
}

func (d *composePlatform) identity() string {
	return "docker/" + d.Project + "/" + d.Service + "/" + d.Role + "/" + strings.Join(d.Files, "|") + "/" + d.Bridge
}
func (d *composePlatform) exited() <-chan struct{} { return nil }
func (d *composePlatform) close()                  {}
func (d *composePlatform) run(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, d.docker, args...)
	cmd.Dir = filepath.Dir(d.Files[0])
	var out limitedBuffer
	cmd.Stdout = &out
	// Do not include Compose output or environment variables in RPCs/logs.
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("docker %s 执行失败: %w", args[0], err)
	}
	if out.over {
		return nil, errors.New("读取的 Docker 输出超过上限")
	}
	return out.data, nil
}

type limitedBuffer struct {
	data []byte
	over bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if len(b.data)+len(p) > 2<<20 {
		b.over = true
		return len(p), nil
	}
	b.data = append(b.data, p...)
	return len(p), nil
}
func (d *composePlatform) compose(ctx context.Context, overlay string, args ...string) ([]byte, error) {
	base := []string{"compose", "--project-name", d.Project, "--profile", "*"}
	for _, f := range d.Files {
		base = append(base, "-f", f)
	}
	if overlay != "" {
		base = append(base, "-f", filepath.Join(d.StateDir, overlay))
	}
	return d.run(ctx, 2*time.Minute, append(base, args...)...)
}
func (d *composePlatform) inspect(ctx context.Context, ref string) (artifact, error) {
	image, _, err := d.inspectUser(ctx, ref)
	return image, err
}

func (d *composePlatform) inspectUser(ctx context.Context, ref string) (artifact, string, error) {
	out, err := d.run(ctx, 20*time.Second, "image", "inspect", ref)
	if err != nil {
		return artifact{}, "", err
	}
	var imgs []imageDetails
	if json.Unmarshal(out, &imgs) != nil || len(imgs) != 1 {
		return artifact{}, "", errors.New("无法核验 Docker 镜像")
	}
	i := imgs[0]
	ver := i.Config.Labels["org.opencontainers.image.version"]
	if !imageID.MatchString(i.ID) || !ValidVersion(ver) || i.OS != "linux" || i.Config.Labels["org.opencontainers.image.source"] != "https://github.com/Loong1996/HopAxis" || !slices.Equal(i.Config.Entrypoint, []string{"/usr/local/bin/hopaxis"}) {
		return artifact{}, "", errors.New("仅支持有正式版本和来源标识的 HopAxis Linux 镜像")
	}
	arch := i.Architecture
	if arch == "arm" && i.Variant == "v7" {
		arch = "armv7"
	}
	if arch != "armv7" && arch != "amd64" && arch != "arm64" || d.arch != "" && arch != d.arch {
		return artifact{}, "", errors.New("镜像架构不匹配")
	}
	d.arch = arch
	return artifact{Version: ver, Digest: i.ID}, i.Config.User, nil
}

func hostPath(p string) string {
	if strings.HasPrefix(p, "/host_mnt/") {
		p = strings.TrimPrefix(p, "/host_mnt")
	}
	return filepath.Clean(p)
}

// Require the same effective storage and mailbox in the running container
// and the merged Compose file. The release image defaults DATA to /data.
// Reject conflicting overrides even when a later argument would undo them.
func (d *composePlatform) validPaths(cmd []string, env map[string]string) bool {
	if len(cmd) == 0 || cmd[0] != d.Role || env["HOPAXIS_UPDATE_BRIDGE"] != bridgeMount || env["HOPAXIS_ALLOW_UPDATES"] == "1" {
		return false
	}
	if data, present := env["HOPAXIS_DATA"]; present && data != "/data" {
		return false
	}
	for i := 1; i < len(cmd); i++ {
		arg := cmd[i]
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		key, val, inline := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-"), "=")
		var want string
		switch key {
		case "data":
			want = "/data"
		case "update-bridge":
			want = bridgeMount
		case "allow-updates":
			if !inline || val != "false" && val != "0" {
				return false
			}
			continue
		default:
			continue
		}
		if !inline {
			i++
			if i == len(cmd) {
				return false
			}
			val = cmd[i]
		}
		if val != want {
			return false
		}
	}
	return true
}

// Compare the effective launch settings read from the running container with
// Compose's rendered model. A missing .env can silently empty the controller
// address, Node identity or pinned key even when the data mount is unchanged.
// Keep the digest private. No arguments or environment values reach the panel.
func launchDigest(cmd []string, env map[string]string, isolation containerIsolation) string {
	settings := make(map[string]string)
	for k, v := range env {
		if strings.HasPrefix(k, "HOPAXIS_") && k != "HOPAXIS_DATA" && k != "HOPAXIS_UPDATE_BRIDGE" {
			settings[k] = v
		}
	}
	// The data and bridge paths are checked independently by validPaths.
	b, _ := json.Marshal(struct {
		Command   []string
		Settings  map[string]string
		Isolation containerIsolation
	}{cmd, settings, isolation})
	return fmt.Sprintf("sha256:%x", sha256.Sum256(b))
}

func (d *composePlatform) current(ctx context.Context) (artifact, error) {
	out, err := d.compose(ctx, "", "ps", "-q", d.Service)
	if err != nil {
		return artifact{}, err
	}
	id := strings.TrimSpace(string(out))
	if !imageID.MatchString("sha256:" + id) {
		return artifact{}, errors.New("需要正在运行且只有一个实例的指定 Compose 服务")
	}
	data, err := d.run(ctx, 20*time.Second, "container", "inspect", id)
	if err != nil {
		return artifact{}, err
	}
	var found []containerDetails
	if json.Unmarshal(data, &found) != nil || len(found) != 1 {
		return artifact{}, errors.New("无法识别本机容器")
	}
	c := found[0]
	env := make(map[string]string)
	for _, entry := range c.Config.Env {
		key, val, _ := strings.Cut(entry, "=")
		if prior, ok := env[key]; ok && prior != val {
			return artifact{}, errors.New("容器环境变量存在冲突")
		}
		env[key] = val
	}
	// During first enrollment the existing service has no mailbox yet.
	// A configured mailbox, including an empty override, must still match.
	_, alreadyManaged := env["HOPAXIS_UPDATE_BRIDGE"]
	enrolling := d.CheckSetup && !alreadyManaged
	if enrolling {
		env["HOPAXIS_UPDATE_BRIDGE"] = bridgeMount
	}
	if !c.State.Running || !imageID.MatchString(c.Image) || c.Config.Labels["com.docker.compose.project"] != d.Project || c.Config.Labels["com.docker.compose.service"] != d.Service ||
		!slices.Equal(c.Config.Entrypoint, []string{"/usr/local/bin/hopaxis"}) || env["HOPAXIS_DATA"] != "/data" || !d.validPaths(c.Config.Cmd, env) {
		return artifact{}, errors.New("容器角色、数据目录或更新授权不匹配")
	}
	mailbox, dataVolume := false, ""
	for _, m := range c.Mounts {
		if enrolling && m.Destination == bridgeMount {
			return artifact{}, errors.New("通信目录已被其他挂载占用")
		}
		if m.Destination == bridgeMount && m.RW && m.Type == "bind" && hostPath(m.Source) == d.Bridge {
			mailbox = true
		}
		if m.Destination == "/data" && m.RW && (m.Type == "bind" || m.Type == "volume") {
			if m.Type == "volume" {
				dataVolume = "volume:" + m.Name
			} else {
				dataVolume = "bind:" + hostPath(m.Source)
			}
		}
	}
	if !enrolling && !mailbox || dataVolume == "" || d.dataMount != "" && d.dataMount != dataVolume {
		return artifact{}, errors.New("挂载的更新目录或持久数据卷与本机配置不匹配")
	}
	digest := launchDigest(c.Config.Cmd, env, c.isolation())
	if d.launchDigest != "" && d.launchDigest != digest {
		return artifact{}, errors.New("运行实例的启动参数、挂载或权限已变更，请核对后重启宿主机更新服务")
	}
	image, err := d.inspect(ctx, c.Image)
	if err != nil {
		return artifact{}, err
	}
	base := d.panelBase()
	if base.marker != c.Config.Labels["io.hopaxis.install"] || !base.matches(c.HostConfig.PortBindings, d.ports) || dataVolume != "volume:hopaxis-panel-data" {
		base = panelBase{}
	}
	if (d.ports != (PortPlan{}) || d.base.host != 0) && base.host == 0 {
		return artifact{}, errors.New("管理端口或安装记录与受管配置不符")
	}
	d.base = base
	d.panelFingerprint = trustedController(c.Config.Cmd, env)
	d.containerID = id
	d.dataMount = dataVolume
	d.launchDigest = digest
	return image, nil
}

func (d *composePlatform) verify(ctx context.Context, a artifact) error {
	if !imageID.MatchString(a.Digest) {
		return ErrStale
	}
	got, err := d.inspect(ctx, a.Digest)
	if err != nil {
		return err
	}
	if got != a {
		return ErrStale
	}
	return nil
}
func (d *composePlatform) check(ctx context.Context, a artifact) error {
	got, err := d.current(ctx)
	if err != nil {
		return err
	}
	if got != a {
		return ErrStale
	}
	return nil
}

// A terminal container state is conclusive. A short inspection error is not:
// keep the normal readiness timeout when the daemon cannot be queried.
func (d *composePlatform) terminated(ctx context.Context) bool {
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	data, err := d.compose(probe, "image.override.json", "ps", "-a", "-q", d.Service)
	id := strings.TrimSpace(string(data))
	if err != nil || !imageID.MatchString("sha256:"+id) {
		return false
	}
	out, err := d.run(probe, 2*time.Second, "container", "inspect", "--format", "{{.State.Status}}", id)
	if err != nil {
		return false
	}
	state := strings.TrimSpace(string(out))
	return state == "exited" || state == "dead"
}

func (d *composePlatform) start(ctx context.Context, a artifact) error {
	return d.check(ctx, a)
}

// Classic Docker stores the image config ID. The containerd image store
// reports the manifest ID instead. Accept only the two exact IDs linked
// through the authenticated release archive, never a mutable tag alone.
func archiveIDs(filename, version string) ([]string, error) {
	f, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	reader := tar.NewReader(io.LimitReader(gz, 1<<30))
	tag := registry + ":" + strings.TrimPrefix(version, "v")
	config, manifest := "", ""
	refs := make(map[string]string)
	for count := 0; count < 4096; count++ {
		hdr, err := reader.Next()
		if err == io.EOF && config != "" {
			if manifest == "" {
				return []string{config}, nil
			}
			if refs[manifest] != config {
				return nil, errors.New("容器清单和镜像配置不匹配")
			}
			return []string{config, manifest}, nil
		}
		if err != nil {
			return nil, errors.New("镜像归档缺少完整清单")
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if name != "manifest.json" && name != "index.json" && (!strings.HasPrefix(name, "blobs/sha256/") || hdr.Size > 64<<10 || hdr.Typeflag != tar.TypeReg) {
			continue
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Size > 64<<10 {
			return nil, errors.New("镜像归档清单格式异常")
		}
		raw, err := io.ReadAll(reader)
		if err != nil {
			return nil, err
		}
		switch name {
		case "manifest.json":
			var images []struct {
				Config   string
				RepoTags []string
			}
			if config != "" || json.Unmarshal(raw, &images) != nil || len(images) != 1 || !slices.Equal(images[0].RepoTags, []string{tag}) || !strings.HasPrefix(images[0].Config, "blobs/sha256/") {
				return nil, errors.New("更新包的镜像标签或数量不匹配")
			}
			config = "sha256:" + strings.TrimPrefix(images[0].Config, "blobs/sha256/")
			if !imageID.MatchString(config) {
				return nil, errors.New("镜像配置摘要无效")
			}
		case "index.json":
			var idx struct {
				Manifests []struct {
					Digest      string
					Annotations map[string]string
				}
			}
			if manifest != "" || json.Unmarshal(raw, &idx) != nil || len(idx.Manifests) != 1 || !imageID.MatchString(idx.Manifests[0].Digest) {
				return nil, errors.New("镜像索引无效")
			}
			item := idx.Manifests[0]
			if n := item.Annotations["io.containerd.image.name"]; n != "" && n != tag {
				return nil, errors.New("镜像索引名称不符")
			}
			manifest = item.Digest
		default:
			var doc struct{ Config struct{ Digest string } }
			if json.Unmarshal(raw, &doc) == nil && imageID.MatchString(doc.Config.Digest) {
				want := fmt.Sprintf("%x", sha256.Sum256(raw))
				if name != "blobs/sha256/"+want {
					return nil, errors.New("镜像清单摘要不匹配")
				}
				refs["sha256:"+want] = doc.Config.Digest
			}
		}
	}
	return nil, errors.New("镜像归档内容过多")
}

func (d *composePlatform) stage(ctx context.Context, v string) (artifact, error) {
	if d.Packages != "" {
		real, err := filepath.EvalSymlinks(d.Packages)
		if err != nil || real != d.Packages {
			return artifact{}, errors.New("离线源须为实际绝对路径，不能含符号链接")
		}
	}
	filename, err := updater.FetchRelease(ctx, d.StateDir, d.Packages, v, d.arch, true)
	if err != nil {
		return artifact{}, err
	}
	defer os.Remove(filename)
	ids, err := archiveIDs(filename, v)
	if err != nil {
		return artifact{}, err
	}
	if _, err = d.run(ctx, 3*time.Minute, "image", "load", "--input", filename); err != nil {
		return artifact{}, err
	}
	image, err := d.inspect(ctx, registry+":"+strings.TrimPrefix(v, "v"))
	if err != nil {
		return artifact{}, err
	}
	if image.Version != v || !slices.Contains(ids, image.Digest) {
		return artifact{}, errors.New("载入的镜像与发布制品不符")
	}
	if d.Role == Node && d.Packages == "" {
		// Docker image IDs are not archive digests. Remember the exact tarball
		// consumed by this operation until the new container proves readiness.
		f, e := os.Open(filename)
		if e == nil {
			h := sha256.New()
			if _, e = io.Copy(h, f); e == nil {
				d.archiveVersion, d.archiveDigest = v, fmt.Sprintf("%x", h.Sum(nil))
			}
			f.Close()
		}
	}
	return image, nil
}
func (d *composePlatform) pruneDownload(target string, success bool) {
	if success && d.Role == Node && d.archiveVersion == target && d.Packages == "" {
		updater.PruneDownload(d.StateDir, target, d.arch, true, d.archiveDigest)
	}
	d.archiveVersion, d.archiveDigest = "", ""
}

// A local alias of an immutable image ID avoids pulling a mutable latest tag.
// Only this service is recreated. No down, volume deletion, build or shell.
func (d *composePlatform) replace(ctx context.Context, a artifact) error {
	if err := d.verify(ctx, a); err != nil {
		return err
	}
	tag := "hopaxis-local-update:" + strings.TrimPrefix(a.Digest, "sha256:")
	if _, err := d.run(ctx, 15*time.Second, "image", "tag", a.Digest, tag); err != nil {
		return err
	}
	overlay := d.overlay(tag)
	if err := d.checkOverlay(ctx, a); err != nil {
		return err
	}
	if err := writeJSON(d.StateDir, "image.override.json", overlay, 0600); err != nil {
		return err
	}
	if _, err := d.compose(ctx, "image.override.json", "up", "-d", "--no-deps", "--force-recreate", "--no-build", "--pull", "never", d.Service); err != nil {
		return err
	}
	return nil
}

// Preflight a temporary overlay without modifying the active service's
// published overlay. Run once before draining, then again before applying.
func (d *composePlatform) checkOverlay(ctx context.Context, a artifact) error {
	const name = "image.check.json"
	tag := "hopaxis-local-update:" + strings.TrimPrefix(a.Digest, "sha256:")
	overlay := d.overlay(tag)
	if err := writeJSON(d.StateDir, name, overlay, 0600); err != nil {
		return err
	}
	defer os.Remove(filepath.Join(d.StateDir, name))
	return d.validateCompose(ctx, name, tag, artifact{})
}

func (d *composePlatform) validateCompose(ctx context.Context, name, tag string, initial artifact) error {
	config, err := d.compose(ctx, name, "config", "--format", "json")
	if err != nil {
		return err
	}
	var m struct {
		Services map[string]composeService
		Volumes  map[string]volumeDef
	}
	if json.Unmarshal(config, &m) != nil {
		return errors.New("无法核验 Compose 合并结果")
	}
	svc, ok := m.Services[d.Service]
	var defaultUser string
	if d.CheckSetup {
		// Enrollment adds a mailbox only. Never combine it with a change
		// of image hidden in an edited Compose file or stale local tag.
		if !ok || svc.Image == "" {
			return errors.New("缺少 Compose 服务镜像")
		}
		image, user, err := d.inspectUser(ctx, svc.Image)
		defaultUser = user
		if err != nil || image != initial {
			return errors.New("首次接入要求 Compose 选用已运行的同一个本机镜像")
		}
		tag = svc.Image
	}
	if !ok || svc.Image != tag || !d.validPaths(svc.Command, svc.Environment) ||
		svc.Entrypoint != nil && !slices.Equal(svc.Entrypoint, []string{"/usr/local/bin/hopaxis"}) {
		return errors.New("更新后的 Compose 角色、镜像或更新授权不匹配")
	}
	if !d.CheckSetup && svc.User == "" {
		// A candidate tag need not exist at preflight. Inspect the immutable
		// image ID that the temporary overlay represents instead.
		id := "sha256:" + strings.TrimPrefix(tag, "hopaxis-local-update:")
		if !imageID.MatchString(id) {
			return ErrStale
		}
		image, user, err := d.inspectUser(ctx, id)
		if err != nil || image.Digest != id {
			return ErrStale
		}
		defaultUser = user
	}
	if d.base.host != 0 || d.ports != (PortPlan{}) {
		m := portMap{}
		for _, b := range svc.Ports {
			key := fmt.Sprint(b.Target) + "/" + b.Protocol
			m[key] = append(m[key], binding{b.IP, b.Published})
		}
		if d.base != d.panelBase() || !d.base.matches(m, d.ports) {
			return errors.New("合并后的端口映射与已授权配置不一致")
		}
	}
	isolation, err := svc.isolation(defaultUser, m.Volumes)
	if err != nil {
		return err
	}
	if d.launchDigest == "" || launchDigest(svc.Command, svc.Environment, isolation) != d.launchDigest {
		return errors.New("Compose 启动命令、环境、权限或挂载与运行实例不一致，请核对 .env 和服务配置")
	}
	var data string
	var mb bool
	for _, v := range svc.Volumes {
		if v.ReadOnly {
			continue
		}
		if v.Target == bridgeMount && v.Type == "bind" && v.Source == d.Bridge {
			mb = true
		}
		if v.Target == "/data" {
			if v.Type == "volume" && m.Volumes[v.Source].Name != "" {
				data = "volume:" + m.Volumes[v.Source].Name
			}
			if v.Type == "bind" && filepath.IsAbs(v.Source) {
				data = "bind:" + v.Source
			}
		}
	}
	if !mb || data == "" || data != d.dataMount {
		return errors.New("合并后的 Compose 未保留原数据和更新目录")
	}
	return nil
}

// RunDocker serves exactly one preconfigured local Compose project and service.
func RunDocker(ctx context.Context, c DockerConfig) error {
	if !serviceName.MatchString(c.Project) || !serviceName.MatchString(c.Service) || len(c.Files) == 0 || len(c.Files) > 8 {
		return errors.New("请明确指定本机 Compose 项目、服务和配置文件")
	}
	if !filepath.IsAbs(c.StateDir) || !filepath.IsAbs(c.Bridge) {
		return errors.New("状态目录和通信目录须为绝对路径")
	}
	resolved, err := filepath.EvalSymlinks(c.Bridge)
	if err != nil || resolved != c.Bridge {
		return errors.New("通信目录须为实际绝对路径，不能含符号链接")
	}
	for _, p := range append(slices.Clone(c.Files), c.StateDir, c.Packages) {
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) || !noControl(p) {
			return errors.New("配置文件与本机更新目录须使用绝对路径")
		}
		// An offline disk may be detached while the host recovers from a
		// failed switch. Require its real path and accessibility at stage time.
		if p == c.Packages && !slices.Contains(c.Files, p) && p != c.StateDir {
			rel, err := filepath.Rel(c.Bridge, p)
			if err != nil || filepath.IsLocal(rel) || filepath.Clean(p) != p {
				return errors.New("离线包需位于通信目录外的独立目录")
			}
			continue
		}
		real, err := filepath.EvalSymlinks(filepath.Dir(p))
		if err != nil {
			return err
		}
		filename := filepath.Join(real, filepath.Base(p))
		rel, err := filepath.Rel(c.Bridge, filename)
		if err != nil || filepath.IsLocal(rel) {
			return errors.New("不能将 Compose 配置、离线包和私有状态放在容器可写的通信目录")
		}
	}
	for _, path := range c.Files {
		if st, err := os.Lstat(path); err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 {
			return errors.New("请使用只有部署者能修改的独立 Compose 配置文件")
		}
	}
	path, err := exec.LookPath("docker")
	if err != nil || !filepath.IsAbs(path) {
		return errors.New("未找到本机 Docker CLI")
	}
	backend := &composePlatform{DockerConfig: c, docker: path}
	if c.CheckSetup {
		current, err := backend.current(ctx)
		if err != nil {
			return err
		}
		return backend.validateCompose(ctx, "", "", current)
	}
	host := Host{StateDir: c.StateDir, Bridge: c.Bridge, Role: c.Role, Packages: c.Packages, mode: Docker, platform: backend}
	return host.run(ctx)
}
