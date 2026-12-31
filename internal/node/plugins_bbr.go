package node

import (
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	bbrAlgorithm  = "net/ipv4/tcp_congestion_control"
	bbrAvailable  = "net/ipv4/tcp_available_congestion_control"
	bbrQdisc      = "net/core/default_qdisc"
	bbrJournalKey = "plugin.bbr.journal"
)

// Unset means enabled. An explicit 0, blank or malformed value always
// disables the grant. No write occurs unless an approved task arrives.
func bbrEnabled(key string) bool {
	return nodegrant.Enabled(key)
}

func bbrAuthorized() bool {
	return runtime.GOOS == "linux" && bbrEnabled("HOPAXIS_ALLOW_BBR")
}

// Opening without O_TRUNC checks both permissions before either value changes.
func bbrWritable(root *os.Root) bool {
	return bbrCanWrite(root, bbrAlgorithm, bbrQdisc)
}

func bbrCanWrite(root *os.Root, paths ...string) bool {
	for _, path := range paths {
		info, err := root.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
		f, err := root.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			return false
		}
		if f.Close() != nil {
			return false
		}
	}
	return true
}

func bbrPath(key string) string { return strings.ReplaceAll(key, ".", "/") }

type bbrProc struct {
	fs.FS
	writable   func() bool
	canSet     func(string) bool
	config     bbrConfig
	set        func(string, string) error
	requestBBR func() error
}

func newBBRProc(root *os.Root) bbrProc {
	write := func(path, value string, kernelRequest bool) error {
		key := strings.ReplaceAll(path, "/", ".")
		if bbrPath(key) != path || (!plugins.ValidBBRValue(key, value) && !(path == bbrQdisc && value == "pfifo_fast")) || !bbrCanWrite(root, path) {
			return errors.New("不支持的参数或文件不可写")
		}
		if path == bbrAlgorithm && !kernelRequest {
			data, err := root.ReadFile(bbrAvailable)
			if err != nil || !slices.Contains(strings.Fields(string(data)), value) {
				return errors.New("算法未加载")
			}
		}
		f, err := root.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
		if err != nil {
			return err
		}
		_, err = f.WriteString(value + "\n")
		return errors.Join(err, f.Close())
	}
	return bbrProc{FS: root.FS(), writable: func() bool { return bbrWritable(root) },
		canSet: func(path string) bool { return bbrCanWrite(root, path) },
		set:    func(path, value string) error { return write(path, value, false) },
		// The kernel can request its own tcp_bbr module on a sysctl write.
		// The helper never runs modprobe or takes a module name from IPC.
		requestBBR: func() error { return write(bbrAlgorithm, "bbr", true) },
	}
}

// Capture the baseline once across consecutive changes. Pending is persisted
// before the first write. A restart never replays an interrupted mutation.
type bbrJournal struct {
	Config, NextConfig *spec.BBRParameters
	Original           *spec.BBRParameters
	Pending            string
	Completed          []bbrResult
}

type bbrResult struct {
	Expires time.Time
	Receipt spec.PluginReceipt
}

func (n *Node) loadBBR() (bbrJournal, error) {
	var j bbrJournal
	err := persist.Load(n.db, bbrJournalKey, &j)
	if errors.Is(err, sql.ErrNoRows) {
		return j, nil
	}
	owned := j.Original != nil && j.Original.Persist
	if j.Original != nil && !plugins.ValidBBRBaseline(*j.Original) || j.Original == nil && j.Pending != "" ||
		j.Config != nil && (!owned || plugins.BBRFile(j.Config) == "") ||
		j.NextConfig != nil && (!owned || j.Pending == "" || plugins.BBRFile(j.NextConfig) == "") ||
		owned && j.Pending == "" && j.Config == nil {
		return j, errors.New("无效 BBR 恢复记录")
	}
	return j, err
}

func (n *Node) bbrFailure(id, msg string) error {
	return persist.Save(n.db, pluginReceiptKey, spec.PluginReceipt{ID: id, Error: msg})
}

func (n *Node) finishBBR(j bbrJournal, c spec.PluginCommand, r spec.PluginReceipt) error {
	j.Completed = append(j.Completed, bbrResult{Expires: c.Expires, Receipt: r})
	return n.db.Update(func(tx *sql.Tx) error {
		if err := persist.Save(tx, bbrJournalKey, j); err != nil {
			return err
		}
		return persist.Save(tx, pluginReceiptKey, r)
	})
}

func (p bbrProc) inspect(id string) spec.PluginReceipt {
	return inspectPlugin(p.FS, spec.PluginCommand{ID: id, Action: spec.PluginInspect})
}

func (p bbrProc) read(path string) string {
	raw, err := fs.ReadFile(p.FS, path)
	if err != nil || len(raw) > 128 {
		return ""
	}
	value := strings.TrimSpace(string(raw))
	if strings.ContainsAny(value, "\r\n") {
		return ""
	}
	return strings.Join(strings.Fields(value), " ")
}

func (p bbrProc) snapshot(c spec.PluginCommand, j bbrJournal) spec.PluginReceipt {
	r := p.inspect(c.ID)
	if r.Current == nil {
		return r
	}
	if !c.BBRAdvanced && plugins.AdvancedBBR(j.Original) || !c.BBRProbe && j.Original != nil && plugins.ExtendedBBR(*j.Original) {
		return spec.PluginReceipt{ID: c.ID, Error: "本机保留了扩展参数，请升级控制器及内置 BBR 插件后重新检查"}
	}
	r.Original, r.Recovery = j.Original, j.Pending != ""
	if c.BBRProbe {
		fields := plugins.BBRFields(r.Current)
		end := len(fields)
		if !c.BBRAdvanced {
			end = plugins.LegacyBBRFields
		}
		for _, f := range fields[2:end] {
			v := p.read(bbrPath(f.Key))
			if plugins.ValidBBRValue(f.Key, v) {
				*f.Value = v
			}
		}
		r.BBR = p.config.inspect(j)
		if !c.BBRAdvanced {
			r.BBR.Conflicts = slices.DeleteFunc(r.BBR.Conflicts, func(k string) bool {
				return slices.ContainsFunc(fields[end:], func(f plugins.BBRField) bool { return f.Key == k })
			})
		}
	}
	return r
}

// The ordinary inspection route stays read-only even when the local operator
// has granted write permissions. Extended details require explicit negotiation.
func (n *Node) inspectBBR(c spec.PluginCommand, p bbrProc) spec.PluginReceipt {
	fail := func(msg string) spec.PluginReceipt { return spec.PluginReceipt{ID: c.ID, Error: msg} }
	if !c.IncludeBackup || !c.BBRAdvanced && plugins.AdvancedBBR(c.Target) || (c.Action != spec.PluginInspect && c.Action != spec.PluginPlan) ||
		plugins.ValidateAction(c.Action, c.Target) != nil || c.Target != nil && plugins.ExtendedBBR(*c.Target) && !c.BBRProbe {
		return fail("BBR 检查请求无效，请核对版本和参数")
	}
	j, err := n.loadBBR()
	if err != nil {
		return fail("无法读取本机 BBR 恢复记录")
	}
	r := p.snapshot(c, j)
	if r.Error != "" {
		return r
	}
	if c.Target != nil {
		if !slices.Contains(r.Available, c.Target.Algorithm) {
			return fail("目标算法不在该节点的可用列表中，未保存方案")
		}
		if err = plugins.CheckBBRTarget(*r.Current, *c.Target, r.BBR, false); err != nil {
			return fail(err.Error())
		}
	}
	if plugins.CheckReceipt(c, r) != nil {
		return fail("节点参数格式异常，未保存方案")
	}
	return r
}

// An optional parameter joins the baseline only when first selected. A later
// restore must not reset unrelated sysctls to old inspection-time values.
func bbrBaseline(original *spec.BBRParameters, before, target spec.BBRParameters) *spec.BBRParameters {
	var baseline spec.BBRParameters
	if original != nil {
		baseline = *original
	}
	old, current := plugins.BBRFields(&baseline), plugins.BBRFields(&before)
	for i, f := range plugins.BBRFields(&target) {
		if *f.Value != "" && *old[i].Value == "" {
			*old[i].Value = *current[i].Value
		}
	}
	baseline.Persist = baseline.Persist || target.Persist
	return &baseline
}

type bbrWrite struct {
	path, old, next string
}

func (p bbrProc) changes(before, target spec.BBRParameters) ([]bbrWrite, error) {
	var writes []bbrWrite
	old := plugins.BBRFields(&before)
	for i, f := range plugins.BBRFields(&target) {
		if *f.Value == "" {
			continue
		}
		path := bbrPath(f.Key)
		if !p.canSet(path) {
			return nil, errors.New(f.Key + " 不可写，已拒绝变更")
		}
		if *f.Value != *old[i].Value {
			writes = append(writes, bbrWrite{path, *old[i].Value, *f.Value})
		}
	}
	return writes, nil
}

// Never overwrite an unrelated new value while compensating a failed change.
func (p bbrProc) compensate(writes []bbrWrite) bool {
	ok := true
	for i := len(writes) - 1; i >= 0; i-- {
		w := writes[i]
		if p.read(w.path) == w.next {
			_ = p.set(w.path, w.old)
		}
		if p.read(w.path) != w.old {
			ok = false
		}
	}
	return ok
}

func (n *Node) executeBBR(c spec.PluginCommand, p bbrProc) error {
	fail := func(msg string) error { return n.bbrFailure(c.ID, msg) }
	now := time.Now()
	if c.Node != n.o.ID || c.ID == "" || !now.Before(c.Expires) || c.Expires.After(now.Add(5*time.Minute)) || !plugins.ValidApproval(c) {
		return fail("缺少有效确认，或节点、参数、时限不匹配")
	}
	if !bbrEnabled("HOPAXIS_ALLOW_BBR") || !p.writable() {
		return fail("节点未授权或参数不可写，保持只读")
	}
	j, err := n.loadBBR()
	if err != nil {
		return fail("无法读取原参数，已拒绝变更")
	}
	j.Completed = slices.DeleteFunc(j.Completed, func(result bbrResult) bool { return !now.Before(result.Expires) })
	for _, prior := range j.Completed {
		if prior.Receipt.ID == c.ID {
			return persist.Save(n.db, pluginReceiptKey, prior.Receipt)
		}
	}
	target := *c.Target
	restore := c.Action == spec.PluginRestore
	if restore {
		if j.Original == nil || target != *j.Original {
			return fail("本机无匹配的原参数，请重新检查")
		}
	} else if j.Pending != "" {
		return fail("上次操作中断，请先检查并恢复原参数")
	}
	if j.Pending == c.ID {
		return fail("上次操作中断，请重新检查并确认恢复")
	}
	snapshot := p.snapshot(c, j)
	if snapshot.Error != "" {
		return fail(snapshot.Error)
	}
	before := *snapshot.Current
	if before != c.Approval.Expected {
		return fail("当前参数已变化，请重新检查并确认")
	}
	tryKernel := c.Approval.KernelRequest && !slices.Contains(snapshot.Available, "bbr")
	if !slices.Contains(snapshot.Available, before.Algorithm) || !tryKernel && !slices.Contains(snapshot.Available, target.Algorithm) ||
		(j.Original != nil && !slices.Contains(snapshot.Available, j.Original.Algorithm)) {
		return fail("目标或恢复算法未加载，未修改参数")
	}
	if err = plugins.CheckBBRTarget(before, target, snapshot.BBR, restore); err != nil {
		return fail(err.Error())
	}
	if target.Persist && snapshot.BBR.ConfigHash != c.Approval.ConfigHash {
		return fail("启动配置已变化，请重新检查并确认")
	}
	writes, err := p.changes(before, target)
	if err != nil {
		return fail(err.Error())
	}
	if !restore && len(writes) == 0 && (!target.Persist || snapshot.BBR.Stored != nil && *snapshot.BBR.Stored == target) {
		return fail("目标值已生效，无需重复应用")
	}

	if tryKernel {
		// Check the algorithm first. A kernel without BBR should not see
		// even a transient change to the default queue.
		i := slices.IndexFunc(writes, func(w bbrWrite) bool { return w.path == bbrAlgorithm })
		if i < 0 || p.requestBBR == nil {
			return fail("内核不支持按需启用 BBR")
		}
		writes[0], writes[i] = writes[i], writes[0]
	}

	prior := j
	j.Original = bbrBaseline(j.Original, before, target)
	j.NextConfig = j.Config
	if target.Persist {
		j.Config = snapshot.BBR.Stored
		j.NextConfig = nil
		if !restore {
			j.NextConfig = &target
		}
	}
	j.Pending = c.ID
	if err = persist.Save(n.db, bbrJournalKey, j); err != nil {
		return fail("无法持久记录原参数，已拒绝变更")
	}

	// Recheck after committing the baseline, before writing any value.
	latest := p.snapshot(c, prior)
	if latest.Current == nil || *latest.Current != before || !time.Now().Before(c.Expires) ||
		target.Persist && (latest.BBR.ConfigHash != c.Approval.ConfigHash ||
			plugins.CheckBBRTarget(before, target, latest.BBR, restore) != nil) {
		return n.finishBBR(prior, c, spec.PluginReceipt{ID: c.ID, Error: "参数发生变化或任务过期，未写入，请重新检查"})
	}

	attempted := 0
	for _, w := range writes {
		if p.read(w.path) != w.old || !time.Now().Before(c.Expires) || !bbrEnabled("HOPAXIS_ALLOW_BBR") {
			err = errors.New("运行参数或授权已变化")
			break
		}
		attempted++
		if tryKernel && w.path == bbrAlgorithm {
			err = p.requestBBR()
		} else {
			err = p.set(w.path, w.next)
		}
		if err != nil || p.read(w.path) != w.next {
			err = errors.New("写入或核验运行参数失败")
			break
		}
	}
	changed := false
	if err == nil && target.Persist {
		state := p.config.inspect(prior)
		if !time.Now().Before(c.Expires) || state.ConfigHash != c.Approval.ConfigHash ||
			plugins.CheckBBRTarget(before, target, state, restore) != nil {
			err = errBBRConfig
		} else {
			changed, err = p.config.replace(j.Config, j.NextConfig)
		}
	}

	if err == nil {
		finished := j
		finished.Pending = ""
		finished.Config, finished.NextConfig = j.NextConfig, nil
		if restore {
			finished.Original = nil
		}
		after := p.snapshot(c, finished)
		if after.Error == "" && plugins.CheckReceipt(c, after) == nil && n.finishBBR(finished, c, after) == nil {
			return nil
		}
	}

	// A failed read-back or commit of the result is a failed change too.
	fileOK := true
	if changed {
		_, err = p.config.replace(j.NextConfig, j.Config)
		fileOK = err == nil
	}
	failure := spec.PluginReceipt{ID: c.ID, Error: "变更未完成，已回退并核对本次操作前的参数"}
	if tryKernel && attempted == 1 && err != nil {
		failure.Error = "内核未能启用 BBR，请核对 tcp_bbr 模块、系统策略和写权限。已核对原参数。"
	}
	if !p.compensate(writes[:attempted]) || !fileOK {
		failure.Error = "变更失败，补偿未能确认。原参数已保留，请立即检查并恢复"
		prior = j
	}
	return n.finishBBR(prior, c, failure)
}
