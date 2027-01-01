package driver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/Loong1996/HopAxis/v2/internal/nodetools"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Slow probes and staging are serialized here, outside the listener lock.
// Manager.mu protects the committed inventory and the binary selection map.
type kernelManager struct {
	mu      sync.Mutex
	opt     Options
	root    string
	state   kernelIndex
	items   []spec.KernelStatus
	checked time.Time
	invalid bool
}

func (m *Manager) initKernels(opt Options) {
	k := &m.kernels
	k.opt = opt
	if opt.DataDir != "" {
		if dir, err := filepath.Abs(opt.DataDir); err == nil {
			k.root = filepath.Join(dir, "kernels")
			state, err := loadKernelIndex(k.root)
			if err != nil {
				k.invalid = true
			} else {
				k.state = state
			}
		}
	}
	m.binaries, k.items = k.scan(context.Background(), k.state)
	k.checked = time.Now().UTC()
}

func KernelVersion(name string) string {
	switch name {
	case "realm":
		return RealmVersion
	case "gost":
		return GOSTVersion
	}
	return ""
}

func kernelDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, (128<<20)+1))
	if err != nil || n == 0 || n > 128<<20 {
		return "", errors.New("invalid kernel length")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type probeBuffer struct{ b bytes.Buffer }

func (b *probeBuffer) Write(p []byte) (int, error) {
	// A local tool can be misconfigured or unexpectedly verbose.
	if left := 65536 - b.b.Len(); left > 0 {
		b.b.Write(p[:min(len(p), left)])
	}
	return len(p), nil
}

var kernelVersionPattern = regexp.MustCompile(`^[0-9]{1,5}([.][0-9]{1,5}){1,3}$`)

func readKernelVersion(ctx context.Context, path, flag string) (string, error) {
	call, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	program, args := nodetools.Command(path, []string{flag})
	cmd := exec.CommandContext(call, program, args...)
	sandbox(cmd)
	var b probeBuffer
	cmd.Stdout, cmd.Stderr = &b, &b
	err := cmd.Run()
	return b.b.String(), err
}

func probeBinary(ctx context.Context, name, path string, managed kernelEntry) spec.KernelStatus {
	return probeBinaryFeatures(ctx, name, path, managed, nil)
}
func probeBinaryFeatures(ctx context.Context, name, path string, managed kernelEntry, features map[string]string) spec.KernelStatus {
	row := spec.KernelStatus{Driver: name, Latest: KernelVersion(name), State: "missing", Reason: "missing_binary", Managed: managed.ID != ""}
	if path == "" {
		path, _ = exec.LookPath(name)
	}
	if !filepath.IsAbs(path) {
		return row
	}
	row.Path = path
	file, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return row
	case err != nil || !file.Mode().IsRegular() || file.Mode().Perm()&0111 == 0:
		row.State, row.Reason = "permission", "not_executable"
		return row
	}
	if row.Latest != "" {
		if row.Managed {
			// Do not follow a swapped link in the private package store.
			st, e := os.Lstat(path)
			if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 {
				row.State, row.Reason = "error", "integrity"
				return row
			}
		}
		row.Digest, err = kernelDigest(path)
		if err != nil || row.Managed && row.Digest != managed.Digest {
			row.Digest = ""
			row.State, row.Reason = "error", "integrity"
			return row
		}
	}
	flag := "-V"
	if name == "realm" {
		flag = "--version"
	}
	out, err := readKernelVersion(ctx, path, flag)
	if err != nil {
		row.State, row.Reason = "unavailable", "probe_failed"
		if errors.Is(err, os.ErrPermission) {
			row.State, row.Reason = "permission", "not_executable"
		}
		if errors.Is(err, os.ErrNotExist) {
			row.State, row.Reason = "dependency", "runtime_missing"
		}
		return row
	}
	row.State, row.Reason = "incompatible", "version"
	switch name {
	case "realm", "gost":
		fields := strings.Fields(out)
		if len(fields) < 2 || !strings.EqualFold(fields[0], name) || !kernelVersionPattern.MatchString(fields[1]) {
			return row
		}
		row.Version = fields[1]
		if row.Version != row.Latest {
			return row
		}
	case "nginx", "socat":
		prefix := "nginx version: nginx/"
		if name == "socat" {
			prefix = "socat version "
		}
		_, tail, ok := strings.Cut(out, prefix)
		fields := strings.Fields(tail)
		if !ok || len(fields) == 0 || !kernelVersionPattern.MatchString(fields[0]) {
			return row
		}
		row.Version = fields[0]
		if name == "socat" && !strings.HasPrefix(row.Version, "1.") {
			return row
		}
		if name == "socat" && !strings.Contains(out, "define WITH_TCP 1") || name == "nginx" &&
			(!strings.Contains(out, "--with-stream") || strings.Contains(out, "--with-stream=dynamic") && streamModule() == "") {
			row.State, row.Reason = "dependency", "module"
			return row
		}
		if name == "socat" && features != nil && strings.Contains(out, "define WITH_UDP 1") {
			features[spec.SocatUDPFeature] = row.Path
		}
	default:
		return row
	}
	row.State, row.Reason = "ready", ""
	return row
}

func natProbe(ctx context.Context, name string, enabled bool) spec.KernelStatus {
	binary := "nft"
	if name == "iptables" {
		binary = name
	}
	path, _ := exec.LookPath(binary)
	r := spec.KernelStatus{Driver: name, Path: path, State: "missing", Reason: "missing_binary"}
	if !filepath.IsAbs(path) {
		return r
	}
	if v, e := readKernelVersion(ctx, path, "--version"); e == nil {
		fields := strings.Fields(v)
		if len(fields) > 1 {
			ver := strings.TrimPrefix(fields[1], "v")
			if kernelVersionPattern.MatchString(ver) {
				r.Version = ver
			}
		}
	}
	if name == "iptables" {
		if _, e := exec.LookPath("iptables-restore"); e != nil {
			r.State, r.Reason = "dependency", "iptables_restore"
			return r
		}
	}
	if forwardingEnabled() != nil {
		r.State, r.Reason = "dependency", "forwarding"
		return r
	}
	raw, _ := os.ReadFile("/proc/self/status")
	_, tail, _ := strings.Cut(string(raw), "CapEff:")
	f := strings.Fields(tail)
	var mask uint64
	if len(f) > 0 {
		mask, _ = strconv.ParseUint(f[0], 16, 64)
	}
	switch {
	case mask&(1<<12) == 0:
		r.State, r.Reason = "permission", "net_admin"
	case !enabled:
		r.State, r.Reason = "permission", "local_flag"
	default:
		r.State, r.Reason = "ready", ""
	}
	return r
}

func (k *kernelManager) scan(ctx context.Context, state kernelIndex) (map[string]string, []spec.KernelStatus) {
	found := map[string]string{}
	items := make([]spec.KernelStatus, 0, len(spec.KernelNames()))
	fxp := os.Getenv("HOPAXIS_FXP")
	var fxpReady bool
	if runtime.GOOS == "linux" && fxp != "" {
		if f, e := openFXP(fxp); e == nil {
			f.Close()
			fxpReady = true
		}
	}
	for _, name := range spec.KernelNames() {
		row := spec.KernelStatus{Driver: name, Latest: KernelVersion(name), State: "ready"}
		switch {
		case name == "native" || name == "gost-relay":
		case name == "external":
			if !externalAvailable() {
				row.State, row.Reason = "permission", "external_profile"
			}
		case runtime.GOOS != "linux":
			row.State, row.Reason = "unsupported", "linux"
		case name == "nftables" || name == "iptables":
			row = natProbe(ctx, name, name == "nftables" && k.opt.EnableNFT || name == "iptables" && k.opt.EnableIPTables)
		case spec.FXPDriver(name):
			if filepath.IsAbs(fxp) {
				row.Path = fxp
			}
			if !fxpReady {
				row.State, row.Reason = "permission", "fxp_license"
			} else {
				found[name] = fxp
				row.Version = fxpVersionLabel()
			}
		default:
			path := map[string]string{"realm": k.opt.RealmPath, "gost": k.opt.GOSTPath,
				"nginx": os.Getenv("HOPAXIS_NGINX"), "socat": os.Getenv("HOPAXIS_SOCAT")}[name]
			if k.invalid && row.Latest != "" {
				row.State, row.Reason = "error", "index"
				break
			}
			managed := state.Current[name]
			if managed.ID != "" {
				path = filepath.Join(k.root, managed.ID, name)
				if info, e := os.Lstat(filepath.Dir(path)); e != nil || !info.IsDir() {
					row.State, row.Reason, row.Managed = "error", "integrity", true
					break
				}
			}
			row = probeBinaryFeatures(ctx, name, path, managed, found)
			if name == "nginx" && path == "" && row.State != "ready" {
				if standalone, _ := nodetools.Find(nodetools.Nginx); standalone != "" {
					row = probeBinaryFeatures(ctx, name, standalone, managed, found)
				}
			}
			row.Previous = state.Previous[name].Version
			if row.State == "ready" {
				found[name] = row.Path
			}
		}
		items = append(items, row)
	}
	return found, items
}

func (m *Manager) RefreshKernels(ctx context.Context) error {
	k := &m.kernels
	k.mu.Lock()
	defer k.mu.Unlock()
	binaries, items := k.scan(ctx, k.state)
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("driver closed")
	}
	m.binaries, k.items, k.checked = binaries, items, time.Now().UTC()
	return nil
}

func (m *Manager) KernelItems(version string) ([]spec.KernelStatus, time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.kernelItemsLocked(version), m.kernels.checked
}
func (m *Manager) kernelItemsLocked(version string) []spec.KernelStatus {
	items := slices.Clone(m.kernels.items)
	byName := make(map[string]*spec.KernelStatus, len(items))
	for i := range items {
		row := &items[i]
		if m.remote.link != nil && (row.Driver == "nftables" || row.Driver == "iptables") {
			if status, ok := m.remote.link.Status(row.Driver); ok {
				*row = status
			}
		}
		if row.Driver == "external" && len(m.nodeSettings.Transports) > 0 {
			if m.profilesAvailable() {
				row.State, row.Reason = "ready", ""
			} else {
				row.State, row.Reason = "permission", "external_profile"
			}
		}
		byName[row.Driver] = row
		if row.Driver == "native" || row.Driver == "gost-relay" {
			row.Version, row.Latest = version, version
		}
	}
	for id, c := range m.desired {
		row := byName[spec.ListenerKernel(c.Listener)]
		if row == nil {
			continue
		}
		row.Active++
		if w := m.running[id]; w == nil || w.health() != nil {
			row.State, row.Reason = "error", "worker_failed"
		}
	}
	return items
}
