package wgtunnel

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"github.com/Loong1996/HopAxis/v2/internal/nodetools"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
	"golang.org/x/sys/unix"
	"golang.zx2c4.com/wireguard/conn"
)

const fxwgRelease = "hopaxis-forwardxwg/1 379e6280278dbf686fe39f28cacbdb06767b091e"

var errAdapter = errors.New("独立适配程序未授权、版本不匹配或启动失败")

// Linux only. Verify the open inode and execute it through the inherited file
// descriptor. Do not pass the service environment, private keys or databases.
func pinned(path, pin string) (*os.File, error) {
	if len(pin) != 64 || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errAdapter
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errAdapter
	}
	f := os.NewFile(uintptr(fd), "verified")
	info, e := f.Stat()
	if e == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 && info.Mode().Perm()&0022 == 0 && info.Size() <= 64<<20 {
		h := sha256.New()
		if n, e := io.Copy(h, io.LimitReader(f, 64<<20+1)); e == nil && n == info.Size() && hex.EncodeToString(h.Sum(nil)) == pin {
			return f, nil
		}
	}
	f.Close()
	return nil, errAdapter
}
func safeProgram(c *exec.Cmd) {
	c.Dir = "/"
	c.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "GOMAXPROCS=2", "LANG=C"}
	c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	c.WaitDelay = time.Second
}
func programVersion(f *os.File) string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, "/proc/self/fd/3", "--version")
	safeProgram(c)
	c.ExtraFiles = []*os.File{f}
	r, e := c.StdoutPipe()
	if e != nil {
		return ""
	}
	if e = c.Start(); e != nil {
		return ""
	}
	b, e := io.ReadAll(io.LimitReader(r, 513))
	if e != nil || len(b) > 512 {
		cancel()
	}
	if c.Wait() != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
func inspectFXWG() (*os.File, string) {
	if !nodegrant.Enabled(nodegrant.ForwardxWG) {
		return nil, "disabled"
	}
	path, custom := os.LookupEnv("HOPAXIS_FORWARDXWG")
	pin := os.Getenv("HOPAXIS_FORWARDXWG_SHA256")
	if !custom && pin == "" {
		path, pin = nodetools.Find(nodetools.ForwardxWG)
	}
	f, e := pinned(path, pin)
	if e != nil {
		return nil, "binary"
	}
	if programVersion(f) != fxwgRelease {
		f.Close()
		return nil, "version"
	}
	return f, "ready"
}
func verifiedFXWG() (*os.File, error) {
	f, _ := inspectFXWG()
	if f == nil {
		return nil, errAdapter
	}
	return f, nil
}
func FXWGStatus() string {
	f, status := inspectFXWG()
	if f != nil {
		f.Close()
	}
	return status
}
func FXWGAvailable() bool { return FXWGStatus() == "ready" }

// This bridge speaks only an internal, length-bounded local datagram format.
// The separately installed upstream Bind owns the actual UDP sockets.
type helperBind struct {
	headers [4]uint32
	ep      conn.Bind
	mu      sync.Mutex
	local   atomic.Pointer[net.UnixConn]
	done    chan struct{}
	cmd     *exec.Cmd
}

func (*helperBind) BatchSize() int { return 1 }
func (*helperBind) SetMark(v uint32) error {
	if v != 0 {
		return errAdapter
	}
	return nil
}
func (h *helperBind) ParseEndpoint(s string) (conn.Endpoint, error) { return h.ep.ParseEndpoint(s) }
func (h *helperBind) Alive() bool                                   { return h.local.Load() != nil }
func unixPair() (*net.UnixConn, *os.File, error) {
	files, e := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if e != nil {
		return nil, nil, e
	}
	a, b := os.NewFile(uintptr(files[0]), "node"), os.NewFile(uintptr(files[1]), "network")
	c, e := net.FileConn(a)
	a.Close()
	if e != nil {
		b.Close()
		return nil, nil, e
	}
	return c.(*net.UnixConn), b, nil
}
func (h *helperBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cmd != nil {
		return nil, 0, conn.ErrBindAlreadyOpen
	}
	f, e := verifiedFXWG()
	if e != nil {
		return nil, 0, e
	}
	defer f.Close()
	local, remote, e := unixPair()
	if e != nil {
		return nil, 0, errAdapter
	}
	defer remote.Close()
	c := exec.Command("/proc/self/fd/4")
	safeProgram(c)
	c.ExtraFiles = []*os.File{remote, f}
	if c.Start() != nil {
		local.Close()
		return nil, 0, errAdapter
	}
	_ = remote.Close()
	var message [20]byte
	binary.BigEndian.PutUint16(message[:], 1)
	binary.BigEndian.PutUint16(message[2:], port)
	for i, v := range h.headers {
		binary.BigEndian.PutUint32(message[4+4*i:], v)
	}
	_ = local.SetDeadline(time.Now().Add(3 * time.Second))
	_, e = local.Write(message[:])
	var ack [5]byte
	n, read := local.Read(ack[:])
	actual := binary.BigEndian.Uint16(ack[2:])
	if e != nil || read != nil || n != 4 || binary.BigEndian.Uint16(ack[:]) != 1 || actual == 0 || port != 0 && actual != port {
		local.Close()
		_ = c.Process.Kill()
		_ = c.Wait()
		return nil, 0, errAdapter
	}
	_ = local.SetDeadline(time.Time{})
	h.local.Store(local)
	h.cmd = c
	done := make(chan struct{})
	h.done = done
	go func() {
		_ = c.Wait()
		h.local.CompareAndSwap(local, nil)
		_ = local.Close()
		close(done)
	}()
	buf := make([]byte, 65536+128)
	readLocal := func(b [][]byte, sizes []int, peers []conn.Endpoint) (int, error) {
		for {
			n, err := local.Read(buf)
			if err != nil || n == 0 {
				return 0, net.ErrClosed
			}
			k := 1 + int(buf[0])
			if k < 2 || k > 97 || k >= n || n-k > len(b[0]) {
				continue
			}
			ep, e := h.ParseEndpoint(string(buf[1:k]))
			if e != nil {
				continue
			}
			peers[0] = ep
			sizes[0] = copy(b[0], buf[k:n])
			return 1, nil
		}
	}
	return []conn.ReceiveFunc{readLocal}, actual, nil
}
func (h *helperBind) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c := h.local.Swap(nil); c != nil {
		_ = c.Close()
	}
	if h.cmd != nil {
		_ = h.cmd.Process.Kill()
		<-h.done
		h.cmd = nil
	}
	return nil
}
func (h *helperBind) Send(data [][]byte, ep conn.Endpoint) error {
	local := h.local.Load()
	if local == nil {
		return net.ErrClosed
	}
	addr := ep.DstToString()
	if _, e := netip.ParseAddrPort(addr); e != nil || len(addr) > 96 {
		return errAdapter
	}
	for _, p := range data {
		if len(p) == 0 || len(p) > 65535 {
			return errAdapter
		}
		msg := make([]byte, 1+len(addr)+len(p))
		msg[0] = byte(len(addr))
		copy(msg[1:], addr)
		copy(msg[1+len(addr):], p)
		if _, e := local.Write(msg); e != nil {
			return e
		}
	}
	return nil
}
func newFXWGBind(headers [4]uint32) (conn.Bind, error) {
	return &helperBind{headers: headers, ep: conn.NewDefaultBind()}, nil
}
