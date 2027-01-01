package driver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const maxExternalBytes = 128 << 10

var (
	errExternalFile  = errors.New("HOPAXIS_TRANSPORT_FILE 需要本机私有普通文件，权限 0400 或 0600")
	errExternalJSON  = errors.New("本机外部传输清单格式错误，需要 1 至 256 个具名配置")
	errExternalGrant = errors.New("本机外部传输配置未授权该目标和协议")
)

type externalProfile struct {
	name, target, protocol, local, health string
}

// Match exact field names and reject duplicates, including escaped aliases.
// encoding/json's default struct decoding would silently accept both.
func (p *externalProfile) UnmarshalJSON(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return errExternalJSON
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return errExternalJSON
		}
		var v *string
		switch key {
		case "name":
			v = &p.name
		case "target":
			v = &p.target
		case "protocol":
			v = &p.protocol
		case "local":
			v = &p.local
		case "health":
			v = &p.health
		default:
			return errExternalJSON
		}
		if *v != "" || d.Decode(v) != nil || *v == "" {
			return errExternalJSON
		}
	}
	if _, err := d.Token(); err != nil {
		return errExternalJSON
	}
	return nil
}

func (p externalProfile) valid() bool {
	// Active health checks require explicit local opt-in, never a command
	// from the controller. A TCP check cannot establish UDP availability.
	if p.health != "" && (p.health != "tcp" || p.protocol == "udp") {
		return false
	}
	if !spec.WireGuardName(p.name) || p.protocol != "tcp" && p.protocol != "udp" && p.protocol != "both" {
		return false
	}
	local, err := netip.ParseAddrPort(p.local)
	if err != nil || local.Port() == 0 || local.String() != p.local || p.local == p.target ||
		(local.Addr().String() != "127.0.0.1" && local.Addr() != netip.IPv6Loopback()) {
		return false
	}
	host, port, err := parseTarget(p.target)
	if err != nil || net.JoinHostPort(host, strconv.Itoa(port)) != p.target {
		return false
	}
	// Match the planner's DNS label rules. The target is an identity only,
	// never resolved or handed to the network stack.
	_, ipErr := netip.ParseAddr(host)
	return ipErr == nil || strings.Trim(host, ".0123456789") != ""
}

func loadExternalProfiles() (map[string]externalProfile, error) {
	path := os.Getenv("HOPAXIS_TRANSPORT_FILE")
	if !filepath.IsAbs(path) {
		return nil, errExternalFile
	}
	f, err := openExternalFile(path)
	if err != nil {
		return nil, errExternalFile
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxExternalBytes+1))
	if err != nil || len(raw) > maxExternalBytes {
		return nil, errors.New("本机外部传输清单读取失败或超过 128 KiB")
	}
	var rows []externalProfile
	if json.Unmarshal(raw, &rows) != nil || len(rows) == 0 || len(rows) > spec.MaxExternalServices {
		return nil, errExternalJSON
	}
	profiles := make(map[string]externalProfile, len(rows))
	used := make(map[string]string, len(rows))
	for i, p := range rows {
		prev := used[p.local]
		if !p.valid() || profiles[p.name].name != "" || prev != "" && (prev == "both" || p.protocol == "both" || prev == p.protocol) {
			return nil, fmt.Errorf("第 %d 个外部传输配置无效、重名或重复使用本机服务端口", i+1)
		}
		if prev != "" {
			used[p.local] = "both"
		} else {
			used[p.local] = p.protocol
		}
		profiles[p.name] = p
	}
	return profiles, nil
}

func externalAvailable() bool {
	_, err := loadExternalProfiles()
	return err == nil
}

func (m *Manager) prepareExternal(c *config) error {
	if c.Driver != "external" || c.Role != "entry" || c.Transport != nil || c.Targets != nil ||
		c.WireGuard != "" || c.Tunnel != nil || c.FXP != nil || c.Strategy != "" ||
		c.RelayHop || len(c.RelayChain) != 0 || len(c.RelayPaths) != 0 || len(c.Alternatives) != 0 {
		return errors.New("外部传输仅支持固定直达入口，不支持传输选项、隧道或目标组")
	}
	profiles, err := selectedProfiles(m.nodeSettings)
	if err != nil {
		return err
	}
	p, ok := profiles[c.ExternalProfile]
	if !ok || p.target != c.Target || p.protocol != c.Protocol {
		return errExternalGrant
	}
	local, err := c.target(p.local)
	if err != nil {
		return err
	}
	// Retain the authorized business target for recovery checks only.
	// Both TCP and UDP dial policy.Target, which now holds a literal IP.
	c.targets = map[string]bool{p.target: true}
	c.Target = local
	return nil
}

func (p externalProfile) matches(c *config) bool {
	return p.name == c.ExternalProfile && p.protocol == c.Protocol && p.local == c.Target && c.targets[p.target]
}

func (p externalProfile) endpoint() *config {
	addr := netip.MustParseAddrPort(p.local)
	peer := &config{address: addr}
	peer.Port, peer.Protocol = int(addr.Port()), p.protocol
	return peer
}

// Recheck the whole revision against one snapshot, including monitor retries.
// A managed listener must never stand in for an absent loopback service.
func validateExternalListeners(next map[string]*config) error {
	return validateSelectedListeners(next, spec.NodeSettings{})
}
func validateSelectedListeners(next map[string]*config, settings spec.NodeSettings) error {
	var profiles map[string]externalProfile
	var reserved map[int][]*config
	for _, c := range next {
		if c.Driver != "external" {
			continue
		}
		if profiles == nil {
			var err error
			profiles, err = selectedProfiles(settings)
			if err != nil {
				return err
			}
			reserved = map[int][]*config{}
		}
		p, ok := profiles[c.ExternalProfile]
		if !ok || !p.matches(c) {
			return errExternalGrant
		}
		peer := p.endpoint()
		reserved[peer.Port] = append(reserved[peer.Port], peer)
	}
	if reserved != nil {
		for _, c := range next {
			for _, peer := range reserved[c.Port] {
				if c.conflicts(peer) {
					return errors.New("节点监听与外部传输的回环服务端口冲突")
				}
			}
		}
	}
	return nil
}
