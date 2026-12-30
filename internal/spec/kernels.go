// Kernel management is negotiated independently of HopAxis binary updates.
// Paths in an inventory are diagnostics only. Commands never carry a path,
// download URL, archive member name or executable arguments.
package spec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

const KernelFeature = "kernels-v1"

type KernelStatus struct {
	Driver   string `json:"driver"`
	State    string `json:"state"`
	Path     string `json:"path,omitempty"`
	Version  string `json:"version,omitempty"`
	Latest   string `json:"latest,omitempty"`
	Previous string `json:"previous,omitempty"`
	Managed  bool   `json:"managed,omitempty"`
	Active   int    `json:"active,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Digest   string `json:"digest,omitempty"`
}

type KernelInventory struct {
	Generation int64          `json:"generation"`
	OS         string         `json:"os"`
	Arch       string         `json:"arch"`
	Manifest   string         `json:"manifest,omitempty"`
	Offline    bool           `json:"offline,omitempty"`
	Allowed    []string       `json:"allowed"`
	Items      []KernelStatus `json:"items"`
}

func (v KernelInventory) Fingerprint() string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type KernelReport struct {
	KernelInventory
	Checked time.Time      `json:"checked"`
	Running string         `json:"running,omitempty"`
	Receipt *KernelReceipt `json:"receipt,omitempty"`
}

type KernelReceipt struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

type KernelTarget struct {
	Node    string `json:"node"`
	Driver  string `json:"driver"`
	Version string `json:"version,omitempty"`
}

type KernelCommand struct {
	Restart  bool           `json:"restart,omitempty"`
	ID       string         `json:"id"`
	Node     string         `json:"node"`
	Action   string         `json:"action"`
	Targets  []KernelTarget `json:"targets"`
	Expected string         `json:"expected"`
	Release  string         `json:"release"`
	Manifest string         `json:"manifest,omitempty"`
	Arch     string         `json:"arch"`
	Expires  time.Time      `json:"expires"`
}

type KernelReply struct {
	Task   *KernelCommand `json:"task,omitempty"`
	Cancel string         `json:"cancel,omitempty"`
	Ack    string         `json:"ack,omitempty"`
}

type KernelRequirement struct {
	Node       string `json:"node"`
	Driver     string `json:"driver"`
	State      string `json:"state"`
	Version    string `json:"version,omitempty"`
	CanInstall bool   `json:"can_install"`
	CanUpgrade bool   `json:"can_upgrade"`
	CanRefresh bool   `json:"can_refresh"`
	Reason     string `json:"reason,omitempty"`
}

// This list is also the wire allowlist. A future driver is never implicitly
// executable by an older Node.
func KernelNames() []string {
	return []string{"native", "gost-relay", "realm", "gost", "nginx", "socat", "nftables", "iptables", "fxp-v1", "fxp-v2udp", "fxp-v3", "external"}
}

func ListenerKernel(l Listener) string {
	if ManagedNAT(l.Driver) {
		return strings.TrimSuffix(l.Driver, "-managed")
	}
	if l.Driver == "gost" && l.Tunnel != nil {
		return "gost-relay"
	}
	return l.Driver
}

func KernelPermission(action string) string {
	switch action {
	case "install":
		return "install"
	case "upgrade", "repair", "rollback":
		return "upgrade"
	case "remove":
		return "remove"
	case "refresh":
		return "refresh"
	}
	return ""
}

func (v KernelInventory) Find(name string) (KernelStatus, bool) {
	for _, item := range v.Items {
		if item.Driver == name {
			return item, true
		}
	}
	return KernelStatus{}, false
}

// Authorizations are checked by the target Node even if a controller sends
// a command directly, bypassing the browser and the preview API.
func (v KernelInventory) Allows(action string) bool {
	p := KernelPermission(action)
	return p == "refresh" || p != "" && slices.Contains(v.Allowed, p)
}

func (v KernelInventory) SupportsPackages() bool {
	return v.OS == "linux" && slices.Contains([]string{"amd64", "arm64", "armv7"}, v.Arch)
}

func (c KernelCommand) NeedsPackage() bool {
	return c.Action == "install" || c.Action == "upgrade" || c.Action == "repair"
}

func (c KernelCommand) Validate(v KernelInventory, id, release string, now time.Time) error {
	if c.Node != id || c.Release != release || c.Arch != v.Arch || c.Manifest != v.Manifest || c.Expected != v.Fingerprint() ||
		len(c.Targets) == 0 || len(c.Targets) > len(KernelNames()) || !kernelTaskID.MatchString(c.ID) ||
		!now.Before(c.Expires) || c.Expires.After(now.Add(20*time.Minute)) {
		return errors.New("内核维护授权已改变或过期，请重新预览")
	}
	if !v.Allows(c.Action) {
		return errors.New("本机未授权此内核操作")
	}
	if c.Action != "refresh" && !v.SupportsPackages() {
		return errors.New("本机架构不支持外置内核维护")
	}
	if c.NeedsPackage() {
		digest, err := hex.DecodeString(v.Manifest)
		if err != nil || len(digest) != 32 || !(release == "dev" || ValidVersion(release)) {
			return errors.New("本机尚未指定对应版本的可信内核发布清单")
		}
	}
	seen := map[string]bool{}
	restart := false
	for _, target := range c.Targets {
		item, ok := v.Find(target.Driver)
		if !ok || target.Node != id || seen[target.Driver] || !slices.Contains(KernelNames(), target.Driver) {
			return errors.New("内核维护范围无效")
		}
		seen[target.Driver] = true
		if (c.Action == "refresh" || c.Action == "remove") && target.Version != "" || len(target.Version) > 32 {
			return errors.New("内核目标版本无效")
		}
		if c.Action == "refresh" {
			continue
		}
		if item.Driver != "realm" && item.Driver != "gost" {
			return errors.New("仅支持管理 Realm 和 GOST 发布包")
		}
		if c.NeedsPackage() && (target.Version == "" || target.Version != item.Latest) {
			return errors.New("请选择本机版本支持的内核")
		}
		switch c.Action {
		case "install":
			if item.State != "missing" || item.Active != 0 {
				return errors.New("只允许安装缺失的内核")
			}
		case "upgrade":
			if item.State != "incompatible" || item.Version == target.Version {
				return errors.New("没有可用的内核升级")
			}
		case "repair":
			if item.State == "missing" && !item.Managed {
				return errors.New("请先安装缺失的内核")
			}
		case "rollback":
			if item.Previous == "" || target.Version != item.Previous || !item.Managed {
				return errors.New("没有匹配的内核回退版本")
			}
		case "remove":
			if item.Active != 0 || !item.Managed {
				return errors.New("只能卸载本机受管且未使用的内核")
			}
		}
		restart = restart || item.Active > 0
	}
	if c.Restart != restart {
		return errors.New("受影响的监听已变化，请重新核对连接影响")
	}
	return nil
}

var kernelTaskID = regexp.MustCompile(`^[a-zA-Z0-9]{20,64}$`)
