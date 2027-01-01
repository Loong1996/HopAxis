package sshinstall

import (
	_ "embed"
	"errors"
	"regexp"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

//go:embed repair-updates.sh
var repairScript string
var controllerPin = regexp.MustCompile("^[0-9a-f]{64}$")

// The caller may only select the enrolled identity. Paths, unit, policy
// and the precise operation are fixed here and verified on the host.
func RepairScript(node, pin, version string) (string, error) {
	if !ValidID(node) || !controllerPin.MatchString(pin) || !spec.ValidVersion(version) {
		return "", errPolicy
	}
	return strings.NewReplacer("@NODE@", node, "@PIN@", pin, "@VERSION@", version).Replace(repairScript), nil
}
func (c *Connection) RepairUpdates(node, pin, version string) (string, error) {
	if c.host.Node != node || c.host.JumpOnly {
		return "", errPolicy
	}
	script, err := RepairScript(node, pin, version)
	if err != nil {
		return "", err
	}
	msg, err := c.probe(script)
	if err != nil {
		return "", errors.New("修复未确认。请核对主机身份、systemd 服务、执行权限和认证心跳，或在原机执行修复指令查看原因")
	}
	switch msg {
	case "修复完成，认证心跳正常", "无需修复，目录已允许执行":
		return msg, nil
	}
	return "", errProtocol
}
