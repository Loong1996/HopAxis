package driver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var errFXPDisabled = errors.New("FXP requires an authorized Linux executable, matching SHA-256 and trusted peers")

// The trusted path and digest must still be explicitly provisioned. An
// installed legacy denial must not turn into a grant on upgrade.
func fxpPermitted(key string) bool {
	v, configured := os.LookupEnv(key)
	return !configured || v == "yes"
}

// Authorization is entirely local. Recheck before each launch, including
// crash recovery, and exec through the same file descriptor we verified.
func openFXP(path string) (*os.File, error) {
	pin := os.Getenv("HOPAXIS_FXP_SHA256")
	if runtime.GOOS != "linux" || !filepath.IsAbs(path) || path != os.Getenv("HOPAXIS_FXP") ||
		len(pin) != 2*sha256.Size || !fxpPermitted("HOPAXIS_FXP_TRUSTED_PEERS") {
		return nil, errFXPDisabled
	}
	if filepath.Clean(path) != path {
		return nil, errFXPDisabled
	}
	f, err := openNoFollow(path)
	if err != nil {
		return nil, errFXPDisabled
	}
	info, err := f.Stat()
	const max = 64 << 20
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 || info.Mode().Perm()&0022 != 0 || info.Size() <= 0 || info.Size() > max {
		f.Close()
		return nil, errFXPDisabled
	}
	hash := sha256.New()
	if n, err := io.Copy(hash, io.LimitReader(f, max+1)); err != nil || n != info.Size() || !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), pin) {
		f.Close()
		return nil, errFXPDisabled
	}
	return f, nil
}

// Pinned ARM64 and AMD64 releases v2.3.313 and v2.3.314. Verify compatibility independently
// of the local administrator's existing executable trust pin.
func fxpKnownBuild() bool { return fxpVersionLabel() != "" }
func fxpVersionLabel() string {
	switch strings.ToLower(os.Getenv("HOPAXIS_FXP_SHA256")) {
	case "65b00a52a62df1689c1cb69e5828fc5c003c668aa33818babff48f4e17efcca9",
		"ae7e11b102e41d37178bb6be95a4c3dbb8eea097825c970ca96e370789aef961":
		return "2.2.126"
	case "03b13cb9cb921a2db3e80a5131571f18b26042365a16f2540b334a6ab9e92116",
		"1f9a7e658b0d54f3e119b046e32afff90e20cf7fa4879c544c8d157583e3740a":
		return "2.3.314"
	}
	return ""
}

// The V2 stream format changed in upstream 2.2.126.
func fxpStreamAvailable() bool { return fxpKnownBuild() }

func fxpV3PlaintextAvailable() bool {
	return fxpPermitted("HOPAXIS_FXP_V3_PLAINTEXT") && fxpKnownBuild()
}

// Check authorization when accepting the assignment and again on each
// child launch. Never substitute a different handshake when a check fails.
func fxpV3Transport(c *config) (string, error) {
	mode, err := spec.NormalizeFXPV3(c.Driver, c.FXP.Protocol, c.FXP.V3Transport)
	if err != nil {
		return "", err
	}
	if v := c.FXP.V3Options; v != nil {
		if !fxpKnownBuild() {
			return "", errFXPDisabled
		}
		if e := v.Validate(c.Driver, c.FXP.Protocol, mode); e != nil {
			return "", e
		}
	}
	if mode != "" && !fxpV3PlaintextAvailable() {
		return "", errors.New("FXP V3 plaintext outer connection requires local authorization and a compatible runtime")
	}
	return mode, nil
}

func (m *Manager) prepareFXP(c *config) (*config, error) {
	if c.ReverseFXP() {
		return m.prepareReverseFXP(c)
	}
	if c.FXP == nil {
		return nil, errFXPDisabled
	}
	if c.FXP.Routed {
		if !spec.FXPDriver(c.Driver) || !fxpKnownBuild() {
			return nil, errFXPDisabled
		}
		if c.Role == "transit" && (c.FXP.Next != "" || len(c.FXPAlternates) > 0) || c.Role == "entry" && len(c.FXP.Next) != 24 {
			return nil, errors.New("invalid FXP route")
		}
	} else if c.FXP.Next != "" || len(c.FXPAlternates) != 0 || c.Strategy != "" {
		return nil, errors.New("unexpected routed FXP configuration")
	}
	if _, err := m.prepareFXPLink(c); err != nil {
		return nil, err
	}
	if !c.routedChild() {
		return c, nil
	}
	seen := map[string]bool{c.FXP.LinkID: true, c.FXP.Endpoint: true}
	c.FXPAlternates = slices.Clone(c.FXPAlternates)
	for i, link := range c.FXPAlternates {
		if !link.Routed || seen[link.LinkID] || seen[link.Endpoint] || len(link.Next) != 24 || link.Protocol != c.FXP.Protocol || link.V3Transport != c.FXP.V3Transport || link.V3Options.Scope() != c.FXP.V3Options.Scope() {
			return nil, errors.New("duplicate or invalid FXP alternate")
		}
		v := *c
		v.FXP = &link
		v.FXPAlternates = nil
		v.additional = nil
		if _, e := m.prepareFXPLink(&v); e != nil {
			return nil, e
		}
		seen[link.LinkID] = true
		seen[link.Endpoint] = true
		c.FXPAlternates[i] = *v.FXP
		c.additional = append(c.additional, &v)
	}
	return c, nil
}

func (m *Manager) prepareFXPLink(c *config) (*config, error) {
	if !spec.FXPDriver(c.Driver) || c.FXP == nil || c.Tunnel != nil || c.Targets != nil || c.WireGuard != "" && c.wire == nil {
		return nil, errors.New("FXP requires one dedicated link and a fixed target")
	}
	c.binary = m.binaries[c.Driver]
	if c.binary == "" {
		return nil, errFXPDisabled
	}
	link := *c.FXP
	link.V3Options = link.V3Options.Clone()
	c.FXP = &link
	mode, err := fxpV3Transport(c)
	if err != nil {
		return nil, err
	}
	link.V3Transport = mode
	if len(link.LinkID) != 24 || len(link.Key) != 64 {
		return nil, errors.New("invalid FXP credentials")
	}
	if _, err := hex.DecodeString(link.LinkID); err != nil {
		return nil, errors.New("invalid FXP link ID")
	}
	if _, err := hex.DecodeString(link.Key); err != nil {
		return nil, errors.New("invalid FXP key")
	}
	wire := link.Protocol
	if c.Driver == "fxp-v2udp" {
		if link.Protocol != "udp" && !fxpStreamAvailable() {
			return nil, errors.New("FXP V2 stream requires a compatible runtime")
		}
		if c.Role == "transit" {
			wire = "udp"
		}
	}
	if (link.Protocol != "tcp" && link.Protocol != "udp" && link.Protocol != "both") || c.Protocol != wire {
		return nil, errors.New("invalid FXP payload protocol")
	}
	switch c.Role {
	case "entry":
		if c.ID == link.LinkID {
			return nil, errors.New("invalid FXP entry")
		}
		// Only the exit dials the business target. Its private address may
		// coincide with a local address in the entry's network namespace.
		host, port, err := parseTarget(c.Target)
		if err != nil {
			return nil, err
		}
		c.Target = net.JoinHostPort(host, strconv.Itoa(port))
		if link.Endpoint, err = c.target(link.Endpoint); err != nil {
			return nil, err
		}
	case "transit":
		if c.ID != link.LinkID || link.Endpoint != "" {
			return nil, errors.New("invalid FXP exit")
		}
		var err error
		if c.Target, err = c.target(c.Target); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("invalid FXP listener role")
	}
	return c, nil
}

// The runtime transmits UDP from its own loopback listener. Let a private
// native worker dial the real exit so the kernel can choose a routable source.
// FXP uses one exit host for both protocols. Share Node resource limits and
// count/shape the business payload only once, at the outer listener.
func fxpBridge(ctx context.Context, c *config, limits *slots) (*worker, error) {
	addr, port, err := privateAddr(c)
	if err != nil {
		return nil, err
	}
	local := netip.MustParseAddrPort(addr)
	carrier := c.Protocol
	if c.Driver == "fxp-v2udp" {
		carrier = "udp"
	}
	out := &config{
		Listener: spec.Listener{Driver: "native", Bind: local.Addr().String(), Port: port, Protocol: carrier, Target: c.FXP.Endpoint},
		address:  local, hosts: map[netip.Addr]bool{local.Addr(): true},
	}
	out.wire = c.wire
	if c.ReverseFXP() {
		out.wire = nil
		out.Strategy = "reverse"
		out.Tunnel = c.Tunnel
		out.Target = c.Target
	}
	if v := c.FXP.V3Options; v != nil && (c.FXP.V3Transport == "http" || c.FXP.V3Transport == "ws") {
		out.fxpHTTPHost = v.Host
	}
	return start(ctx, out, flow{}, limits)
}

// Only pass fields required by the standalone worker. No panel, control
// socket or external traffic reporter is enabled.
func fxpConfig(c *config, port int, bridge *worker) ([]byte, error) {
	mode, err := fxpV3Transport(c)
	if err != nil {
		return nil, err
	}
	// Each process has a single link with its own secret. The external
	// program expects positive integer identifiers, including on 32-bit.
	id, _ := strconv.ParseUint(c.FXP.LinkID[:7], 16, 32)
	rule, _ := strconv.ParseUint(c.FXP.LinkID[7:14], 16, 32)
	host, dest, err := parseTarget(c.Target)
	if err != nil {
		return nil, err
	}
	cfg := map[string]any{
		"transportVersion": strings.TrimPrefix(c.Driver, "fxp-"),
		"listenHost":       "127.0.0.1", "listenPort": port, "protocol": c.FXP.Protocol,
		"tunnelId": id + 1, "ruleId": rule + 1, "key": c.FXP.Key,
		"targetIp": host, "targetPort": dest,
	}
	if c.Driver == "fxp-v3" {
		if mode == "" {
			mode = "tls"
		}
		cfg["v3Transport"] = mode
		if v := c.FXP.V3Options; v != nil {
			for k, val := range map[string]string{"v3Host": v.Host, "v3Path": v.Path, "v3UserAgent": v.UserAgent, "v3ServerName": v.ServerName} {
				if val != "" {
					cfg[k] = val
				}
			}
			if v.Multiplex != nil {
				cfg["v3Multiplex"] = *v.Multiplex
			}
		}
	}
	if c.Role == "entry" {
		peer := c.FXP.Endpoint
		if bridge != nil {
			peer = bridge.cfg.address.String()
		}
		addr, p, err := parseTarget(peer)
		if err != nil {
			return nil, err
		}
		cfg["role"], cfg["exitHost"], cfg["exitPort"] = "entry", addr, p
	} else {
		cfg["role"] = "exit"
		if c.FXP.Protocol != "tcp" || c.Driver == "fxp-v2udp" {
			cfg["udpTargets"] = []map[string]any{{"ruleId": rule + 1, "targetIp": host, "targetPort": dest}}
		}
	}
	return json.Marshal(cfg)
}

func fxpCommand(c *config, port int, bridge *worker) (*exec.Cmd, error) {
	b, err := fxpConfig(c, port, bridge)
	if err != nil {
		return nil, err
	}
	file, err := openFXP(c.binary)
	if err != nil {
		return nil, err
	}
	// A one-shot anonymous pipe avoids persistent plaintext files, including
	// during a Node crash. No secret appears in argv, environment or logs.
	cmd := exec.Command("/proc/self/fd/3", "-config", "/proc/self/fd/0")
	cmd.ExtraFiles = []*os.File{file}
	cmd.Stdin = bytes.NewReader(b)
	return cmd, nil
}
