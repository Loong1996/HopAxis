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

const (
	bbrAlgorithm  = "net/ipv4/tcp_congestion_control"
	bbrAvailable  = "net/ipv4/tcp_available_congestion_control"
	bbrQdisc      = "net/core/default_qdisc"
	bbrJournalKey = "plugin.bbr.journal"
)

func bbrAuthorized() bool {
	return runtime.GOOS == "linux" && os.Getenv("HOPAXIS_ALLOW_BBR") == "1"
}

// Opening without O_TRUNC checks both permissions before either value changes.
func bbrWritable(root *os.Root) bool {
	for _, path := range []string{bbrAlgorithm, bbrQdisc} {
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

type bbrProc struct {
	fs.FS
	writable func() bool
	set      func(string, string) error
}

func newBBRProc(root *os.Root) bbrProc {
	return bbrProc{FS: root.FS(), writable: func() bool { return bbrWritable(root) }, set: func(path, value string) error {
		switch path {
		case bbrAlgorithm:
			if !plugins.ValidAlgorithm(value) {
				return errors.New("未知算法")
			}
			data, err := root.ReadFile(bbrAvailable)
			if err != nil || !slices.Contains(strings.Fields(string(data)), value) {
				return errors.New("算法未加载")
			}
		case bbrQdisc:
			if !plugins.ValidQdisc(value) {
				return errors.New("未知队列")
			}
		default:
			return errors.New("不支持的参数")
		}
		f, err := root.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0)
		if err != nil {
			return err
		}
		_, err = f.WriteString(value + "\n")
		return errors.Join(err, f.Close())
	}}
}

// Capture the baseline once across consecutive changes. Pending is persisted
// before the first write. A restart never replays an interrupted mutation.
type bbrJournal struct {
	Original  *spec.BBRParameters
	Pending   string
	Completed []bbrResult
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
	if j.Original != nil && !plugins.ValidBBR(*j.Original) || j.Original == nil && j.Pending != "" {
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

// Never overwrite an unrelated new value while compensating a failed change.
func (p bbrProc) compensate(before, target spec.BBRParameters) bool {
	for _, k := range []struct{ path, old, next string }{
		{bbrAlgorithm, before.Algorithm, target.Algorithm},
		{bbrQdisc, before.Qdisc, target.Qdisc},
	} {
		if k.old == k.next {
			continue
		}
		b, err := fs.ReadFile(p.FS, k.path)
		if err == nil && strings.TrimSpace(string(b)) == k.next {
			_ = p.set(k.path, k.old)
		}
	}
	check := p.inspect("rollback")
	return check.Current != nil && *check.Current == before
}

func (n *Node) executeBBR(c spec.PluginCommand, p bbrProc) error {
	fail := func(msg string) error { return n.bbrFailure(c.ID, msg) }
	now := time.Now()
	if c.Node != n.o.ID || c.ID == "" || !now.Before(c.Expires) || c.Expires.After(now.Add(5*time.Minute)) || !plugins.ValidApproval(c) {
		return fail("缺少有效确认，或节点、参数、时限不匹配")
	}
	if os.Getenv("HOPAXIS_ALLOW_BBR") != "1" || !p.writable() {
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
	if c.Action == spec.PluginRestore {
		if j.Original == nil || target != *j.Original {
			return fail("本机无匹配的原参数，请重新检查")
		}
	} else if j.Pending != "" {
		return fail("上次操作中断，请先检查并恢复原参数")
	}
	if j.Pending == c.ID {
		return fail("上次操作中断，请重新检查并确认恢复")
	}
	snapshot := p.inspect(c.ID)
	if snapshot.Error != "" {
		return fail(snapshot.Error)
	}
	before := *snapshot.Current
	if before != c.Approval.Expected {
		return fail("当前参数已变化，请重新检查并确认")
	}
	if !slices.Contains(snapshot.Available, before.Algorithm) || !slices.Contains(snapshot.Available, target.Algorithm) ||
		(j.Original != nil && !slices.Contains(snapshot.Available, j.Original.Algorithm)) {
		return fail("目标或恢复算法未加载，未修改参数")
	}
	if c.Action == spec.PluginApply && before == target {
		return fail("目标值已生效，无需重复应用")
	}

	prior := j
	if j.Original == nil {
		j.Original = &before
	}
	j.Pending = c.ID
	if err = persist.Save(n.db, bbrJournalKey, j); err != nil {
		return fail("无法持久记录原参数，已拒绝变更")
	}

	// Recheck after the durable commit. Do not overwrite a manual change
	// that happened during the disk sync, or a compensating value we never set.
	latest := p.inspect(c.ID)
	if latest.Current == nil || *latest.Current != before || !time.Now().Before(c.Expires) {
		return n.finishBBR(prior, c, spec.PluginReceipt{ID: c.ID, Error: "参数发生变化或任务过期，未写入，请重新检查"})
	}
	attempted := before
	if before.Qdisc != target.Qdisc {
		attempted.Qdisc = target.Qdisc
		err = p.set(bbrQdisc, target.Qdisc)
	}
	if err == nil && before.Algorithm != target.Algorithm {
		attempted.Algorithm = target.Algorithm
		err = p.set(bbrAlgorithm, target.Algorithm)
	}
	after := p.inspect(c.ID)
	if err == nil && after.Current != nil && *after.Current == target {
		finished := j
		finished.Pending = ""
		if c.Action == spec.PluginRestore {
			finished.Original = nil
		}
		after.Original = finished.Original
		if plugins.CheckReceipt(c, after) == nil && n.finishBBR(finished, c, after) == nil {
			return nil
		}
	}
	// A failed commit of the result is a failed change too.
	failure := spec.PluginReceipt{ID: c.ID, Error: "变更未完成，已回退并核对本次操作前的参数"}
	if !p.compensate(before, attempted) {
		failure.Error = "变更失败，补偿未能确认。原参数已保留，请立即检查并恢复"
		prior = j
	}
	return n.finishBBR(prior, c, failure)
}
