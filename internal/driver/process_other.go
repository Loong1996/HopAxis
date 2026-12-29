//go:build !linux

package driver

import "os/exec"

func parentDeathSignal(cmd *exec.Cmd) {}
