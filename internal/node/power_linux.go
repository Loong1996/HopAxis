package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type powerConsent struct {
	Version    int       `json:"version"`
	Node       string    `json:"node"`
	Controller string    `json:"controller_fingerprint"`
	Dedicated  bool      `json:"dedicated_node"`
	Recovery   bool      `json:"external_boot"`
	Interface  string    `json:"interface"`
	Minimum    uint64    `json:"minimum_bytes"`
	Expires    time.Time `json:"expires"`
}
type linuxPower struct{ node *Node }

func trustedPowerFile(info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && st.Uid == 0
}
func (l linuxPower) inspect(now time.Time) spec.PowerReport {
	r := spec.PowerReport{State: "permission"}
	n := l.node
	path := os.Getenv("HOPAXIS_POWER_OFF_FILE")
	if !nodegrant.Enabled(nodegrant.PowerOff) || os.Geteuid() != 0 || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return r
	}
	info, e := os.Lstat(path)
	if e != nil || !trustedPowerFile(info) || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
		return r
	}
	raw, e := os.ReadFile(path)
	if e != nil || len(raw) > 4096 {
		return r
	}
	var v powerConsent
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&v) != nil || dec.Decode(&struct{}{}) != io.EOF || v.Version != 1 || !v.Dedicated || !v.Recovery || n.o.ID == "" || v.Node != n.o.ID || v.Controller != n.o.Fingerprint || v.Interface == "" || v.Minimum == 0 || v.Minimum > 1<<53-1 || !now.Before(v.Expires) {
		return r
	}
	r.State = "platform"
	if u, e := url.Parse(n.o.Controller); e != nil || u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback() {
		return r
	}
	dev, e := net.InterfaceByName(v.Interface)
	if e != nil || dev.Flags&net.FlagLoopback != 0 || dev.Flags&net.FlagUp == 0 {
		return r
	}
	if _, e := os.Stat("/.dockerenv"); !os.IsNotExist(e) {
		return r
	}
	if _, e := os.Stat("/run/.containerenv"); !os.IsNotExist(e) {
		return r
	}
	if _, e := os.Stat("/run/systemd/container"); !os.IsNotExist(e) {
		return r
	}
	if pid, e := os.ReadFile("/proc/1/comm"); e != nil || strings.TrimSpace(string(pid)) != "systemd" {
		return r
	}
	if bin, e := os.Lstat("/usr/bin/systemctl"); e != nil || !trustedPowerFile(bin) || bin.Mode()&0111 == 0 {
		return r
	}
	r.Boot = spec.BootProof()
	if r.Boot == "" {
		return r
	}
	r.Permit = identity.Hash(string(raw))
	r.Interface = v.Interface
	r.Minimum = v.Minimum
	r.State = "eligible"
	return r
}

// This adapter has one fixed operation. No remote arguments, injected binary,
// password prompt or privilege elevation is available.
func (l linuxPower) powerOff(ctx context.Context, p spec.PowerChallenge) error {
	actual := l.inspect(time.Now())
	if !p.Execute || actual.State != "eligible" || actual.Permit != p.Permit || actual.Boot != p.Boot || time.Now().Unix() >= p.Expires {
		return errors.New("本机关机许可已变化")
	}
	call, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(call, "/usr/bin/systemctl", "--no-ask-password", "--no-block", "poweroff")
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	return cmd.Run()
}
func localPower(n *Node) powerAdapter {
	if !nodegrant.Enabled(nodegrant.PowerOff) || os.Getenv("HOPAXIS_POWER_OFF_FILE") == "" {
		return nil
	}
	return linuxPower{n}
}
