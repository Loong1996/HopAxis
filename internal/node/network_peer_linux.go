package node

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/sys/unix"
)

func networkPeer(c net.Conn) (uint32, bool) {
	s, ok := c.(*net.UnixConn)
	if !ok {
		return 0, false
	}
	fd, e := s.SyscallConn()
	if e != nil {
		return 0, false
	}
	var cred *unix.Ucred
	var err error
	if fd.Control(func(f uintptr) { cred, err = unix.GetsockoptUcred(int(f), unix.SOL_SOCKET, unix.SO_PEERCRED) }) != nil || err != nil || cred == nil {
		return 0, false
	}
	return cred.Uid, true
}

// Both the public reservation and the dynamic user-space gate must be
// sockets of the same uid in the host network namespace. No process-list
// access, fd injection, host pid namespace sharing or ptrace is needed.
func ownsListeners(uid uint32, rules []spec.FirewallRule, gates map[string]driver.Gate) bool {
	for i, proto := range []string{"tcp", "udp"} {
		want := map[string]bool{}
		for _, r := range rules {
			if r.Protocol != "both" && r.Protocol != proto {
				continue
			}
			a, e := netip.ParseAddr(r.Bind)
			if e != nil || !a.Is4() {
				return false
			}
			b := a.As4()
			for _, port := range []int{r.Port, gates[r.ID].Ports[i]} {
				if port != 0 {
					want[fmt.Sprintf("%08X:%04X", binary.NativeEndian.Uint32(b[:]), port)] = true
				}
			}
		}
		if len(want) == 0 {
			continue
		}
		f, e := os.Open("/proc/net/" + proto)
		if e != nil {
			return false
		}
		sc := bufio.NewScanner(f)
		user := strconv.FormatUint(uint64(uid), 10)
		for sc.Scan() {
			v := strings.Fields(sc.Text())
			if len(v) > 9 && want[v[1]] && v[7] == user && ((i == 0 && v[3] == "0A") || (i == 1 && v[3] == "07")) {
				delete(want, v[1])
				if len(want) == 0 {
					break
				}
			}
		}
		f.Close()
		if len(want) != 0 || sc.Err() != nil {
			return false
		}
	}
	return true
}
