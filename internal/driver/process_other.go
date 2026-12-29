//go:build !linux

package driver

import "os/exec"

func parentDeathSignal(cmd *exec.Cmd) {}
func stopChildren(cmd *exec.Cmd)      {}
