//go:build linux || darwin

// Package openwrt implements the fixed-path adapter between procd, LuCI and Node.
// Darwin builds exercise the filesystem protocol in private test directories.
package openwrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type Node struct {
	Start     func(context.Context, []string) error
	Heartbeat func(dir, id, pin string) string
}

type device struct {
	base            string
	admin, uid, gid int
	node            Node
}

const tokenName = "enrollment-token"

var denied = errors.New("请检查权限、节点身份、登记文件或日志日期")
var singleUse = regexp.MustCompile("^[a-zA-Z0-9]{20,128}$")
var phases = []string{"online", "enrolled", "pending", "rejected", "offline", "incompatible"}

func Command(ctx context.Context, args []string, in io.Reader, out io.Writer, node Node) error {
	if len(args) == 1 && args[0] == "--help" {
		_, err := fmt.Fprintln(out, "OpenWrt 24.10 专用。root 可用 enroll 从标准输入首次写入，days 列出归档，read 从标准输入接收日期 JSON。其他操作由 LuCI 与 procd 调用。")
		return err
	}
	account, err := user.Lookup("hopaxis")
	if err != nil {
		return denied
	}
	group, err := user.LookupGroup("hopaxis")
	if err != nil {
		return denied
	}
	uid, e1 := strconv.Atoi(account.Uid)
	gid, e2 := strconv.Atoi(group.Gid)
	if e1 != nil || e2 != nil || uid <= 0 || gid <= 0 {
		return denied
	}
	// Both credential ingestion and the Node may hold secrets in memory.
	if unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}) != nil {
		return denied
	}
	d := device{base: "/etc/hopaxis", uid: uid, gid: gid, node: node}
	return d.execute(ctx, args, in, out)
}

// Every parent under /etc is checked before any path below it is used. Only
// root may change the token or replace either of the two child directories.
func safe(path string, mode os.FileMode, uid, gid int) bool {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode() != mode {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == uid && int(st.Gid) == gid && (fi.IsDir() || st.Nlink == 1)
}

func (d device) execute(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || !safe(d.base, os.ModeDir|0750, d.admin, d.gid) {
		return denied
	}
	if args[0] == "run" {
		if len(args) != 4 || os.Geteuid() != d.uid || os.Getegid() != d.gid || !d.ready() {
			return denied
		}
		return d.run(ctx, args[1], args[2], args[3])
	}
	if os.Geteuid() != d.admin {
		return denied
	}
	if args[0] == "status" && len(args) == 5 {
		running, enabled := args[1] == "true", args[2] == "true"
		phase := "stopped"
		if running {
			phase = d.phase(args[3], args[4])
		}
		return json.NewEncoder(out).Encode(map[string]any{
			"running": running, "enabled": enabled, "phase": phase,
			"first": !running && d.empty(), "ready": d.ready(),
		})
	}
	if len(args) != 1 {
		return denied
	}
	switch args[0] {
	case "check":
		if d.ready() {
			return nil
		}
	case "enroll":
		return d.enroll(in)
	case "days", "read", "clear":
		return d.logs(args[0], in, out)
	}
	return denied
}

func (d device) data() string { return filepath.Join(d.base, "node") }

func (d device) phase(id, pin string) string {
	if safe(d.data(), os.ModeDir|0700, d.uid, d.gid) && id != "" && len(pin) == 64 {
		phase := d.node.Heartbeat(d.data(), id, pin)
		if slices.Contains(phases, phase) {
			return phase
		}
	}
	return "unknown"
}

func (d device) ready() bool {
	if !safe(d.data(), os.ModeDir|0700, d.uid, d.gid) {
		return false
	}
	path := filepath.Join(d.base, tokenName)
	token, err := os.Lstat(path)
	if !errors.Is(err, os.ErrNotExist) && (err != nil || !safe(path, 0640, d.admin, d.gid) ||
		token.Size() < 20 || token.Size() > 130) {
		return false
	}
	db, dbErr := os.Lstat(filepath.Join(d.data(), "node.db"))
	if errors.Is(dbErr, os.ErrNotExist) {
		return err == nil
	}
	if dbErr != nil || !db.Mode().IsRegular() || db.Mode().Perm()&0022 != 0 {
		return false
	}
	st := db.Sys().(*syscall.Stat_t)
	return int(st.Uid) == d.uid && st.Nlink == 1 && (db.Size() > 0 || err == nil)
}

func (d device) empty() bool {
	if !safe(d.data(), os.ModeDir|0700, d.uid, d.gid) {
		return false
	}
	if _, err := os.Lstat(filepath.Join(d.base, tokenName)); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	dir, err := os.Open(d.data())
	if err != nil {
		return false
	}
	defer dir.Close()
	_, err = dir.Readdirnames(1)
	return err == io.EOF
}

func (d device) enroll(in io.Reader) error {
	raw, err := io.ReadAll(io.LimitReader(in, 131))
	defer clear(raw)
	if err != nil || !d.empty() {
		return denied
	}
	token := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if !singleUse.MatchString(token) {
		return denied
	}
	tmp, err := os.CreateTemp(d.base, ".first-")
	if err != nil {
		return denied
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err = tmp.WriteString(token + "\n"); err != nil || tmp.Chown(-1, d.gid) != nil ||
		tmp.Chmod(0640) != nil || tmp.Sync() != nil || tmp.Close() != nil {
		return denied
	}
	// link publishes a complete file atomically, never replacing a concurrent
	// writer, pre-existing credential or dangling symlink.
	if !d.empty() || os.Link(tmp.Name(), filepath.Join(d.base, tokenName)) != nil {
		return denied
	}
	return nil
}

func (d device) run(ctx context.Context, controller, id, pin string) error {
	flags := []string{"--data", d.data(), "--controller", controller, "--id", id,
		"--fingerprint", pin, "--token-file", filepath.Join(d.base, tokenName)}
	return d.observe(ctx, flags, id, pin, time.Now)
}
