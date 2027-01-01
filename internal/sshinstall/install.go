package sshinstall

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/bootstrap"
	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type Install struct {
	KernelActions                                        string
	RelayFront                                           bool
	Node, Controller, Fingerprint, Version, Digest, Mode string
	Drivers, Proxy, Relay                                bool
}

// Only a controller-approved relay plan may supply a TCP address. Keep the
// ordinary SSH address and package origin validators HTTPS-only.
func ValidNodeController(s string, relay bool) bool {
	return ValidOrigin(s, relay) || relay && spec.ValidManagementTCP(s) && ValidOrigin("https://"+strings.TrimPrefix(s, "tcp://"), true)
}

func (in Install) validate() error {
	if !validActions(in.KernelActions) || in.Relay && in.RelayFront || !grantID.MatchString(in.Node) || !ValidNodeController(in.Controller, in.Relay) || !distribution.ValidDigest(in.Fingerprint) ||
		!distribution.ValidVersion(in.Version) || !distribution.ValidDigest(in.Digest) ||
		!slices.Contains([]string{"native", "docker", "compose"}, in.Mode) || in.Mode != "native" && in.Drivers || in.Relay && in.Proxy {
		return errors.New("请核对节点 ID、控制器 HTTPS 地址、指纹、安装版本和模式")
	}
	return nil
}

func (in Install) reserve() int64 {
	if in.Mode != "native" {
		return 524288
	}
	if in.Drivers {
		return 393216
	}
	return 98304
}

func flag(v bool) string {
	if v {
		return "1"
	}
	return "0"
}
func (in Install) journal(arch string) string {
	mode := in.Mode
	if mode == "compose" {
		mode = "docker"
	}
	raw := strings.Join([]string{mode, flag(in.Mode == "compose"), in.Version, arch, in.Node,
		in.Controller, in.Fingerprint, "", "", flag(in.Drivers), flag(in.Proxy), ""}, "\n")
	if in.KernelActions != "" {
		raw += "kernel-actions=" + in.KernelActions + "\n"
	}
	if in.RelayFront {
		raw += "allow-management-relays=1\n"
	}
	return identity.Hash(raw)
}

type Artifact struct {
	Name   string
	Size   int64
	Digest string
	File   *os.File
}

func (in Install) script(arch string, files []Artifact) (string, error) {
	if e := in.validate(); e != nil {
		return "", e
	}
	if (arch != "amd64" && arch != "arm64" && arch != "armv7") || len(files) == 0 ||
		files[0].Name != distribution.ManifestName || files[0].Digest != in.Digest {
		return "", errProtocol
	}
	// One SSH channel per deployment. Read a fixed byte count for each
	// artifact and verify it on the recipient *before* starting any program.
	// An interrupted stream cannot turn leftover bytes into shell input.
	var b strings.Builder
	b.WriteString(`set -efu
umask 077
stage=$(mktemp -d /tmp/hopaxis-transfer.XXXXXXXX)
finish(){ set +f; rm -f -- "$stage"/*; rmdir -- "$stage" || :; }
trap finish EXIT
trap 'exit 1' HUP INT TERM
cd "$stage"
`)
	seen := map[string]bool{}
	for _, f := range files {
		if f.Size <= 0 || f.Size > distribution.NodeLimit(f.Name) || !distribution.ValidDigest(f.Digest) || seen[f.Name] {
			return "", errProtocol
		}
		seen[f.Name] = true
		fmt.Fprintf(&b, "echo 'HOPAXIS_FILE %s'\nhead -c %d > %s\nprintf '%%s  %%s\\n' %s %s | sha256sum -c - >/dev/null\n", f.Name, f.Size, f.Name, f.Digest, f.Name)
	}
	// This enters the same embedded launcher, manifest check and approved
	// join-node.sh used for one-paste installs. All its files are now local.
	params := fmt.Sprintf(`export HOPAXIS_VERSION=%s
export HOPAXIS_MIRRORS='' HOPAXIS_MIRROR_ONLY=1
export HOPAXIS_SUMS_SHA256=%s HOPAXIS_CA_FILE='' HOPAXIS_INSTALL_TRACE=''
official=''
archs=%s
panel=%s
issued=%d
deploy=%s
space=%d
offline="$stage"`, quote(in.Version), quote(in.Digest), quote(arch), quote(in.Controller), time.Now().Unix(), in.Mode, in.reserve())
	mode := in.Mode
	if mode == "compose" {
		mode = "docker --compose"
	}
	run := "sh ./join-node.sh " + mode + " --automated --offline \"$offline\" --controller " + quote(in.Controller) +
		" --fingerprint " + quote(in.Fingerprint) + " --id " + quote(in.Node)
	if in.Drivers {
		run += " --drivers"
	}
	if in.Proxy {
		run += " --proxy"
	}
	if in.KernelActions != "" {
		run += " --kernel-actions " + quote(in.KernelActions)
	}
	if in.RelayFront {
		run += " --allow-management-relays"
	}
	// SSH target policies are an outer ceiling. A fresh Node must not
	// gain maintenance or relay permissions absent from this approval.
	if in.KernelActions == "" {
		params += "\nexport HOPAXIS_ALLOW_KERNELS=0"
	}
	if !in.RelayFront {
		params += "\nexport HOPAXIS_ALLOW_MANAGEMENT_RELAYS=0"
	}
	b.WriteString(strings.NewReplacer("#HA_PARAMS", params, "#HA_JOIN", run).Replace(bootstrap.Program))
	return b.String(), nil
}

// Only server-generated, limited relay enrollment (never browser input).
func (c *Connection) EnrollRelay(authorizations []string) error {
	err := errors.New("反向管理授权未完成，请核对本机许可及 IX 上的专用 SSH 账号")
	if !c.host.RelaySetup || len(authorizations) < 1 || len(authorizations) > 2 {
		return err
	}
	for _, body := range authorizations {
		if len(body) > 32<<10 || !strings.HasPrefix(body, "# HopAxis restricted relay enrollment v1\n") ||
			strings.ContainsRune(body, 0) {
			return err
		}
		session, e := c.client.NewSession()
		if e != nil {
			return errNetwork
		}
		session.Stdin = strings.NewReader(body)
		session.Stdout = io.Discard
		session.Stderr = io.Discard
		e = session.Run(c.root("exec /bin/sh -se"))
		session.Close()
		if e != nil {
			return err
		}
	}
	return nil
}

// Neither remote output nor input is copied to errors, logs or audit. Only
// allow-listed transitions reach the task worker. A remote success marker
// is a hint; the controller verifies enrollment and mTLS independently.
type Hooks struct {
	Confirm func() error
	Stage   func(string) error
	Issue   func() (string, error)
	Proxy   string
}

func (c *Connection) Deploy(in Install, env Environment, files []Artifact, hooks Hooks) error {
	if !c.host.Allows(in.KernelActions, in.RelayFront) || c.host.Node != "" && in.Node != c.host.Node {
		return errPolicy
	}
	if hooks.Confirm == nil || hooks.Stage == nil || hooks.Issue == nil || in.Proxy != (hooks.Proxy != "") || strings.ContainsAny(hooks.Proxy, "\n\r\x00") {
		return errProtocol
	}
	script, e := in.script(env.Arch, files)
	if e != nil {
		return e
	}
	s, e := c.client.NewSession()
	if e != nil {
		return errNetwork
	}
	defer s.Close()
	w, e := s.StdinPipe()
	if e != nil {
		return errNetwork
	}
	output, e := s.StdoutPipe()
	if e != nil {
		return errNetwork
	}
	s.Stderr = io.Discard
	if s.Start(c.root(script)) != nil {
		return errNetwork
	}
	reader := bufio.NewScanner(io.LimitReader(output, 128<<10))
	reader.Buffer(make([]byte, 4096), 8192)
	fileIndex := 0
	confirmed, issued, proxy, reported := false, false, false, false
	phase := "transfer"
	for reader.Scan() {
		line := reader.Text()
		switch {
		case strings.HasPrefix(line, "HOPAXIS_FILE "):
			if fileIndex >= len(files) || line != "HOPAXIS_FILE "+files[fileIndex].Name {
				return errProtocol
			}
			f := files[fileIndex]
			if _, e = io.CopyN(w, f.File, f.Size); e != nil {
				return errors.New("SSH 安装包传输中断，请核对空间、权限与网络")
			}
			fileIndex++
		case fileIndex != len(files):
			return errProtocol
		case line == "HOPAXIS_INPUT fingerprint":
			if confirmed {
				return errProtocol
			}
			if e = hooks.Confirm(); e != nil {
				return e
			}
			if _, e = io.WriteString(w, in.Fingerprint+"\n"); e != nil {
				return errNetwork
			}
			confirmed = true
		case line == "HOPAXIS_INPUT proxy":
			if !confirmed || proxy || !in.Proxy || issued {
				return errProtocol
			}
			if _, e = io.WriteString(w, hooks.Proxy+"\n"); e != nil {
				return errNetwork
			}
			proxy = true
		case line == "HOPAXIS_INPUT token":
			if !confirmed || phase != "enroll" || issued {
				return errors.New("节点拒绝登记，请核对管理地址、节点 ID 和授权后重试")
			}
			token, err := hooks.Issue()
			if err != nil {
				return err
			}
			if _, e = io.WriteString(w, token+"\n"); e != nil {
				return errNetwork
			}
			issued = true
		case strings.HasPrefix(line, "HOPAXIS_STAGE "):
			next := strings.TrimPrefix(line, "HOPAXIS_STAGE ")
			if next == "failed" {
				return stageError(phase)
			}
			if !confirmed || !slices.Contains([]string{"download", "verify", "install", "start", "enroll", "online"}, next) {
				return errProtocol
			}
			if next == "online" {
				reported = true
				continue
			}
			if e = hooks.Stage(next); e != nil {
				return e
			}
			phase = next
		}
	}
	w.Close()
	if reader.Err() != nil {
		return errProtocol
	}
	if s.Wait() != nil || !reported {
		return stageError(phase)
	}
	return nil
}
func stageError(phase string) error {
	switch phase {
	case "verify", "download":
		return errors.New("安装包验证失败，请重新准备同版清单与完整安装包")
	case "install":
		return errors.New("安装未完成，请核对安装记录、磁盘空间、Docker 及同名服务")
	case "start":
		return errors.New("节点未启动，请核对服务、版本及数据目录的权限")
	case "enroll":
		return errors.New("尚未完成登记或心跳验证，请核对控制器地址、代理、中继与时钟")
	}
	return errors.New("传输或校验失败，请核对完整发布包、远端环境和既有安装记录")
}
