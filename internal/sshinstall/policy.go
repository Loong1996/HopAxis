// Package sshinstall deploys public, checksum-pinned Node releases to individual
// machines authorized in a controller-local file. It has no terminal, generic
// file transfer, shell command or port forwarding API.
package sshinstall

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A grant fixes both endpoints of an optional jump. Only the authentication
// material is supplied by the administrator's browser, never a destination
// to be guessed, discovered or probed.
type Grant struct {
	KernelActions string `json:"kernel_actions,omitempty"`
	RelayFront    bool   `json:"relay_front,omitempty"`
	HostKey       string `json:"host_key,omitempty"`
	ID            string `json:"id"`
	Node          string `json:"node,omitempty"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	User          string `json:"user"`
	Fingerprint   string `json:"fingerprint"`
	Jump          string `json:"jump,omitempty"`
	JumpOnly      bool   `json:"jump_only,omitempty"`
	RelaySetup    bool   `json:"relay_setup,omitempty"`
}

// Use canonical order so interrupted attempts can compare their journal
// byte-for-byte. No policy can grant a task outside the local ceiling.
func validActions(value string) bool {
	if value == "" {
		return true
	}
	actions := strings.Split(value, ",")
	var normalized []string
	for _, name := range []string{"install", "upgrade", "remove"} {
		if slices.Contains(actions, name) {
			normalized = append(normalized, name)
		}
	}
	return strings.Join(normalized, ",") == value
}
func (h Grant) Allows(actions string, front bool) bool {
	if h.JumpOnly || front && !h.RelayFront || !validActions(actions) {
		return false
	}
	if actions != "" {
		for _, name := range strings.Split(actions, ",") {
			if !slices.Contains(strings.Split(h.KernelActions, ","), name) {
				return false
			}
		}
	}
	return true
}
func (h Grant) address() string { return net.JoinHostPort(h.Host, strconv.Itoa(h.Port)) }

type Policy struct {
	Hosts    []Grant `json:"hosts"`
	Parallel int     `json:"parallel"`
}

func (p Policy) Match(id string) (Grant, bool) {
	for _, g := range p.Hosts {
		if g.ID == id {
			return g, true
		}
	}
	return Grant{}, false
}

var (
	grantID   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	account   = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$`)
	label     = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	numeric   = regexp.MustCompile(`^[0-9.]+$`)
	errPolicy = errors.New("SSH 授权清单无效，请核对主机、端口、用户、SHA256 指纹和单级跳板")
)

func ValidID(s string) bool { return grantID.MatchString(s) }

func validHost(s string) bool {
	if ip, err := netip.ParseAddr(s); err == nil {
		ip = ip.Unmap()
		return ip.Zone() == "" && !ip.IsUnspecified() && !ip.IsMulticast() && ip.String() != "255.255.255.255"
	}
	if len(s) > 253 || numeric.MatchString(s) {
		return false
	}
	for _, v := range strings.Split(s, ".") {
		if !label.MatchString(v) {
			return false
		}
	}
	return true
}

func ValidOrigin(s string, allowLocal bool) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || s != "https://"+u.Host || !validHost(u.Hostname()) || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if strings.HasPrefix(u.Host, "[") != strings.Contains(u.Hostname(), ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || len(port) > 5 {
			return false
		}
	}
	host := strings.ToLower(u.Hostname())
	return allowLocal || (host != "localhost" && !strings.HasSuffix(host, ".localhost") && !net.ParseIP(host).IsLoopback())
}

func ValidFingerprint(pin string) bool {
	b, err := base64.RawStdEncoding.Strict().DecodeString(strings.TrimPrefix(pin, "SHA256:"))
	return err == nil && len(b) == 32 && pin == "SHA256:"+base64.RawStdEncoding.EncodeToString(b)
}

// Validate applies the same restrictions to a host list from the panel.
func (p *Policy) Validate() error { return p.validate() }
func (p *Policy) validate() error {
	if p.Parallel == 0 {
		p.Parallel = 2
	}
	if len(p.Hosts) > 4096 || p.Parallel < 1 || p.Parallel > 4 {
		return errPolicy
	}
	known := make(map[string]Grant, len(p.Hosts))
	for _, g := range p.Hosts {
		_, duplicate := known[g.ID]
		if !slices.Contains([]string{"", "ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "rsa-sha2-512", "rsa-sha2-256"}, g.HostKey) || duplicate || !grantID.MatchString(g.ID) || !account.MatchString(g.User) || !validHost(g.Host) ||
			g.Port < 1 || g.Port > 65535 || !ValidFingerprint(g.Fingerprint) ||
			!validActions(g.KernelActions) || g.JumpOnly && (g.Jump != "" || g.Node != "" || g.RelaySetup || g.RelayFront || g.KernelActions != "") || g.Node != "" && !grantID.MatchString(g.Node) {
			return errPolicy
		}
		known[g.ID] = g
	}
	for _, g := range p.Hosts {
		if g.Jump != "" {
			j, ok := known[g.Jump]
			if !ok || !j.JumpOnly || j.Fingerprint == g.Fingerprint {
				return errPolicy
			}
		}
	}
	return nil
}

// ReadPolicy never follows a symlink supplied as the authorization file and
// never accepts group/world-writable grants. No SSH secret belongs here.
func ReadPolicy(path string) (Policy, error) {
	if path == "" {
		return Policy{}, nil
	}
	errFile := errors.New("SSH 授权文件不可用，请检查本机绝对路径、文件类型和写入权限")
	if !filepath.IsAbs(path) {
		return Policy{}, errFile
	}
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > 2<<20 {
		return Policy{}, errFile
	}
	f, e := os.Open(path)
	if e != nil {
		return Policy{}, errFile
	}
	defer f.Close()
	fi, e := f.Stat()
	if e != nil || !os.SameFile(info, fi) || fi.Mode().Perm()&0022 != 0 {
		return Policy{}, errFile
	}
	b, e := io.ReadAll(io.LimitReader(f, (2<<20)+1))
	if e != nil || len(b) > 2<<20 {
		return Policy{}, errFile
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var p Policy
	if dec.Decode(&p) != nil || p.Hosts == nil || dec.Decode(new(any)) != io.EOF || p.validate() != nil {
		return Policy{}, errPolicy
	}
	return p, nil
}
