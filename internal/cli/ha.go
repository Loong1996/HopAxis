package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Loong1996/HopAxis/v2/internal/control"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

var errWriterLost = errors.New("控制器写锁或主库连接已失效")

const haPeriod = 2 * time.Second
const haDeadline = 5 * time.Second

type haRecord struct {
	ID   string    `json:"member"`
	Role string    `json:"role"`
	At   time.Time `json:"checked_at"`
}
type haObserver struct {
	dir   string
	lock  *os.File
	state haRecord
}

func newObserver(o control.Options) (*haObserver, error) {
	if !o.HAEnabled() {
		return nil, nil
	}
	if err := o.ValidateHA(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(o.DataDir, "controller-ha.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("此目录已有自动接管实例")
	}
	h := &haObserver{dir: o.DataDir, lock: f, state: haRecord{ID: o.HAID}}
	h.record("checking")
	return h, nil
}

// This private diagnostic file never grants a lease. Only the pinned
// database session is authoritative. Do not advertise a dead process as live.
func (h *haObserver) record(role string) {
	if h == nil {
		return
	}
	if role == h.state.Role && time.Since(h.state.At) < 5*time.Second {
		return
	}
	if role != h.state.Role {
		log.Printf("自动接管 %s %s", h.state.ID, role)
	}
	h.state.Role, h.state.At = role, time.Now().UTC()
	f, err := os.CreateTemp(h.dir, ".ha-state-")
	if err == nil {
		defer os.Remove(f.Name())
		err = errors.Join(json.NewEncoder(f).Encode(h.state), f.Close())
		if err == nil {
			err = os.Rename(f.Name(), filepath.Join(h.dir, "controller-ha.json"))
		}
	}
	if err != nil {
		log.Print("写入自动接管状态失败，请检查控制器数据目录")
	}
}
func (h *haObserver) close() {
	if h != nil {
		h.record("stopped")
		h.lock.Close()
	}
}

func haStatus(fs *flag.FlagSet, args []string) error {
	dir := fs.String("data", env("DATA", "data/controller"), "本机控制器数据目录")
	if err := parse(fs, args); err != nil {
		return err
	}
	var r haRecord
	b, err := os.ReadFile(filepath.Join(*dir, "controller-ha.json"))
	if err != nil || json.Unmarshal(b, &r) != nil || r.ID == "" || r.At.IsZero() {
		return errors.New("未找到本机自动接管状态")
	}
	if age := time.Since(r.At); r.Role != "stopped" && (age < 0 || age > 15*time.Second) {
		r.Role = "stale"
	}
	b, err = json.Marshal(r)
	if err == nil {
		fmt.Println(string(b))
	}
	return err
}

func (h *haObserver) retry(ctx context.Context, err error) bool {
	if h == nil || ctx.Err() != nil {
		return false
	}
	var netErr net.Error
	switch {
	case errors.Is(err, persist.ErrWriterBusy):
		h.record("standby")
	case errors.Is(err, errWriterLost):
		h.record("fenced")
	case errors.Is(err, persist.ErrPrimaryUnavailable), errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		h.record("unavailable")
	default:
		return false
	}
	timer := time.NewTimer(haPeriod)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// Stop serving when the original session cannot be verified. A failover
// always constructs a fresh control.Server, including its cached sessions,
// in-flight tasks and background workers.
func checkHAWriter(ctx context.Context, ctl *control.Server) bool {
	probe, cancel := context.WithTimeout(ctx, haDeadline)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- ctl.CheckWriter(probe) }()
	select {
	case err := <-result:
		return err == nil
	case <-probe.Done():
		return false
	}
}
