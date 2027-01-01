//go:build !linux

package updater

func noExecMount(string) bool { return false }
