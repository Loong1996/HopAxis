package main

import (
	"encoding/hex"
	"os"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"golang.org/x/sys/unix"
)

// A new SSH session after an interrupted download can prove possession of
// the same local key. Never store the ticket, lease or command. The keyring
// belongs to UID 0 and expires entries even if the installer is killed.
// The controller independently enforces the original claim deadline.
const ownerOnly = 0x003f0000 // KEY_USR_ALL, no group, other or possessor rights

func localKeyName(scope string) string {
	if b, e := hex.DecodeString(scope); e != nil || len(b) != 32 || os.Geteuid() != 0 {
		return ""
	}
	return "HopAxis:join:" + scope
}
func findKey(scope string) int {
	name := localKeyName(scope)
	if name == "" {
		return 0
	}
	id, e := unix.KeyctlSearch(unix.KEY_SPEC_USER_KEYRING, "user", name, 0)
	if e != nil || id <= 0 {
		return 0
	}
	description, e := unix.KeyctlString(unix.KEYCTL_DESCRIBE, id)
	if e != nil || !strings.HasPrefix(description, "user;0;") {
		return 0
	}
	return id
}

func previousKey(scope string) string {
	id := findKey(scope)
	if id == 0 {
		return ""
	}
	buf := make([]byte, 1024)
	defer clear(buf)
	n, e := unix.KeyctlBuffer(unix.KEYCTL_READ, id, buf, 0)
	if e != nil || n <= 0 || n > len(buf) {
		return ""
	}
	return string(buf[:n])
}

func rememberKey(scope, key string) bool {
	name := localKeyName(scope)
	if name == "" {
		return false
	}
	id, e := unix.AddKey("user", name, []byte(key), unix.KEY_SPEC_USER_KEYRING)
	if e != nil {
		return false
	}
	if e = unix.KeyctlSetperm(id, ownerOnly); e == nil {
		_, e = unix.KeyctlInt(unix.KEYCTL_SET_TIMEOUT, id, int(nodechannel.ResumeWindow/time.Second), 0, 0)
	}
	if e != nil {
		_, _ = unix.KeyctlInt(unix.KEYCTL_INVALIDATE, id, 0, 0, 0)
		return false
	}
	return true
}
func forgetKey(scope string) {
	if id := findKey(scope); id != 0 {
		_, _ = unix.KeyctlInt(unix.KEYCTL_INVALIDATE, id, 0, 0, 0)
	}
}
