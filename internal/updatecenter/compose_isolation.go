package updatecenter

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

// Compare effective values from Docker inspect and the rendered Compose
// model. The daemon may prefix capabilities with CAP_, expand a volume
// name or render the no-new-privileges flag with '=' instead of ':'.
type containerIsolation struct {
	User                              string
	Privileged, ReadOnly              bool
	CapAdd, CapDrop, Groups, Security []string
	Network, PID, IPC, UserNS         string
	Mounts                            []string
}

type engineHostConfig struct {
	PortBindings                              portMap
	Privileged, ReadonlyRootfs                bool
	CapAdd, CapDrop, GroupAdd, SecurityOpt    []string
	NetworkMode, PidMode, IpcMode, UsernsMode string
}

type composeService struct {
	Ports []struct {
		Target              uint16
		IP                  string `json:"host_ip"`
		Published, Protocol string
	}
	Image               string
	Command, Entrypoint []string
	Environment         map[string]string
	User                string
	ReadOnly            bool `json:"read_only"`
	Privileged          bool
	CapAdd              []string `json:"cap_add"`
	CapDrop             []string `json:"cap_drop"`
	GroupAdd            []string `json:"group_add"`
	SecurityOpt         []string `json:"security_opt"`
	NetworkMode         string   `json:"network_mode"`
	PID, IPC            string
	UserNS              string   `json:"userns_mode"`
	VolumesFrom         []string `json:"volumes_from"`
	Volumes             []struct {
		Source, Target, Type string
		ReadOnly             bool `json:"read_only"`
	}
}

type volumeDef struct{ Name string }

func normalizedList(values []string, transform func(string) string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if transform != nil {
			v = transform(v)
		}
		out = append(out, v)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func capability(name string) string {
	return strings.TrimPrefix(strings.ToUpper(name), "CAP_")
}

func securityOption(value string) string {
	switch value {
	case "no-new-privileges", "no-new-privileges=true", "no-new-privileges:true":
		return "no-new-privileges"
	}
	return value
}

func (c containerIsolation) normalized() containerIsolation {
	c.CapAdd = normalizedList(c.CapAdd, capability)
	c.CapDrop = normalizedList(c.CapDrop, capability)
	c.Groups = normalizedList(c.Groups, nil)
	c.Security = normalizedList(c.Security, securityOption)
	c.Mounts = normalizedList(c.Mounts, nil)
	// Docker assigns a project network and a default private IPC namespace
	// when no explicit mode was requested. Preserve any host sharing flags.
	if c.Network != "host" && c.Network != "none" && !strings.Contains(c.Network, ":") {
		c.Network = ""
	}
	if c.IPC == "private" {
		c.IPC = ""
	}
	return c
}

func (c *containerIsolation) addMount(kind, src, dst string, ro bool) {
	// /data and the mailbox have independent, stricter checks. A first
	// enrollment may add only the latter.
	if dst == "/data" || dst == bridgeMount || kind != "bind" && kind != "volume" {
		return
	}
	b, _ := json.Marshal([]any{kind, src, dst, ro})
	c.Mounts = append(c.Mounts, string(b))
}

func (c containerDetails) isolation() containerIsolation {
	h := c.HostConfig
	out := containerIsolation{
		User: c.Config.User, Privileged: h.Privileged, ReadOnly: h.ReadonlyRootfs,
		CapAdd: h.CapAdd, CapDrop: h.CapDrop, Groups: h.GroupAdd, Security: h.SecurityOpt,
		Network: h.NetworkMode, PID: h.PidMode, IPC: h.IpcMode, UserNS: h.UsernsMode,
	}
	for _, m := range c.Mounts {
		src := m.Name
		if m.Type == "bind" {
			src = hostPath(m.Source)
		}
		out.addMount(m.Type, src, m.Destination, !m.RW)
	}
	return out.normalized()
}

func (s composeService) isolation(defaultUser string, volumes map[string]volumeDef) (containerIsolation, error) {
	user := s.User
	if user == "" {
		user = defaultUser
	}
	out := containerIsolation{
		User: user, Privileged: s.Privileged, ReadOnly: s.ReadOnly,
		CapAdd: s.CapAdd, CapDrop: s.CapDrop, Groups: s.GroupAdd, Security: s.SecurityOpt,
		Network: s.NetworkMode, PID: s.PID, IPC: s.IPC, UserNS: s.UserNS,
	}
	if len(s.VolumesFrom) > 0 {
		return out, errors.New("请使用显式声明来源的 Compose 挂载")
	}
	for _, v := range s.Volumes {
		src := v.Source
		if v.Type == "volume" {
			src = volumes[v.Source].Name
		}
		if v.Type == "bind" && !filepath.IsAbs(src) || v.Type == "volume" && src == "" {
			return out, errors.New("无法核对 Compose 挂载来源")
		}
		out.addMount(v.Type, src, v.Target, v.ReadOnly)
	}
	return out.normalized(), nil
}
