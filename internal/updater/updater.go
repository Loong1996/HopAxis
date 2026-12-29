// Package updater supports opt-in supervised upgrades. A remote request
// specifies a semantic release only, never an executable URL or command.
package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/mod/semver"
)

var ErrRestart = errors.New("restarting under local supervisor")

const exitRestart = 85

type state struct {
	Current   string
	Previous  string
	Candidate string
	ID        string
	PriorID   string
	Error     string
}

func read(dir string) (state, error) {
	var s state
	b, e := os.ReadFile(filepath.Join(dir, "update.json"))
	if os.IsNotExist(e) {
		return s, nil
	}
	if e != nil {
		return s, e
	}
	e = json.Unmarshal(b, &s)
	for _, v := range []string{s.Current, s.Previous, s.Candidate} {
		if v != "" && v != "base" && !spec.ValidVersion(v) {
			return s, errors.New("invalid local release record")
		}
	}
	return s, e
}
func save(dir string, s state) error {
	data, e := json.Marshal(s)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".update-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(data)
	if e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), filepath.Join(dir, "update.json"))
}
func Outcome(dir, id string) (string, bool) {
	s, e := read(dir)
	return s.Error, e == nil && s.PriorID == id && id != ""
}

func Stage(ctx context.Context, dir, local, current string, task spec.Maintenance, proxy string) error {
	if runtime.GOOS != "linux" || !spec.ValidVersion(current) || !semver.IsValid(current) {
		return errors.New("仅 Linux 正式版支持自升级")
	}
	s, e := read(dir)
	if e != nil {
		return errors.New("升级记录无效")
	}
	if s.Candidate != "" {
		return errors.New("另一版本仍在验证")
	}
	if s.Current == "" {
		s.Current = "base"
	}
	switch task.Action {
	case "rollback":
		if s.Previous == "" {
			return errors.New("没有可用的旧版本")
		}
		s.Candidate = s.Previous
	case "upgrade":
		v := task.Version
		if !spec.ValidVersion(v) || !semver.IsValid(v) || semver.Compare(current, v) >= 0 {
			return errors.New("需要更高的 v2.x.y 版本")
		}
		asset := "hopaxis-linux-" + runtime.GOARCH
		if runtime.GOARCH == "arm" {
			asset += "v7"
		}
		if e := fetch(ctx, dir, local, v, asset, proxy); e != nil {
			return e
		}
		s.Candidate = v
	default:
		return errors.New("无效维护任务")
	}
	s.ID = task.ID
	if err := save(dir, s); err != nil {
		return errors.New("写入升级记录失败")
	}
	return nil
}

func Ready(dir string) error {
	if os.Getenv("HOPAXIS_MANAGED_CHILD") != "1" {
		return nil
	}
	s, e := read(dir)
	if e != nil || s.Candidate == "" {
		return e
	}
	s.Previous, s.Current, s.Candidate = s.Current, s.Candidate, ""
	s.Error, s.PriorID = "", s.ID
	return save(dir, s)
}
func Managed() bool { return os.Getenv("HOPAXIS_MANAGED_CHILD") == "1" }
func ExitCode() int { return exitRestart }
func Supervise(ctx context.Context, dir string, args []string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	own, err := os.Executable()
	if err != nil {
		return err
	}
	for ctx.Err() == nil {
		s, e := read(dir)
		if e != nil {
			return e
		}
		chosen := s.Current
		if s.Candidate != "" {
			chosen = s.Candidate
		}
		path := own
		if chosen != "" && chosen != "base" {
			path = filepath.Join(dir, "hopaxis-"+chosen)
		}
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = append(os.Environ(), "HOPAXIS_MANAGED_CHILD=1")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
		cmd.WaitDelay = 20 * time.Second
		err = cmd.Start()
		if err == nil {
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			if s.Candidate != "" {
				select {
				case err = <-done:
				case <-time.After(90 * time.Second):
					if record, e := read(dir); e == nil && record.Candidate != "" {
						_ = cmd.Process.Kill()
					}
					err = <-done
				}
			} else {
				err = <-done
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == exitRestart {
			continue
		}
		updated, e := read(dir)
		if e != nil {
			return e
		}
		if updated.Candidate != "" && updated.Candidate == s.Candidate {
			updated.Candidate = ""
			updated.Error = "新版未能在 90 秒内启动并回连，已撤回"
			updated.PriorID = updated.ID
			if e = save(dir, updated); e != nil {
				return e
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("node: %w", err)
		}
		return nil
	}
	return nil
}
