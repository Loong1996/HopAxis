//go:build linux || darwin

package openwrt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	keepDays   = 7
	maxBytes   = 16 * 1024
	lineBudget = 32
)

// Never persist raw log output, even when a previously unseen driver error or
// controller response contains a credential. Re-validate on read as the Node
// account can write the directory but must not publish arbitrary strings as root.
var categories = []struct{ text, code string }{
	{"管理连接异常", "connection"},
	{"证书续期失败", "renewal"},
	{"用量采样失败", "meter"},
	{"最后一次采样失败", "meter"},
	{"插件任务处理失败", "plugin"},
	{"应用版本 ", "apply_failed"},
	{" 已生效，共 ", "applied"},
	{"控制器版本与本机分歧", "diverged"},
	{"本机状态接口暂不可用", "socket"},
}

func event(code string) bool {
	if slices.Contains(phases, code) {
		return true
	}
	switch code {
	case "starting", "stopped", "failed", "unknown":
		return true
	}
	for _, kind := range categories {
		if code == kind.code {
			return true
		}
	}
	return false
}

type recorder struct {
	device device
	now    func() time.Time
	mu     sync.Mutex
	last   map[string]time.Time
}

func (w *recorder) Write(p []byte) (int, error) {
	for _, kind := range categories {
		if bytes.Contains(p, []byte(kind.text)) {
			w.mu.Lock()
			now := w.now()
			if last := w.last[kind.code]; last.IsZero() || now.Before(last) || now.Sub(last) >= time.Minute {
				w.last[kind.code] = now
				w.device.appendEvent(now, kind.code)
			}
			w.mu.Unlock()
			break
		}
	}
	return len(p), nil
}

func (d device) observe(ctx context.Context, flags []string, id, pin string, now func() time.Time) error {
	w := &recorder{device: d, now: now, last: make(map[string]time.Time)}
	old := log.Writer()
	log.SetOutput(w)
	defer log.SetOutput(old)
	d.appendEvent(now(), "starting")
	// Collection must continue when no browser is connected.
	watch, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		var previous string
		var last time.Time
		for {
			select {
			case <-watch.Done():
				return
			case <-ticker.C:
				phase := d.phase(id, pin)
				t := now().UTC()
				if phase != previous || t.Before(last) || t.Sub(last) >= 30*time.Minute || t.Day() != last.Day() {
					if d.appendEvent(t, phase) == nil {
						previous, last = phase, t
					}
				}
			}
		}
	}()
	err := d.node.Start(ctx, flags)
	stop()
	<-done
	if err != nil && ctx.Err() == nil {
		d.appendEvent(now(), "failed")
		return denied
	}
	d.appendEvent(now(), "stopped")
	return nil
}

func validDate(day string) bool {
	t, err := time.Parse(time.DateOnly, day)
	return err == nil && t.Year() >= 2024 && t.Year() < 2100
}

// Root owns the parent. Constrain every operation on a leaf to a validated
// single component under a locked directory descriptor. No follow, device,
// FIFO, hard link, oversized file, or broad permissions are accepted.
func (d device) archive(fn func(int, []string) error) error {
	path := filepath.Join(d.base, "events")
	if !safe(path, os.ModeDir|0700, d.uid, d.gid) {
		return denied
	}
	dir, err := os.Open(path)
	if err != nil {
		return denied
	}
	defer dir.Close()
	fd := int(dir.Fd())
	if unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil {
		return denied
	}
	names, err := dir.Readdirnames(keepDays + 1)
	if (err != nil && err != io.EOF) || len(names) > keepDays {
		return denied
	}
	days := make([]string, 0, len(names))
	for _, name := range names {
		day, ok := strings.CutSuffix(name, ".log")
		if !ok || !validDate(day) || !safe(filepath.Join(path, name), 0600, d.uid, d.gid) {
			return denied
		}
		days = append(days, day)
	}
	slices.Sort(days)
	slices.Reverse(days)
	return fn(fd, days)
}

func (d device) openDay(fd int, day string, flags int) (*os.File, int, error) {
	if !validDate(day) {
		return nil, 0, denied
	}
	file, err := unix.Openat(fd, day+".log", flags|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, 0, denied
	}
	var st unix.Stat_t
	if unix.Fstat(file, &st) != nil || st.Mode != unix.S_IFREG|0600 || int(st.Uid) != d.uid ||
		int(st.Gid) != d.gid || st.Nlink != 1 || st.Size > maxBytes {
		unix.Close(file)
		return nil, 0, denied
	}
	return os.NewFile(uintptr(file), day+".log"), int(st.Size), nil
}

func (d device) appendEvent(now time.Time, code string) error {
	now = now.UTC()
	day := now.Format(time.DateOnly)
	line := now.Format(time.TimeOnly) + " " + code + "\n"
	if !event(code) || !validDate(day) || len(line) > lineBudget {
		return denied
	}
	return d.archive(func(fd int, days []string) error {
		if len(days) > 0 && day < days[0] {
			return denied
		} // RTC rollback
		cutoff := now.AddDate(0, 0, 1-keepDays).Format(time.DateOnly)
		for _, date := range days {
			if date < cutoff && unix.Unlinkat(fd, date+".log", 0) != nil {
				return denied
			}
		}
		f, size, err := d.openDay(fd, day, unix.O_WRONLY|unix.O_APPEND|unix.O_CREAT)
		if err != nil {
			return denied
		}
		defer f.Close()
		if size+lineBudget > maxBytes {
			return nil
		}
		_, err = f.WriteString(line)
		return err
	})
}

// Only a calendar date may select a log. The revision binds destructive
// confirmation to the snapshot actually displayed (including its date).
func (d device) logs(op string, in io.Reader, out io.Writer) error {
	var req struct{ Day, Confirm, Revision string }
	if op != "days" {
		if op == "clear" {
			raw, err := io.ReadAll(io.LimitReader(in, 513))
			if err != nil || len(raw) > 512 || json.Unmarshal(raw, &req) != nil {
				return denied
			}
		} else if json.NewDecoder(io.LimitReader(in, 1024)).Decode(&req) != nil {
			return denied
		}
		if !validDate(req.Day) {
			return denied
		}
	}
	return d.archive(func(fd int, days []string) error {
		if op == "days" {
			return json.NewEncoder(out).Encode(map[string]any{"days": days, "limit": maxBytes, "retention": keepDays})
		}
		if !slices.Contains(days, req.Day) {
			return denied
		}
		file, size, err := d.openDay(fd, req.Day, unix.O_RDONLY)
		if err != nil {
			return denied
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
		if err != nil || len(data) != size {
			return denied
		}
		hash := sha256.New()
		io.WriteString(hash, req.Day)
		hash.Write(data)
		revision := hex.EncodeToString(hash.Sum(nil))
		if op == "clear" {
			if req.Confirm != "清除 "+req.Day || req.Revision != revision {
				return denied
			}
			return unix.Unlinkat(fd, req.Day+".log", 0)
		}
		var text strings.Builder
		omitted := false
		for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			stamp, code, ok := strings.Cut(line, " ")
			t, err := time.Parse(time.TimeOnly, stamp)
			if !ok || !event(code) || err != nil || t.Format(time.TimeOnly) != stamp {
				omitted = true
				continue
			}
			text.WriteString(stamp + " " + code + "\n")
		}
		return json.NewEncoder(out).Encode(map[string]any{"day": req.Day, "revision": revision,
			"text": text.String(), "bytes": size, "full": size+lineBudget > maxBytes, "omitted": omitted})
	})
}
