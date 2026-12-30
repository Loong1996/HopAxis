package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// BBRFields is the complete ordered allowlist. Keys and procfs paths never
// come from the wire. Blank optional values are distinct from an explicit 0.
type BBRField struct {
	Key   string
	Value *string
}

func BBRFields(p *spec.BBRParameters) [10]BBRField {
	return [10]BBRField{
		{"net.core.default_qdisc", &p.Qdisc},
		{"net.ipv4.tcp_congestion_control", &p.Algorithm},
		{"net.ipv4.tcp_rmem", &p.TCPRmem},
		{"net.ipv4.tcp_wmem", &p.TCPWmem},
		{"net.ipv4.tcp_mtu_probing", &p.TCPMTUProbing},
		{"net.ipv4.tcp_fastopen", &p.TCPFastOpen},
		{"net.ipv4.tcp_keepalive_time", &p.TCPKeepaliveTime},
		{"net.ipv4.tcp_keepalive_intvl", &p.TCPKeepaliveIntvl},
		{"net.ipv4.tcp_keepalive_probes", &p.TCPKeepaliveProbes},
		{"net.ipv4.tcp_slow_start_after_idle", &p.TCPSlowStart},
	}
}

func ValidBBRValue(key, value string) bool {
	bounded := func(lo, hi int) bool {
		n, e := strconv.Atoi(value)
		return e == nil && n >= lo && n <= hi && strconv.Itoa(n) == value
	}
	switch key {
	case "net.ipv4.tcp_keepalive_time":
		return bounded(30, 32767)
	case "net.ipv4.tcp_keepalive_intvl":
		return bounded(1, 32767)
	case "net.ipv4.tcp_keepalive_probes":
		return bounded(1, 127)
	case "net.ipv4.tcp_slow_start_after_idle":
		return bounded(0, 1)
	case "net.core.default_qdisc":
		return ValidQdisc(value)
	case "net.ipv4.tcp_congestion_control":
		return ValidAlgorithm(value)
	case "net.ipv4.tcp_mtu_probing":
		return value == "0" || value == "1" || value == "2"
	case "net.ipv4.tcp_fastopen":
		return value == "0" || value == "1" || value == "2" || value == "3"
	case "net.ipv4.tcp_rmem", "net.ipv4.tcp_wmem":
		if len(value) > 29 {
			return false
		}
		parts := strings.Split(value, " ")
		if len(parts) != 3 {
			return false
		}
		minimum := 4096
		for _, part := range parts {
			n, err := strconv.Atoi(part)
			if err != nil || n < minimum || n > 128<<20 || strconv.Itoa(n) != part {
				return false
			}
			minimum = n
		}
		return true
	}
	return false
}

const LegacyBBRFields = 6

func AdvancedBBR(p *spec.BBRParameters) bool {
	if p == nil {
		return false
	}
	fields := BBRFields(p)
	return slices.ContainsFunc(fields[LegacyBBRFields:], func(f BBRField) bool { return *f.Value != "" })
}
func AdvancedReceipt(r spec.PluginReceipt) bool {
	if AdvancedBBR(r.Current) || AdvancedBBR(r.Original) {
		return true
	}
	if r.BBR == nil {
		return false
	}
	fields := BBRFields(&spec.BBRParameters{})
	return AdvancedBBR(r.BBR.Stored) || slices.ContainsFunc(fields[LegacyBBRFields:], func(f BBRField) bool { return slices.Contains(r.BBR.Conflicts, f.Key) })
}

// ParseBBRText turns an editor submission into typed optional parameters.
// Only canonical integers and explicitly supported keys survive this step.
func ParseBBRText(p spec.BBRParameters, text string) (spec.BBRParameters, error) {
	bad := errors.New("扩展参数须为白名单键名 = 十进制整数，每项一行，不得重复、越界或包含命令")
	if len(text) > 512 || strings.ContainsAny(text, "\r\x00") {
		return p, bad
	}
	fields := BBRFields(&p)
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.Trim(line, " \t")
		if line == "" {
			continue
		}
		key, v, ok := strings.Cut(line, "=")
		key, v = strings.Trim(key, " \t"), strings.Trim(v, " \t")
		idx := slices.IndexFunc(fields[:], func(f BBRField) bool { return f.Key == key })
		if !ok || idx < LegacyBBRFields || *fields[idx].Value != "" || !ValidBBRValue(key, v) {
			return spec.BBRParameters{}, bad
		}
		*fields[idx].Value = v
	}
	return p, nil
}
func ExtendedBBR(p spec.BBRParameters) bool {
	return AdvancedBBR(&p) || p.Persist || p.TCPRmem != "" || p.TCPWmem != "" || p.TCPMTUProbing != "" || p.TCPFastOpen != ""
}

func validTuning(p spec.BBRParameters) bool {
	fields := BBRFields(&p)
	for _, f := range fields[2:] {
		if *f.Value != "" && !ValidBBRValue(f.Key, *f.Value) {
			return false
		}
	}
	return true
}

// BBRRuntime merges a partial plan without touching any unselected option.
func BBRRuntime(before, target spec.BBRParameters) spec.BBRParameters {
	fields := BBRFields(&before)
	for i, f := range BBRFields(&target) {
		if *f.Value != "" {
			*fields[i].Value = *f.Value
		}
	}
	before.Persist = false
	return before
}

// BBRFile returns a canonical file for a validated plan. The digest of the
// absent file is distinct from any file HopAxis can create.
func BBRFile(p *spec.BBRParameters) string {
	if p == nil || !p.Persist || !ValidBBR(*p) {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Managed by HopAxis BBR. Restore from the plugin before editing.\n")
	for _, f := range BBRFields(p) {
		if *f.Value != "" {
			b.WriteString(f.Key + " = " + *f.Value + "\n")
		}
	}
	return b.String()
}

func BBRConfigHash(p *spec.BBRParameters) string {
	sum := sha256.Sum256([]byte(BBRFile(p)))
	return hex.EncodeToString(sum[:])
}

func validBBRStatus(s *spec.BBRStatus) bool {
	if s == nil {
		return false
	}
	switch s.State {
	case "locked", "unavailable", "changed":
		return s.Stored == nil && s.ConfigHash == "" && len(s.Conflicts) == 0
	case "ready":
		if s.Stored != nil {
			return false
		}
	case "managed":
		if s.Stored == nil || !s.Stored.Persist || !ValidBBR(*s.Stored) {
			return false
		}
	default:
		return false
	}
	fields := BBRFields(&spec.BBRParameters{})
	if s.ConfigHash != BBRConfigHash(s.Stored) || len(s.Conflicts) > len(fields) {
		return false
	}
	for i, key := range s.Conflicts {
		if slices.Contains(s.Conflicts[:i], key) || !slices.ContainsFunc(fields[:], func(f BBRField) bool { return key == f.Key }) {
			return false
		}
	}
	return true
}

// CheckBBRTarget applies the same preconditions to a saved plan, a preview
// and the node's final check. Restoring only removes our own file, so other
// files that have started defining these keys never prevent a safe removal.
func CheckBBRTarget(before, target spec.BBRParameters, state *spec.BBRStatus, restore bool) error {
	if !ValidBBR(target) && !(restore && ValidBBRBaseline(target)) {
		return errors.New("BBR 参数超出允许范围")
	}
	current := BBRFields(&before)
	for i, f := range BBRFields(&target) {
		if *f.Value == "" {
			continue
		}
		if i >= 2 && !ValidBBRValue(f.Key, *current[i].Value) {
			return errors.New(f.Key + " 不可读取或原值超出恢复范围")
		}
	}
	if !target.Persist {
		return nil
	}
	if !validBBRStatus(state) {
		return errors.New("请先升级节点并检查启动配置")
	}
	switch state.State {
	case "locked":
		return errors.New("本机未授权写入启动配置，请选择仅本次运行或核对 HOPAXIS_ALLOW_BBR_PERSIST")
	case "unavailable":
		return errors.New("无法安全检查 sysctl 配置，请核查目录权限和配置文件")
	case "changed":
		return errors.New("专用启动文件已被占用、修改或移除，请在节点核查后重新检查")
	}
	if !restore {
		for _, f := range BBRFields(&target) {
			if *f.Value != "" && slices.Contains(state.Conflicts, f.Key) {
				return errors.New(f.Key + " 已由其他 sysctl 配置管理，请先在节点处理冲突")
			}
		}
	}
	return nil
}

func validBBRApproval(c spec.PluginCommand) bool {
	if !IsWrite(c.Action) || c.Target == nil || ValidateAction(c.Action, c.Target) != nil || c.Approval == nil {
		return false
	}
	a := c.Approval
	if a.KernelRequest && (c.Action != spec.PluginApply || !c.BBRProbe || c.Target.Algorithm != "bbr" || c.Target.Qdisc != "fq") {
		return false
	}
	if c.BBRAdvanced && !c.BBRProbe || !c.BBRAdvanced && (AdvancedBBR(c.Target) || AdvancedBBR(&a.Expected)) {
		return false
	}
	if !a.Confirmed || !ValidBBRBaseline(a.Expected) || a.Expected.Persist {
		return false
	}
	if !c.BBRProbe {
		return (a.Digest == builtinDigest || a.Digest == LegacyBBRDigest) && !ExtendedBBR(*c.Target) &&
			!ExtendedBBR(a.Expected) && a.ConfigHash == ""
	}
	if !c.IncludeBackup || a.Digest != builtinDigest {
		return false
	}
	runtime := *c.Target
	runtime.Persist = false
	if CheckBBRTarget(a.Expected, runtime, nil, c.Action == spec.PluginRestore) != nil {
		return false
	}
	if !c.Target.Persist {
		return a.ConfigHash == ""
	}
	if len(a.ConfigHash) != 64 {
		return false
	}
	_, err := hex.DecodeString(a.ConfigHash)
	return err == nil
}

func validBBRReceipt(c spec.PluginCommand, r spec.PluginReceipt) bool {
	if c.BBRAdvanced && (!c.BBRProbe || !c.IncludeBackup) || !c.BBRAdvanced && (AdvancedBBR(c.Target) || AdvancedReceipt(r)) {
		return false
	}
	if r.Error != "" || c.Action == spec.PluginInfo {
		return r.BBR == nil
	}
	if r.Current == nil || r.Current.Persist || !validTuning(*r.Current) {
		return false
	}
	if !c.BBRProbe {
		return (c.IncludeBackup || IsWrite(c.Action) || r.Original == nil) && r.BBR == nil && !ExtendedBBR(*r.Current) && (r.Original == nil || !ExtendedBBR(*r.Original)) &&
			(c.Target == nil || !ExtendedBBR(*c.Target))
	}
	if !c.IncludeBackup || !validBBRStatus(r.BBR) {
		return false
	}
	owns := r.Original != nil && r.Original.Persist
	if r.BBR.Stored != nil && !owns || r.BBR.State == "ready" && owns && !r.Recovery {
		return false
	}
	if c.Target == nil {
		return true
	}
	if CheckBBRTarget(*r.Current, *c.Target, r.BBR, c.Action == spec.PluginRestore) != nil {
		return false
	}
	if c.Action == spec.PluginApply {
		runtime := *c.Target
		runtime.Persist = false
		if r.Original == nil || CheckBBRTarget(*r.Original, runtime, nil, false) != nil {
			return false
		}
	}
	if !IsWrite(c.Action) || !c.Target.Persist {
		return true
	}
	if c.Action == spec.PluginRestore {
		return r.BBR.State == "ready"
	}
	return r.BBR.Stored != nil && *r.BBR.Stored == *c.Target && owns
}
