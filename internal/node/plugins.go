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

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const pluginReceiptKey = "plugin.receipt"

func (n *Node) pluginReport(status *spec.NodeStatus) *spec.PluginReceipt {
	if len(status.Drivers) >= spec.MaxNodeCapabilities {
		return nil
	}
	status.Drivers = append(status.Drivers, spec.PluginFeature)
	bridge := n.bbrEndpoint(false)
	if bridge.Instance != "" {
		if len(status.Drivers) >= spec.MaxNodeCapabilities {
			return nil
		}
		status.Drivers = append(status.Drivers, bridge.Instance)
		if bridge.Writable && bbrAuthorized() && len(status.Drivers) < spec.MaxNodeCapabilities {
			status.Drivers = append(status.Drivers, spec.PluginBBRWrite)
		}
	} else if len(status.Drivers) < spec.MaxNodeCapabilities && bbrAuthorized() {
		if root, err := os.OpenRoot("/proc/sys"); err == nil {
			if bbrWritable(root) {
				status.Drivers = append(status.Drivers, spec.PluginBBRWrite)
			}
			root.Close()
		}
	}
	if runtime.GOOS == "linux" && len(status.Drivers) < spec.MaxNodeCapabilities {
		status.Drivers = append(status.Drivers, spec.PluginBBRFeature)
		if len(status.Drivers) < spec.MaxNodeCapabilities {
			status.Drivers = append(status.Drivers, spec.PluginBBRAdvanced)
		}
	}
	if len(status.Drivers) < spec.MaxNodeCapabilities && slices.Contains(status.Drivers, spec.PluginBBRWrite) {
		status.Drivers = append(status.Drivers, spec.PluginBBRAuto)
	}
	if !slices.Contains(n.features, spec.PluginFeature) {
		return nil
	}
	var r spec.PluginReceipt
	if persist.Load(n.db, pluginReceiptKey, &r) != nil || r.ID == "" {
		return nil
	}
	if !slices.Contains(n.features, spec.PluginBBRAdvanced) && plugins.AdvancedReceipt(r) {
		return nil
	}
	// Keep a v2 receipt durable until a controller can safely interpret it.
	// Stripping tuning fields could turn an incomplete result into success.
	if !slices.Contains(n.features, spec.PluginBBRFeature) && (r.BBR != nil ||
		r.Current != nil && plugins.ExtendedBBR(*r.Current) ||
		r.Original != nil && plugins.ExtendedBBR(*r.Original)) {
		return nil
	}
	return &r
}

func (n *Node) pluginReply(reply *spec.PluginReply) error {
	if reply == nil || !slices.Contains(n.features, spec.PluginFeature) {
		return nil
	}
	var last spec.PluginReceipt
	if err := persist.Load(n.db, pluginReceiptKey, &last); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if last.ID != "" && reply.Ack != last.ID {
		return nil
	}
	c := reply.Command
	if c == nil || c.ID == "" || len(c.ID) > 80 || c.ID == last.ID || c.Node != n.o.ID || !time.Now().Before(c.Expires) {
		if last.ID != "" {
			return persist.Save(n.db, pluginReceiptKey, spec.PluginReceipt{})
		}
		return nil
	}
	if c.BBRAdvanced && (!slices.Contains(n.features, spec.PluginBBRAdvanced) || !c.BBRProbe || !c.IncludeBackup) || !c.BBRAdvanced && plugins.AdvancedBBR(c.Target) {
		return n.bbrFailure(c.ID, "扩展参数未协商，请升级控制器及节点")
	}
	if plugins.IsWrite(c.Action) && !bbrAuthorized() {
		return n.bbrFailure(c.ID, "节点已关闭 BBR 写入或不是 Linux，保持只读")
	}
	if c.Host != nil {
		return n.sendBBRHost(*c)
	}
	if (c.IncludeBackup || plugins.IsWrite(c.Action)) && n.bbrEndpoint(true).Instance != "" {
		return n.bbrFailure(c.ID, "宿主机操作需要支持签名指令的控制器和新版 BBR 插件")
	}
	if c.IncludeBackup || c.BBRProbe || plugins.IsWrite(c.Action) {
		root, err := os.OpenRoot("/proc/sys")
		if err != nil {
			return n.bbrFailure(c.ID, "节点无法访问系统参数，保持只读")
		}
		defer root.Close()
		p := newBBRProc(root)
		if c.BBRProbe && c.IncludeBackup && bbrAuthorized() && bbrPersistAllowed() {
			// The only writable config directory is opened separately relative
			// to this root. Inspection uses read-only operations throughout.
			if system, err := os.OpenRoot("/"); err == nil {
				defer system.Close()
				p.config.root = system
			}
		}
		if plugins.IsWrite(c.Action) {
			return n.executeBBR(*c, p)
		}
		return persist.Save(n.db, pluginReceiptKey, n.inspectBBR(*c, p))
	}
	return persist.Save(n.db, pluginReceiptKey, inspectPlugin(os.DirFS("/proc/sys"), *c))
}

// Read-only inspection and planning never acquire a writable file.
func inspectPlugin(sys fs.FS, c spec.PluginCommand) spec.PluginReceipt {
	fail := func(msg string) spec.PluginReceipt { return spec.PluginReceipt{ID: c.ID, Error: msg} }
	if plugins.IsWrite(c.Action) {
		return fail("参数写入需要单独确认")
	}
	if err := plugins.ValidateAction(c.Action, c.Target); err != nil {
		return fail(err.Error())
	}
	r := spec.PluginReceipt{ID: c.ID, OS: runtime.GOOS, Arch: runtime.GOARCH}
	if c.Action == spec.PluginInfo {
		return r
	}
	current, e1 := fs.ReadFile(sys, bbrAlgorithm)
	available, e2 := fs.ReadFile(sys, bbrAvailable)
	queue, e3 := fs.ReadFile(sys, bbrQdisc)
	if e1 != nil || e2 != nil || e3 != nil {
		return fail("无法读取 TCP 或队列参数，请检查 Linux 节点的 procfs 可见性")
	}
	r.Current = &spec.BBRParameters{Algorithm: strings.TrimSpace(string(current)), Qdisc: strings.TrimSpace(string(queue))}
	r.Available = strings.Fields(string(available))
	if c.Target != nil && !slices.Contains(r.Available, c.Target.Algorithm) {
		return fail("目标算法不在该节点的可用列表中，未保存方案")
	}
	if err := plugins.CheckReceipt(c, r); err != nil {
		return fail("节点返回的网络参数格式异常")
	}
	return r
}
