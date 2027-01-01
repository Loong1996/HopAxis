// Package updatecenter coordinates the running application and its local
// supervisor. A bridge contains no secrets. In particular it does not give
// containers a Docker socket or write access to the host's release cache.
package updatecenter

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/mod/semver"
)

const (
	Native     = "native"
	Docker     = "docker"
	Controller = "controller"
	Node       = "node"

	Idle     = "idle"
	Download = "downloading"
	Prepare  = "preparing"
	Switch   = "switching"
	Recover  = "recovering"
	Blocked  = "blocked"

	requestFile = "request.json"
	stateFile   = "status.json"
	proofFile   = "proof.json"
)

var idFormat = regexp.MustCompile("^[a-zA-Z0-9_-]{8,80}$")
var ErrUnavailable = errors.New("本机更新服务未连接，请检查启动选项与服务状态")
var ErrBusy = errors.New("本机已有版本切换任务，请查看更新进度")
var ErrStale = errors.New("版本或更新服务已变更，请刷新后重试")

type Request struct {
	PortPlan
	SyncHost   bool      `json:"sync_host,omitempty"`
	ID         string    `json:"id"`
	Role       string    `json:"role"`
	Action     string    `json:"action"`
	From       string    `json:"from"`
	Target     string    `json:"target"`
	Generation string    `json:"generation"`
	Created    time.Time `json:"created"`
}

// These fields are consumed only while downloading. Do not store them in
// Status.Task or the journal: a rollback can restart a strict older reader.
// Binding restrictions to the request avoids a separate policy file that
// could be replaced, missed or left over from another generation.
type deliveryRequest struct {
	Request
	NoOrigin bool `json:"no_origin,omitempty"`
	Panel    bool `json:"panel,omitempty"`
}
type Record struct {
	ID       string    `json:"id"`
	Action   string    `json:"action"`
	From     string    `json:"from"`
	Target   string    `json:"target"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished"`
	Status   string    `json:"status"`
	Detail   string    `json:"detail"`
	Backup   string    `json:"backup,omitempty"`
}
type Status struct {
	Role       string    `json:"role"`
	Mode       string    `json:"mode"`
	Source     string    `json:"source"`
	Version    string    `json:"version"`
	Previous   string    `json:"previous,omitempty"`
	Phase      string    `json:"phase"`
	Error      string    `json:"error,omitempty"`
	Task       *Request  `json:"task,omitempty"`
	History    []Record  `json:"history,omitempty"`
	Generation string    `json:"generation"`
	Challenge  string    `json:"challenge,omitempty"`
	Updated    time.Time `json:"updated"`
}
type proof struct {
	ID, Challenge, Role, Version, Phase, Backup, Error string
}

func ValidVersion(v string) bool {
	return spec.ValidVersion(v) && semver.IsValid(v) && semver.Canonical(v) == v
}
func (s Status) Fresh(now time.Time) bool {
	elapsed := now.Sub(s.Updated)
	return elapsed >= -5*time.Second && elapsed < 25*time.Second
}
func (r Request) validate(s Status, now time.Time) error {
	if !idFormat.MatchString(r.ID) || !idFormat.MatchString(s.Generation) || r.Generation != s.Generation || r.Role != s.Role || r.From != s.Version || !ValidVersion(r.From) || !ValidVersion(r.Target) ||
		now.Sub(r.Created) > time.Minute || r.Created.After(now.Add(5*time.Second)) {
		return ErrStale
	}
	if r.SyncHost && (r.Action != "upgrade" || s.Role != Controller || s.Mode != Docker) {
		return ErrStale
	}
	if r.Action != PublishPorts && r.PortPlan != (PortPlan{}) {
		return ErrStale
	}
	switch r.Action {
	case PublishPorts:
		if s.Mode != Docker || s.Role != Controller || r.From != r.Target || !r.Valid(0) {
			return ErrStale
		}
	case "upgrade":
		if semver.Compare(r.Target, r.From) <= 0 {
			return errors.New("只能升级到更高的 v2.x.y 正式版")
		}
	case "downgrade":
		if !Newer(r.From, r.Target) || !HistoryTarget(r.Target) {
			return errors.New("仅可选择支持更新回执的较早正式版本")
		}
	case "rollback":
		if r.Target == r.From || r.Target != s.Previous {
			return errors.New("没有匹配的上一版程序")
		}
	default:
		return errors.New("不支持该更新操作")
	}
	return nil
}

// All files have fixed names, and writes replace rather than follow links.
// OpenRoot constrains even a racing rename by a container to the bridge.
func writeJSON(dir, name string, value any, mode os.FileMode) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	part := ".pending-" + rand.Text()
	f, err := root.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer root.Remove(part)
	if _, err = f.Write(raw); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = root.Rename(part, name); err != nil {
		return err
	}
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
func readJSON(dir, name string, value any) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	const max = 64 << 10
	if !info.Mode().IsRegular() || info.Size() > max {
		return errors.New("更新记录文件无效")
	}
	f, err := openRecord(root, name)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(info, st) {
		return errors.New("更新记录已被替换")
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || len(data) > max {
		return errors.New("更新记录超过上限")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(value) != nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("更新记录不完整")
	}
	return nil
}

func Read(dir, role string) (Status, error) {
	if !filepath.IsAbs(dir) {
		return Status{}, ErrUnavailable
	}
	// A heartbeat can rotate the regular file between Lstat and Open.
	// Repeat the complete validation once with a fresh value, never
	// accepting a partial read, mismatched inode or link.
	for attempt := 0; attempt < 2; attempt++ {
		var s Status
		if readJSON(dir, stateFile, &s) != nil {
			continue
		}
		if s.Role != role || !(s.Mode == Docker || s.Mode == Native) || !idFormat.MatchString(s.Generation) {
			break
		}
		return s, nil
	}
	return Status{}, ErrUnavailable
}
func (s Status) Find(id string) (Record, bool) {
	for _, r := range s.History {
		if r.ID == id {
			return r, true
		}
	}
	return Record{}, false
}
func Submit(dir, role, version, action, target, id, generation string) error {
	return submit(dir, role, version, action, target, id, generation, false, false, PortPlan{}, false)
}

func SubmitHostUpgrade(dir, version, target, id, generation string) error {
	return submit(dir, Controller, version, "upgrade", target, id, generation, false, false, PortPlan{}, true)
}
func SubmitNode(dir, version, action, target, id, generation string, noOrigin, panel bool) error {
	return submit(dir, Node, version, action, target, id, generation, noOrigin, panel, PortPlan{}, false)
}

func submit(dir, role, version, action, target, id, generation string, noOrigin, panel bool, ports PortPlan, syncHost bool) error {
	s, e := Read(dir, role)
	now := time.Now().UTC()
	if e != nil || !s.Fresh(now) {
		return ErrUnavailable
	}
	if s.Phase != Idle || s.Task != nil {
		return ErrBusy
	}
	if action == "rollback" && target == "" {
		target = s.Previous
	}
	if generation == "" {
		generation = s.Generation
	}
	if action == PublishPorts {
		state, err := ReadPorts(dir, s)
		if err != nil || !ports.Valid(state.Panel) || ports == state.PortPlan {
			return ErrStale
		}
	}
	if syncHost {
		state, err := ReadPorts(dir, s)
		if err != nil || !state.SyncHost {
			return ErrUnavailable
		}
	}
	req := Request{SyncHost: syncHost, PortPlan: ports, ID: id, Role: role, Action: action, From: version, Target: target, Created: now, Generation: generation}
	if err := req.validate(s, now); err != nil {
		return err
	}
	if _, ok := s.Find(id); ok {
		return ErrStale
	}
	if (noOrigin || panel) && !DeliveryEnabled(dir, s) {
		return ErrStale
	}
	var other deliveryRequest
	if err := readJSON(dir, requestFile, &other); err == nil && other.validate(s, now) == nil {
		if other.ID == id && other.PortPlan == ports && other.SyncHost == syncHost && other.Action == req.Action && other.Target == req.Target && other.NoOrigin == noOrigin && other.Panel == panel {
			return nil
		}
		return ErrBusy
	}
	if err := writeJSON(dir, requestFile, deliveryRequest{Request: req, NoOrigin: noOrigin, Panel: panel}, 0644); err != nil {
		return errors.New("更新请求目录不可写")
	}
	return nil
}

// Acknowledge reports either a prepared local backup or startup health. No
// host path is sent by the application. Every phase uses its own challenge.
func Acknowledge(dir string, s Status, version, backup string, failure error) error {
	if s.Task == nil || !idFormat.MatchString(s.Challenge) || !s.Fresh(time.Now()) {
		return ErrStale
	}
	p := proof{ID: s.Task.ID, Role: s.Role, Challenge: s.Challenge, Phase: s.Phase, Version: version, Backup: backup}
	if failure != nil {
		p.Error = "本机备份或切换前检查未通过，请查看服务日志"
	}
	return writeJSON(dir, proofFile, p, 0644)
}

func ServiceVersion(s Status) string {
	if s.Task != nil && s.Phase == Switch {
		return s.Task.Target
	}
	return s.Version
}
func (s Status) CanProve(dir, version string) bool {
	if s.Task == nil || !s.Fresh(time.Now()) || ServiceVersion(s) != version || !(s.Phase == Prepare || s.Phase == Switch || s.Phase == Recover) {
		return false
	}
	var p proof
	return readJSON(dir, proofFile, &p) != nil || !p.matches(s)
}
func (p proof) matches(s Status) bool {
	return s.Task != nil && p.ID == s.Task.ID && p.Role == s.Role && p.Phase == s.Phase && p.Version == ServiceVersion(s) && idFormat.MatchString(s.Challenge) && p.Challenge == s.Challenge
}
func directory(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("更新目录必须是绝对路径")
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.IsDir() {
		return errors.New("更新目录不存在或不是本机目录")
	}
	return nil
}
