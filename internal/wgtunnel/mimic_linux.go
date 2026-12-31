package wgtunnel

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
	"golang.zx2c4.com/wireguard/conn"
)

// Pins refer to the uncompressed executables from the upstream 0.7.1-1
// Bookworm releases. Neither a tool nor a kernel module is installed here.
var mimicRelease = map[string]string{
	"amd64": "8ddd124ec059888910fc0cf1c7566fb659f6e98fc708961f30de46a92ab688d1",
	"arm64": "d62d3dbe1cc62394af4ed2abfee1642b0cae2a94ff130b609fab94259fec535d",
}

type mimicPermit struct {
	device  string
	local   netip.AddrPort
	network string
}

var mimicDevName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,14}$`)

func mimicFile() (*os.File, error) {
	if !nodegrant.Enabled(nodegrant.Mimic) {
		return nil, errAdapter
	}
	f, e := pinned(os.Getenv("HOPAXIS_MIMIC"), mimicRelease[runtime.GOARCH])
	if e != nil {
		return nil, e
	}
	if programVersion(f) != "0.7.1" {
		f.Close()
		return nil, errAdapter
	}
	return f, nil
}

func loadMimicPermit() (mimicPermit, error) {
	var p mimicPermit
	p.device = os.Getenv("HOPAXIS_MIMIC_INTERFACE")
	p.network = os.Getenv("HOPAXIS_MIMIC_NETWORK")
	local, e := netip.ParseAddrPort(os.Getenv("HOPAXIS_MIMIC_LOCAL"))
	if e != nil || local.Port() < 1024 || !local.Addr().IsGlobalUnicast() || local.Addr().Is4In6() || local.Addr().Zone() != "" || !mimicDevName.MatchString(p.device) || p.network == "" || len(p.network) > 63 {
		return p, errors.New("approval")
	}
	dev, e := net.InterfaceByName(p.device)
	if e != nil || dev.Flags&net.FlagLoopback != 0 || dev.Flags&net.FlagUp == 0 {
		return p, errors.New("interface")
	}
	addrs, e := dev.Addrs()
	if e != nil || !slices.ContainsFunc(addrs, func(addr net.Addr) bool {
		prefix, e := netip.ParsePrefix(addr.String())
		return e == nil && prefix.Addr() == local.Addr()
	}) {
		return p, errors.New("interface")
	}
	p.local = local
	return p, nil
}
func mimicCommand(ctx context.Context, f *os.File, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3", args...)
	cmd.ExtraFiles = []*os.File{f}
	safeProgram(cmd)
	return cmd
}
func (p mimicPermit) args(check bool) []string {
	// Only the single private local tuple approved by this operator. Never
	// accept a wildcard, an administrator-supplied flag or another interface.
	args := []string{"run", "--quiet", "--filter=local=" + p.local.String()}
	if check {
		args = append(args, "--check")
	}
	return append(args, p.device)
}
func mimicPreflight() (*os.File, mimicPermit, string) {
	if !nodegrant.Enabled(nodegrant.Mimic) {
		return nil, mimicPermit{}, "disabled"
	}
	f, e := mimicFile()
	if e != nil {
		return nil, mimicPermit{}, "binary"
	}
	fail := func(s string) (*os.File, mimicPermit, string) { f.Close(); return nil, mimicPermit{}, s }
	if info, e := os.Stat("/sys/module/mimic"); e != nil || !info.IsDir() {
		return fail("module")
	}
	p, e := loadMimicPermit()
	if e != nil {
		return fail(e.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if mimicCommand(ctx, f, p.args(true)...).Run() != nil {
		return fail("permission")
	}
	return f, p, "ready"
}
func MimicStatus() string {
	f, _, reason := mimicPreflight()
	if f != nil {
		f.Close()
	}
	return reason
}

type mimicBind struct {
	conn.Bind
	port    uint16
	profile string
	mu      sync.Mutex
	exited  chan struct{}
	active  atomic.Bool
	process *exec.Cmd
}

func (b *mimicBind) Alive() bool { return b.active.Load() }
func newMimicBind(p Profile) (conn.Bind, error) {
	if p.ListenPort < 1024 || p.MTU != 1280 || p.Name == "" {
		return nil, errAdapter
	}
	return &mimicBind{Bind: conn.NewDefaultBind(), port: p.ListenPort, profile: p.Name}, nil
}
func (b *mimicBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.process != nil || b.port != port {
		return nil, 0, errAdapter
	}
	f, permit, status := mimicPreflight()
	if f != nil {
		defer f.Close()
	}
	if status != "ready" || permit.network != b.profile || permit.local.Port() != port {
		return nil, 0, errAdapter
	}
	r, got, e := b.Bind.Open(port)
	if e != nil {
		return nil, 0, e
	}
	cmd := mimicCommand(context.Background(), f, permit.args(false)...)
	if e = cmd.Start(); e != nil {
		b.Bind.Close()
		return nil, 0, errAdapter
	}
	b.process = cmd
	done := make(chan struct{})
	b.exited = done
	// The process must own the interface before any frames are admitted.
	go func() { _ = cmd.Wait(); b.active.Store(false); b.Bind.Close(); close(done) }()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	poll := time.NewTicker(100 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			b.stopLocked()
			return nil, 0, errAdapter
		case <-done:
			b.process = nil
			return nil, 0, errAdapter
		case <-poll.C:
			status, e := mimicCommand(ctx, f, "show", "--process", permit.device).Output()
			if e != nil || len(status) > 4096 {
				continue
			}
			list := strings.FieldsFunc(string(status), func(r rune) bool { return r < '0' || r > '9' })
			if !slices.Contains(list, strconv.Itoa(cmd.Process.Pid)) {
				continue
			}
			b.active.Store(true)
			select {
			case <-done:
				b.active.Store(false)
				b.process = nil
				return nil, 0, errAdapter
			default:
			}
			return r, got, nil
		}
	}
}
func (b *mimicBind) Send(p [][]byte, ep conn.Endpoint) error {
	if !b.active.Load() {
		return net.ErrClosed
	}
	return b.Bind.Send(p, ep)
}
func (b *mimicBind) stopLocked() {
	b.active.Store(false)
	if b.process == nil {
		return
	}
	_ = b.process.Process.Signal(syscall.SIGTERM)
	select {
	case <-b.exited:
	case <-time.After(3 * time.Second):
		_ = b.process.Process.Kill()
		<-b.exited
	}
	b.process = nil
}
func (b *mimicBind) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopLocked()
	return b.Bind.Close()
}
