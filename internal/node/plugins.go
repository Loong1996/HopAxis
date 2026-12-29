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
	status.Drivers = append(status.Drivers, spec.PluginFeature)
	if len(status.Drivers) < spec.MaxNodeCapabilities && bbrAuthorized() {
		if root, err := os.OpenRoot("/proc/sys"); err == nil {
			if bbrWritable(root) {
				status.Drivers = append(status.Drivers, spec.PluginBBRWrite)
			}
			root.Close()
		}
	}
	if !slices.Contains(n.features, spec.PluginFeature) {
		return nil
	}
	var r spec.PluginReceipt
	if persist.Load(n.db, pluginReceiptKey, &r) != nil || r.ID == "" {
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
	if plugins.IsWrite(c.Action) {
		if !bbrAuthorized() {
			return n.bbrFailure(c.ID, "节点未设置 HOPAXIS_ALLOW_BBR=1 或不是 Linux，保持只读")
		}
		root, err := os.OpenRoot("/proc/sys")
		if err != nil {
			return n.bbrFailure(c.ID, "节点无法访问系统参数，保持只读")
		}
		defer root.Close()
		return n.executeBBR(*c, newBBRProc(root))
	}
	r := inspectPlugin(os.DirFS("/proc/sys"), *c)
	if c.IncludeBackup && r.Current != nil {
		j, err := n.loadBBR()
		if err != nil {
			return n.bbrFailure(c.ID, "无法读取本机 BBR 恢复记录")
		}
		r.Original = j.Original
		r.Recovery = j.Pending != ""
	}
	return persist.Save(n.db, pluginReceiptKey, r)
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
