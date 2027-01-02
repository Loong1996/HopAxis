package node

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
)

const statusSocket = ".hopaxis-node.sock"

var errRejected = errors.New("enroll 返回 HTTP 403")
var errWaitingToken = errors.New("等待本机输入一次性登记凭据")
var localToken = regexp.MustCompile(`^(join_)?[a-zA-Z0-9]{20,128}$`)

// LocalCheck is accepted only over the service's private Unix socket.
// The retry secret is never passed as an argument to a child process.
type LocalCheck struct {
	Rebind                   string `json:",omitempty"`
	ID, Fingerprint, Version string
	Since                    int64
	Drivers                  bool
	Retry                    string
	Claim                    bool
	Diagnose                 bool `json:",omitempty"`
}
type localStatus struct {
	rebind                               chan rebindJob
	path                                 string
	bound                                os.FileInfo
	listener                             *net.UnixListener
	done                                 chan struct{}
	signal                               chan struct{}
	id, pin, version                     string
	discovery                            bool
	mu                                   sync.Mutex
	enrolled, rejected, healthy, drivers bool
	last                                 time.Time
	secret                               string
	attempt                              uint64
	diagnostic                           string
}

// Unix socket addresses have a much shorter byte limit than ordinary
// filesystem paths. Keep the endpoint in the locked, private data directory
// even for a long --data path. Never chdir the process or put a credential
// socket under a shared temp directory. The alias lives only for bind/dial.
func localAddress(path string) (string, func(), error) {
	if len(path) < 104 {
		return path, func() {}, nil
	}
	parent, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return "", nil, err
	}
	if runtime.GOOS == "linux" {
		dir, err := os.Open(parent)
		if err != nil {
			return "", nil, err
		}
		ref := "/proc/self/fd/" + strconv.FormatUint(uint64(dir.Fd()), 10)
		if info, e := os.Stat(ref); e == nil && info.IsDir() {
			return filepath.Join(ref, statusSocket), func() { dir.Close() }, nil
		}
		dir.Close()
	}
	// macOS has no /proc/self/fd. A fresh 0700 directory holds only a
	// short link to the service directory, never a token or socket file.
	tmp, err := os.MkdirTemp("/tmp", ".hopaxis-socket-")
	if err != nil {
		return "", nil, err
	}
	ref := filepath.Join(tmp, "d")
	if err = os.Symlink(parent, ref); err != nil {
		os.Remove(tmp)
		return "", nil, err
	}
	return filepath.Join(ref, statusSocket), func() { os.Remove(ref); os.Remove(tmp) }, nil
}

func listenLocal(o Options, enrolled bool) (*localStatus, error) {
	path := filepath.Join(o.Driver.DataDir, statusSocket)
	// The caller already holds the exclusive Node database lock. A killed
	// service can leave a socket behind. Never remove any other kind of file.
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("本机状态接口被占用")
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	address, release, err := localAddress(path)
	if err != nil {
		return nil, err
	}
	defer release()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: address, Net: "unix"})
	if err != nil {
		return nil, err
	}
	bound, err := os.Lstat(path)
	if err != nil || bound.Mode()&os.ModeSocket == 0 {
		ln.SetUnlinkOnClose(false)
		ln.Close()
		return nil, errors.New("无法核对本机状态接口")
	}
	if err = os.Chmod(path, 0600); err != nil {
		ln.Close()
		return nil, err
	}
	ln.SetUnlinkOnClose(false)
	s := &localStatus{rebind: make(chan rebindJob, 1), path: path, bound: bound, listener: ln, id: o.ID, pin: strings.ToLower(o.Fingerprint), version: o.Version, discovery: o.Announce != "", enrolled: enrolled, done: make(chan struct{}), signal: make(chan struct{}, 1)}
	go s.serve()
	return s, nil
}
func (s *localStatus) close() {
	s.listener.Close()
	if fi, err := os.Lstat(s.path); err == nil && fi.Mode()&os.ModeSocket != 0 && os.SameFile(s.bound, fi) {
		os.Remove(s.path)
	}
	<-s.done
	s.mu.Lock()
	s.secret = ""
	s.mu.Unlock()
}
func (s *localStatus) serve() {
	defer close(s.done)
	for {
		c, e := s.listener.AcceptUnix()
		if e != nil {
			return
		}
		c.SetDeadline(time.Now().Add(2 * time.Second))
		var req LocalCheck
		d := json.NewDecoder(io.LimitReader(c, nodechannel.MaxLease+2048))
		d.DisallowUnknownFields()
		if d.Decode(&req) == nil {
			if req.Rebind != "" {
				c.SetDeadline(time.Now().Add(28 * time.Second))
				_ = json.NewEncoder(c).Encode(s.submitRebind(req))
			} else {
				_ = json.NewEncoder(c).Encode(s.check(req, time.Now()))
			}
		}
		c.Close()
	}
}
func (s *localStatus) check(r LocalCheck, now time.Time) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.ID != s.id || s.pin == "" || subtle.ConstantTimeCompare([]byte(strings.ToLower(r.Fingerprint)), []byte(s.pin)) != 1 || (r.Version != "" && r.Version != s.version) {
		return "incompatible"
	}
	if r.Retry != "" {
		if r.Claim {
			lease, e := nodechannel.DecodeLease(r.Retry)
			if s.enrolled && (!lease.Recovery || lease.ExpectedKey == "" || !s.last.IsZero()) || s.discovery || e != nil || lease.ID != s.id || lease.Version != s.version || subtle.ConstantTimeCompare([]byte(s.pin), []byte(lease.Fingerprint)) != 1 {
				return "incompatible"
			}
		} else if s.enrolled || !localToken.MatchString(r.Retry) || s.discovery != strings.HasPrefix(r.Retry, "join_") {
			return "incompatible"
		}
		s.attempt++
		s.secret = r.Retry
		s.rejected, s.diagnostic = false, ""
		select {
		case s.signal <- struct{}{}:
		default:
		}
		return "pending"
	}
	switch {
	case r.Diagnose && s.diagnostic != "":
		return s.diagnostic
	case s.rejected && s.last.IsZero():
		return "rejected"
	case !s.enrolled:
		return "pending"
	case s.last.IsZero() || s.last.Unix() < r.Since:
		return "enrolled"
	case now.Before(s.last) || now.Sub(s.last) > 20*time.Second:
		return "offline"
	case r.Diagnose && r.Drivers && !s.drivers:
		return "drivers"
	case !s.healthy || r.Drivers && !s.drivers:
		return "incompatible"
	default:
		return "online"
	}
}
func (s *localStatus) credential() (string, uint64) {
	if s == nil {
		return "", 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.secret, s.attempt
}
func (s *localStatus) diagnose(attempt uint64, reason string) {
	if s == nil || reason == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempt == attempt && s.last.IsZero() || attempt == 0 && s.enrolled {
		s.diagnostic = reason
	}
}
func (s *localStatus) reject(attempt uint64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempt == attempt && s.last.IsZero() {
		s.rejected = true
		s.secret = ""
	}
}
func (s *localStatus) registered() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.enrolled, s.secret, s.rejected, s.diagnostic = true, "", false, ""
}
func (s *localStatus) heartbeat(capabilities []string, healthy bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.diagnostic, s.secret, s.rejected = "", "", false
	s.last = time.Now()
	s.healthy = healthy && slices.Contains(capabilities, "native")
	s.drivers = slices.Contains(capabilities, "realm") && slices.Contains(capabilities, "gost")
}
func (s *localStatus) wakeup() <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.signal
}

func CheckLocal(dir string, r LocalCheck) (string, error) {
	path := filepath.Join(dir, statusSocket)
	fi, e := os.Lstat(path)
	if e != nil || fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0600 {
		return "offline", errors.New("没有找到运行中的 Node 本机状态接口")
	}
	address, release, err := localAddress(path)
	if err != nil {
		return "offline", errors.New("本机状态接口路径不可用")
	}
	c, e := net.DialTimeout("unix", address, 2*time.Second)
	release()
	if e != nil {
		return "offline", errors.New("本机 Node 暂不可达")
	}
	defer c.Close()
	after, e := os.Lstat(path)
	if e != nil || !os.SameFile(fi, after) || after.Mode().Perm() != 0600 {
		return "offline", errors.New("本机状态接口已变更，请重试")
	}
	if r.Rebind != "" {
		c.SetDeadline(time.Now().Add(29 * time.Second))
	} else {
		c.SetDeadline(time.Now().Add(3 * time.Second))
	}
	if json.NewEncoder(c).Encode(&r) != nil {
		return "offline", errors.New("本机状态查询失败")
	}
	var result string
	if json.NewDecoder(io.LimitReader(c, 128)).Decode(&result) != nil {
		return "offline", errors.New("本机状态返回异常")
	}
	if r.Rebind != "" {
		if result == "online" {
			return result, nil
		}
		return result, errors.New("重新接入未确认，请核对目标面板和一次性令牌，本机保留原有转发")
	}
	if r.Retry != "" && result == "pending" || r.Retry == "" && result == "online" {
		return result, nil
	}
	switch result {
	case "outer-tls", "ws-403", "ws-404", "ws-502", "ws-upgrade", "inner-pin", "inner-validity", "version", "drivers", "node-cert":
		if r.Diagnose {
			return result, errors.New("管理连接或安装状态校验失败")
		}
	case "enrolled", "pending", "rejected", "offline", "incompatible":
		return result, errors.New("未确认匹配的认证心跳、节点身份或所需驱动")
	}
	return "offline", errors.New("本机状态无效")
}
