package ingress

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Handle contains no untrusted rule text. Save it locally before the first
// mutation. Expiring kernel gate sets also cover a killed or frozen process.
type Handle struct {
	Name    string
	Backend string
	Ports   []int
	V4      bool
	V6      bool
}

var owned = regexp.MustCompile("^HXG[0-9a-f]{20}$")

func (h Handle) valid() bool {
	if !owned.MatchString(h.Name) || h.Backend != "nft" && h.Backend != "iptables" || len(h.Ports) == 0 || len(h.Ports) > MaxRules || !h.V4 && !h.V6 {
		return false
	}
	for _, p := range h.Ports {
		if Protected(p) {
			return false
		}
	}
	return true
}
func NewHandle(p spec.IngressPolicy) (Handle, error) {
	var id [10]byte
	if _, e := rand.Read(id[:]); e != nil {
		return Handle{}, e
	}
	h := Handle{Name: "HXG" + hex.EncodeToString(id[:]), Backend: p.Backend}
	for _, v := range p.Rules {
		if v.Mode == "open" {
			continue
		}
		a, e := netip.ParseAddr(v.Bind)
		if e != nil || a.String() != v.Bind || a.Zone() != "" || a.Is4In6() || a.IsMulticast() || a.IsLoopback() || v.Protocol != "tcp" && v.Protocol != "udp" || v.Mode != "filter" && v.Mode != "deny" {
			return Handle{}, errors.New("入站端口格式无效")
		}
		h.V4 = h.V4 || a.Is4()
		h.V6 = h.V6 || a.Is6()
		if !slices.Contains(h.Ports, v.Port) {
			h.Ports = append(h.Ports, v.Port)
		}
	}
	if !h.valid() {
		return Handle{}, errors.New("缺少有效的入站规则")
	}
	return h, nil
}
func program(name string) string {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return ""
	}
	switch name {
	case "nft", "iptables", "iptables-restore", "ip6tables", "ip6tables-restore", "ipset":
	default:
		return ""
	}
	for _, dir := range []string{"/usr/sbin/", "/sbin/", "/usr/bin/", "/bin/"} {
		path := dir + name
		if st, e := os.Stat(path); e == nil && st.Mode().IsRegular() && st.Mode().Perm()&0022 == 0 && st.Mode().Perm()&0111 != 0 {
			return path
		}
	}
	return ""
}
func Available() []string {
	var available []string
	if program("nft") != "" {
		available = append(available, "nft")
	}
	if program("iptables") != "" && program("ip6tables") != "" && program("iptables-restore") != "" && program("ip6tables-restore") != "" && program("ipset") != "" {
		available = append(available, "iptables")
	}
	return available
}

type runner func(name, input string, args ...string) (string, error)

func tools(ctx context.Context) runner {
	return func(name, input string, args ...string) (string, error) {
		path := program(name)
		if path == "" {
			return "", errors.New("受信的入站管理工具不可用")
		}
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "LC_ALL=C"}
		cmd.Stdin = strings.NewReader(input)
		out, e := cmd.CombinedOutput()
		if e != nil {
			// Do not report host rule contents or addresses back to the panel.
			return "", fmt.Errorf("%s 未完成，请核对权限、内核模块和容量", name)
		}
		return string(out), nil
	}
}

func (h Handle) Install(ctx context.Context, p spec.IngressPolicy, sets geodata.Networks) error {
	if !h.valid() {
		return errors.New("入站标识无效")
	}
	check, e := NewHandle(p)
	if e != nil || check.Backend != h.Backend || check.V4 != h.V4 || check.V6 != h.V6 || !slices.Equal(check.Ports, h.Ports) {
		return errors.New("入站授权与端口不匹配")
	}
	return h.install(tools(ctx), p, sets)
}
func (h Handle) install(run runner, p spec.IngressPolicy, sets geodata.Networks) error {
	if h.Backend == "nft" {
		script := h.nft(p, sets)
		if _, e := run("nft", script, "--check", "-f", "-"); e != nil {
			return e
		}
		_, e := run("nft", script, "-f", "-")
		return e
	}
	if _, e := run("ipset", h.ipSets(sets), "restore"); e != nil {
		return e
	}
	for _, dry := range []bool{true, false} {
		for _, v6 := range []bool{false, true} {
			if v6 && !h.V6 || !v6 && !h.V4 {
				continue
			}
			args := []string{"--noflush", "-w", "3"}
			if dry {
				args = append(args, "--test")
			}
			if _, e := run(ipTables(v6)+"-restore", h.iptables(p, v6), args...); e != nil {
				return e
			}
		}
	}
	return nil
}
func (h Handle) Renew(ctx context.Context) error {
	if !h.valid() {
		return errors.New("入站标识无效")
	}
	run := tools(ctx)
	if h.Backend == "nft" {
		script := fmt.Sprintf("flush set inet %s lease\nadd element inet %s lease { tcp, udp }\n", h.Name, h.Name)
		_, e := run("nft", script, "-f", "-")
		return e
	}
	_, e := run("ipset", h.ipLease(true), "restore", "-exist")
	return e
}
func (h Handle) Close(ctx context.Context) error {
	if !h.valid() {
		return errors.New("入站清理标识无效")
	}
	return h.remove(tools(ctx))
}
func (h Handle) remove(run runner) error {
	if h.Backend == "nft" {
		list, e := run("nft", "", "list", "tables", "inet")
		if e != nil || !slices.Contains(strings.Split(list, "\n"), "table inet "+h.Name) {
			return e
		}
		_, e = run("nft", "", "delete", "table", "inet", h.Name)
		return e
	}
	var result error
	for _, v6 := range []bool{false, true} {
		if v6 && !h.V6 || !v6 && !h.V4 {
			continue
		}
		tool := ipTables(v6)
		if _, e := run(tool, "", "-w", "3", "-C", "INPUT", "-j", h.Name); e == nil {
			if _, e = run(tool, "", "-w", "3", "-D", "INPUT", "-j", h.Name); e != nil {
				result = errors.Join(result, e)
				continue
			}
		}
		if _, e := run(tool, "", "-w", "3", "-S", h.Name); e == nil {
			if _, e = run(tool, "", "-w", "3", "-F", h.Name); e != nil {
				result = errors.Join(result, e)
				continue
			}
			if _, e = run(tool, "", "-w", "3", "-X", h.Name); e != nil {
				result = errors.Join(result, e)
			}
		}
	}
	names, e := run("ipset", "", "list", "-n")
	if e != nil {
		return errors.Join(result, e)
	}
	for _, suffix := range []string{"4", "6", "L"} {
		set := h.Name + suffix
		if slices.Contains(strings.Fields(names), set) {
			if _, e := run("ipset", "", "destroy", set); e != nil {
				result = errors.Join(result, e)
			}
		}
	}
	return result
}
func ipTables(v6 bool) string {
	if v6 {
		return "ip6tables"
	}
	return "iptables"
}

func (h Handle) nft(p spec.IngressPolicy, sets geodata.Networks) string {
	var b strings.Builder
	fmt.Fprintf(&b, "create table inet %s\ntable inet %s {\n", h.Name, h.Name)
	for _, v6 := range []bool{false, true} {
		if v6 && !h.V6 || !v6 && !h.V4 {
			continue
		}
		ranges, suffix := sets.IPv4, "4"
		if v6 {
			ranges, suffix = sets.IPv6, "6"
		}
		fmt.Fprintf(&b, " set allow%s { type ipv%s_addr; flags interval; ", suffix, suffix)
		if len(ranges) != 0 {
			b.WriteString("elements = { ")
			for i, v := range ranges {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(v.String())
			}
			b.WriteString(" }; ")
		}
		b.WriteString("}\n")
	}
	fmt.Fprintf(&b, " set lease { type inet_proto; flags timeout; timeout %ds; elements = { tcp, udp }; }\n", int(Lease/time.Second))
	b.WriteString(" chain enforce {\n")
	for _, v := range p.Rules {
		if v.Mode == "open" {
			continue
		}
		addr := netip.MustParseAddr(v.Bind)
		af, ip, suffix := "ipv4", "ip", "4"
		if addr.Is6() {
			af, ip, suffix = "ipv6", "ip6", "6"
		}
		fmt.Fprintf(&b, "  meta nfproto %s ", af)
		if !addr.IsUnspecified() {
			fmt.Fprintf(&b, "%s daddr %s ", ip, addr)
		}
		fmt.Fprintf(&b, "%s dport %d ", v.Protocol, v.Port)
		if v.Mode == "filter" {
			fmt.Fprintf(&b, "%s saddr != @allow%s ", ip, suffix)
		}
		b.WriteString("counter drop\n")
	}
	b.WriteString(" }\n chain protect {\n  type filter hook input priority -5; policy accept;\n  iifname \"lo\" return\n  ct state established,related return\n  meta l4proto @lease jump enforce\n }\n}\n")
	return b.String()
}
func (h Handle) ipSets(sets geodata.Networks) string {
	var b strings.Builder
	for _, v6 := range []bool{false, true} {
		if v6 && !h.V6 || !v6 && !h.V4 {
			continue
		}
		ranges, name, family := sets.IPv4, h.Name+"4", "inet"
		if v6 {
			ranges, name, family = sets.IPv6, h.Name+"6", "inet6"
		}
		fmt.Fprintf(&b, "create %s hash:net family %s hashsize 16384 maxelem %d\n", name, family, geodata.MaxPrefixes)
		for _, v := range ranges {
			fmt.Fprintf(&b, "add %s %s\n", name, v)
		}
	}
	b.WriteString(h.ipLease(false))
	return b.String()
}
func (h Handle) ipLease(renew bool) string {
	var b strings.Builder
	if !renew {
		fmt.Fprintf(&b, "create %sL bitmap:port range 1-65535 timeout %d\n", h.Name, int(Lease/time.Second))
	}
	for _, port := range h.Ports {
		fmt.Fprintf(&b, "add %sL %s timeout %d\n", h.Name, strconv.Itoa(port), int(Lease/time.Second))
	}
	return b.String()
}
func (h Handle) iptables(p spec.IngressPolicy, v6 bool) string {
	suffix := "4"
	if v6 {
		suffix = "6"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "*filter\n-N %s\n-A %s -i lo -j RETURN\n-A %s -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN\n", h.Name, h.Name, h.Name)
	for _, v := range p.Rules {
		if v.Mode == "open" {
			continue
		}
		addr := netip.MustParseAddr(v.Bind)
		if addr.Is6() != v6 {
			continue
		}
		fmt.Fprintf(&b, "-A %s -p %s --dport %d ", h.Name, v.Protocol, v.Port)
		if !addr.IsUnspecified() {
			fmt.Fprintf(&b, "-d %s ", addr)
		}
		fmt.Fprintf(&b, "-m set --match-set %sL dst ", h.Name)
		if v.Mode == "filter" {
			fmt.Fprintf(&b, "-m set ! --match-set %s%s src ", h.Name, suffix)
		}
		b.WriteString("-j DROP\n")
	}
	fmt.Fprintf(&b, "-I INPUT 1 -j %s\nCOMMIT\n", h.Name)
	return b.String()
}
