package distribution

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	DriverVersionsName = "hopaxis-drivers.json"
	MaxArchive         = 1 << 30
)

var architectures = []string{"amd64", "arm64", "armv7"}
var driverVersion = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)

// Only these names may reach the writable cache or the SSH bootstrap reader.
// A signed release can contain many other assets (mobile apps, SDKs, etc.).
func NodeLimit(name string) int64 {
	switch name {
	case ManifestName:
		return MaxManifest
	case DriverVersionsName:
		return 4096
	case "hopaxis-forwardxwg-linux.tar.gz":
		return 32 << 20
	case "join-node.sh", "setup-bbr.sh", "install.sh", "load-image.sh", "hopaxis-node.service", "hopaxis-manage.sh", "hopaxis-manage-linux.py", "install-panel-docker.sh":
		return 256 << 10
	case "hopaxis-dev-linux.tar.gz", "hopaxis-offline-linux.tar.gz":
		return 512 << 20
	}
	for _, arch := range architectures {
		switch name {
		case "hopaxis-claim-linux-" + arch:
			return 16 << 20
		case "hopaxis-linux-" + arch, "hopaxis-drivers-linux-" + arch + ".tar.gz":
			return 128 << 20
		case "hopaxis-tools-linux-" + arch + ".tar.gz":
			return 32 << 20
		case "hopaxis-docker-linux-" + arch + ".tar.gz":
			return MaxArchive
		}
	}
	return 0
}

type Selection struct {
	Architectures []string `json:"architectures"`
	Native        bool     `json:"native"`
	Docker        bool     `json:"docker"`
	Drivers       bool     `json:"drivers"`
}

func (s Selection) Validate() error {
	if len(s.Architectures) == 0 || len(s.Architectures) > len(architectures) || (!s.Native && !s.Docker) || (s.Drivers && !s.Native) {
		return errors.New("请至少选择一种架构和部署方式，外置驱动仅适用于原生安装")
	}
	for i, arch := range s.Architectures {
		if !slices.Contains(architectures, arch) || slices.Contains(s.Architectures[:i], arch) {
			return errors.New("请选择不重复的 amd64、arm64 或 armv7")
		}
	}
	return nil
}

func (s Snapshot) driverArchive(arch string) string {
	small := "hopaxis-drivers-linux-" + arch + ".tar.gz"
	if s.Files[small] != "" {
		return small
	}
	if s.Version == "dev" {
		return "hopaxis-dev-linux.tar.gz"
	}
	return "hopaxis-offline-linux.tar.gz"
}

func (s Snapshot) Required(sel Selection) ([]string, error) {
	if err := sel.Validate(); err != nil {
		return nil, err
	}
	names := []string{"join-node.sh"}
	// Pre-helper releases have no host installer in the manifest.
	bbr := s.Files["setup-bbr.sh"] != ""
	if bbr {
		names = append(names, "setup-bbr.sh")
	}
	if sel.Native {
		names = append(names, "install.sh", "hopaxis-node.service")
	}
	// Optional global management and non-systemd companions. Old manifests remain usable.
	if s.Files["hopaxis-manage-linux.py"] != "" {
		names = append(names, "hopaxis-manage.sh", "hopaxis-manage-linux.py", "install-panel-docker.sh")
		if !sel.Native {
			names = append(names, "install.sh")
		}
	}
	if sel.Docker {
		names = append(names, "load-image.sh")
	}
	if sel.Drivers && s.Files["hopaxis-forwardxwg-linux.tar.gz"] != "" {
		names = append(names, "hopaxis-forwardxwg-linux.tar.gz")
	}
	if sel.Drivers && s.Files[DriverVersionsName] != "" {
		names = append(names, DriverVersionsName)
	}
	for _, arch := range sel.Architectures {
		if helper := "hopaxis-claim-linux-" + arch; s.Files[helper] != "" {
			names = append(names, helper)
		}
		if runtime := "hopaxis-tools-linux-" + arch + ".tar.gz"; sel.Native && s.Files[runtime] != "" {
			names = append(names, runtime)
		}
		if sel.Native || (bbr && sel.Docker) {
			names = append(names, "hopaxis-linux-"+arch)
		}
		if sel.Drivers {
			if name := s.driverArchive(arch); !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
		if sel.Docker {
			names = append(names, "hopaxis-docker-linux-"+arch+".tar.gz")
		}
	}
	for _, name := range names {
		if !ValidDigest(s.Files[name]) {
			return nil, fmt.Errorf("受信发布清单缺少 %s，请更换包含该项的同版发布包", name)
		}
	}
	return names, nil
}

type NodeRelease struct {
	Snapshot
	Native         []string          `json:"native"`
	Docker         []string          `json:"docker"`
	Drivers        []string          `json:"drivers"`
	DriverVersions map[string]string `json:"driver_versions,omitempty"`
	Missing        []string          `json:"missing"`
	Bytes          int64             `json:"bytes"`
}

// Once a release advertises the host helper, an incomplete local mirror
// must not be mistaken for a legacy release that never shipped the helper.
func (r NodeRelease) Required(sel Selection) ([]string, error) {
	if slices.Contains(r.Missing, "setup-bbr.sh") {
		return nil, errors.New("请先补齐同版 BBR 安装脚本 setup-bbr.sh")
	}
	if sel.Native {
		for _, arch := range sel.Architectures {
			if slices.Contains(r.Missing, "hopaxis-tools-linux-"+arch+".tar.gz") {
				return nil, errors.New("请补齐同版节点运行组件")
			}
		}
	}
	return r.Snapshot.Required(sel)
}

// Build availability strictly from the files actually checked for this
// source, not everything the release publisher included in SHA256SUMS.
func Describe(s Snapshot, versions map[string]string) NodeRelease {
	r := NodeRelease{Snapshot: s, Native: []string{}, Docker: []string{}, Drivers: []string{}, Missing: []string{}, DriverVersions: versions}
	if s.Files["join-node.sh"] == "" {
		r.Missing = append(r.Missing, "join-node.sh")
		return r
	}
	for _, arch := range architectures {
		if s.Files["hopaxis-linux-"+arch] != "" && s.Files["hopaxis-node.service"] != "" && slices.Contains(s.MirrorScripts, "install.sh") {
			r.Native = append(r.Native, arch)
			if s.Files[s.driverArchive(arch)] != "" {
				r.Drivers = append(r.Drivers, arch)
			}
		}
		if s.Files["hopaxis-docker-linux-"+arch+".tar.gz"] != "" && slices.Contains(s.MirrorScripts, "load-image.sh") &&
			(s.Files["setup-bbr.sh"] == "" || s.Files["hopaxis-linux-"+arch] != "") {
			r.Docker = append(r.Docker, arch)
		}
	}
	return r
}

func verifySmall(name string, b []byte) (map[string]string, error) {
	switch name {
	case "join-node.sh", "install.sh", "load-image.sh":
		if !mirrorScript(b) {
			return nil, fmt.Errorf("%s 缺少严格镜像与清单校验支持", name)
		}
	case DriverVersionsName:
		var versions map[string]string
		if json.Unmarshal(b, &versions) != nil || len(versions) != 2 || !driverVersion.MatchString(versions["realm"]) || !driverVersion.MatchString(versions["gost"]) {
			return nil, errors.New("驱动版本元数据无效")
		}
		return versions, nil
	}
	return nil, nil
}

func VerifySmall(name string, b []byte, expected string) (map[string]string, error) {
	if len(b) == 0 || int64(len(b)) > NodeLimit(name) || hash(b) != expected {
		return nil, fmt.Errorf("%s 的 SHA-256 或文件大小不符", name)
	}
	return verifySmall(name, b)
}

// Verify the ELF machine and word size without ever running an uploaded file
// on the controller. The installer checks the actual version on the target.
func checkArchitecture(f io.ReaderAt, name string) error {
	arch, ok := strings.CutPrefix(name, "hopaxis-linux-")
	if !ok {
		arch, ok = strings.CutPrefix(name, "hopaxis-claim-linux-")
	}
	if !ok {
		return nil
	}
	var b [20]byte
	machine := map[string]byte{"amd64": 62, "arm64": 183, "armv7": 40}
	class := byte(2)
	if arch == "armv7" {
		class = 1
	}
	if _, err := f.ReadAt(b[:], 0); err != nil || string(b[:4]) != "\x7fELF" || b[4] != class || b[5] != 1 || b[18] != machine[arch] || b[19] != 0 {
		return fmt.Errorf("%s 与目标 Linux 架构不符", name)
	}
	return nil
}

// Verification uses ReadAt, leaving the descriptor positioned at the start.
func verifyNodeFile(f *os.File, name, expected string) (map[string]string, error) {
	limit := NodeLimit(name)
	if limit <= 0 || !ValidDigest(expected) {
		return nil, os.ErrInvalid
	}
	body := io.NewSectionReader(f, 0, limit+1)
	if limit <= MaxManifest {
		b, err := io.ReadAll(body)
		if err != nil {
			return nil, err
		}
		return VerifySmall(name, b, expected)
	}
	h := sha256.New()
	if n, err := io.Copy(h, body); err != nil || n <= 0 || n > limit || hex.EncodeToString(h.Sum(nil)) != expected {
		return nil, fmt.Errorf("%s 的 SHA-256 或文件大小不符", name)
	}
	return nil, checkArchitecture(f, name)
}

// OpenNodeFile does not trust file names, a prior successful scan, or a digest
// supplied by a remote server. Recheck the manifest and the open descriptor.
func OpenNodeFile(root *os.Root, version, digest, name string) (*os.File, error) {
	if !ValidDigest(digest) || NodeLimit(name) == 0 {
		return nil, os.ErrNotExist
	}
	release, err := localSnapshot(root, version)
	if err != nil || release.Digest != digest {
		return nil, os.ErrNotExist
	}
	expected := release.Files[name]
	if name == ManifestName {
		expected = digest
	}
	if expected == "" {
		return nil, os.ErrNotExist
	}
	f, err := regularFile(root, version+"/"+name, NodeLimit(name))
	if err != nil {
		return nil, err
	}
	if _, err := verifyNodeFile(f, name, expected); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Memo only optimizes repeated control-panel inventories. Public cache and
// internal transfer reads verify bytes independently from these observations.
type Inventory struct {
	mu   sync.Mutex
	good map[string]fileStamp
}

func (i *Inventory) Reset() {
	i.mu.Lock()
	i.good = nil
	i.mu.Unlock()
}

func (i *Inventory) Inspect(root *os.Root, manifest Snapshot) NodeRelease {
	i.mu.Lock()
	defer i.mu.Unlock()
	checked := Snapshot{Version: manifest.Version, Digest: manifest.Digest, Files: map[string]string{}, MirrorScripts: []string{}}
	skipped := []string{}
	var versions map[string]string
	var bytes int64
	for name, expected := range manifest.Files {
		limit := NodeLimit(name)
		if limit == 0 {
			continue
		}
		path := manifest.Version + "/" + name
		f, err := regularFile(root, path, limit)
		if err != nil {
			skipped = append(skipped, name)
			continue
		}
		st, err := f.Stat()
		key := root.Name() + "/" + path + "/" + expected
		stamp, reusable := descriptorStamp(f)
		prev, hit := i.good[key]
		if err == nil && (limit <= MaxManifest || !reusable || !hit || prev != stamp) {
			var meta map[string]string
			meta, err = verifyNodeFile(f, name, expected)
			if err == nil && reusable {
				if after, ok := descriptorStamp(f); !ok || after != stamp {
					err = os.ErrInvalid
				}
			}
			if err == nil && meta != nil {
				versions = meta
			}
		}
		f.Close()
		if err != nil {
			delete(i.good, key)
			skipped = append(skipped, name)
			continue
		}
		if reusable && limit > MaxManifest {
			if i.good == nil || len(i.good) >= 2048 {
				i.good = make(map[string]fileStamp)
			}
			i.good[key] = stamp
		}
		bytes += st.Size()
		checked.Files[name] = expected
		if name == "install.sh" || name == "load-image.sh" {
			checked.MirrorScripts = append(checked.MirrorScripts, name)
		}
	}
	slices.Sort(checked.MirrorScripts)
	r := Describe(checked, versions)
	if manifest.Files["setup-bbr.sh"] != "" && checked.Files["setup-bbr.sh"] == "" {
		r.Native, r.Docker, r.Drivers = []string{}, []string{}, []string{}
	}
	for _, arch := range architectures {
		if slices.Contains(skipped, "hopaxis-tools-linux-"+arch+".tar.gz") {
			r.Native = slices.DeleteFunc(r.Native, func(name string) bool { return name == arch })
			r.Drivers = slices.DeleteFunc(r.Drivers, func(name string) bool { return name == arch })
		}
	}
	r.Missing = append(r.Missing, skipped...)
	if len(r.Native) == 0 && len(r.Docker) == 0 {
		for _, name := range []string{"install.sh", "hopaxis-node.service", "load-image.sh"} {
			if checked.Files[name] == "" {
				r.Missing = append(r.Missing, name)
			}
		}
	}
	slices.Sort(r.Missing)
	r.Missing = slices.Compact(r.Missing)
	r.Bytes = bytes
	return r
}
