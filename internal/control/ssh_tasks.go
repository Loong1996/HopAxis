package control

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/sshinstall"
)

const (
	sshLedgerKey = "ssh/installs/v1"
	sshActiveKey = "ssh/pending/v1"
)

type sshStep struct {
	Stage string    `json:"stage"`
	At    time.Time `json:"at"`
}
type sshTask struct {
	KernelActions string    `json:"kernel_actions,omitempty"`
	RelayFront    bool      `json:"relay_front,omitempty"`
	ID            string    `json:"id"`
	Node          string    `json:"node"`
	Target        string    `json:"target"`
	Mode          string    `json:"mode"`
	Version       string    `json:"version"`
	Digest        string    `json:"digest"`
	Drivers       bool      `json:"drivers"`
	Status        string    `json:"status"`
	Error         string    `json:"error,omitempty"`
	Created       time.Time `json:"created"`
	Updated       time.Time `json:"updated"`
	Steps         []sshStep `json:"steps"`
}

func (t *sshTask) active() bool {
	switch t.Status {
	case "queued", "running", "verifying", "cancelling":
		return true
	}
	return false
}
func (t *sshTask) record(status, step string) {
	t.Status = status
	t.Updated = time.Now().UTC()
	if len(t.Steps) == 0 || t.Steps[len(t.Steps)-1].Stage != step {
		t.Steps = append(t.Steps, sshStep{Stage: step, At: t.Updated})
		if len(t.Steps) > 24 {
			t.Steps = t.Steps[len(t.Steps)-24:]
		}
	}
}

// Private fields are irreversible correlation hashes or a public node key.
// No job stores a login, a proxy URL or the actual registration token.
type sshStored struct {
	sshTask
	Batch, Request, HostID, IssueHash, NodeKey string
}
type sshTasks []sshStored

func loadSSHTasks(db persist.DB) (sshTasks, error) {
	var items sshTasks
	e := persist.Load(db, sshLedgerKey, &items)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return items, e
}
func (items sshTasks) get(id string) *sshStored {
	for i := range items {
		if items[i].ID == id {
			return &items[i]
		}
	}
	return nil
}
func (items sshTasks) public() []sshTask {
	out := make([]sshTask, 0, len(items))
	for _, v := range items {
		out = append(out, v.sshTask)
	}
	return out
}
func (items sshTasks) save(tx *sql.Tx) error {
	keep := items[:0]
	active := map[string]string{}
	for _, v := range items {
		if v.active() {
			active[v.Node] = v.ID
		} else if len(keep) >= 240 {
			continue
		}
		keep = append(keep, v)
	}
	if err := persist.Save(tx, sshLedgerKey, keep); err != nil {
		return err
	}
	return persist.Save(tx, sshActiveKey, active)
}
func pendingSSH(db persist.DB) (map[string]string, error) {
	var index map[string]string
	err := persist.Load(db, sshActiveKey, &index)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return index, err
}
func requireNoSSH(tx *sql.Tx, id string) error {
	idx, e := pendingSSH(tx)
	if e != nil {
		return e
	}
	if idx[id] != "" {
		return problem(409, "该节点正在通过 SSH 接入，请等待完成或先取消接入任务")
	}
	return nil
}
func sshBatch(session, review string) string {
	return identity.Hash("ssh-deploy/" + session + "/" + review)
}

type sshWork struct {
	ctx         context.Context
	id          string
	check       sshReview
	item        sshItem
	credentials sshinstall.Credentials
	proxy       string
}

func (q sshApproval) scope() string {
	// Bind a replay to the same selection. Never include private keys or
	// authentication material in the persisted deduplication record.
	groups := make([]string, 0, len(q.Rows))
	for _, row := range q.Rows {
		groups = append(groups, packageHash([]string{row.Node, identity.Hash(row.Proxy)}))
	}
	slices.Sort(groups)
	return packageHash([]any{q.AllowLocal, q.RelaySetup, groups})
}

func (s *Server) applySSH(r *http.Request) (any, error) {
	var q sshApproval
	if err := decode(r, &q); err != nil {
		return nil, err
	}
	if !q.Confirm || len(q.Rows) < 1 || len(q.Rows) > 32 || len(q.Review) > 80 || q.Review == "" {
		return nil, problem(422, "请核对通过预检的主机、版本、指纹和安装影响")
	}
	policy, e := s.sshPolicy()
	if e != nil {
		return nil, e
	}
	sess := sshSession(r)
	batch := sshBatch(sess, q.Review)
	requestScope := q.scope()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !time.Now().Before(s.sessions[sess]) {
		return nil, problem(401, "登录已过期")
	}
	check, ok := s.remote.checks[q.Review]
	if !ok {
		items, err := loadSSHTasks(s.db)
		if err != nil {
			return nil, err
		}
		var previous []sshTask
		for _, item := range items {
			if item.Batch == batch {
				if !identity.Matches(item.Request, requestScope) {
					return nil, problem(409, "此确认已用于另一组部署目标，请重新预检")
				}
				previous = append(previous, item.sshTask)
			}
		}
		if len(previous) > 0 {
			return map[string]any{"tasks": previous}, nil
		}
	}
	if !ok || check.session != sess || !time.Now().Before(check.Expires) || check.scope != packageHash(policy) || check.Fingerprint != s.fingerprint {
		return nil, problem(409, "预检已过期、会话或授权已变更，请重新测试")
	}
	if len(q.Rows)+len(s.remote.live) > cap(s.remote.queue) {
		return nil, problem(429, "安装队列已满，请稍后确认")
	}
	if s.remote.context == nil || s.remote.context.Err() != nil {
		return nil, problem(503, "控制器正在停止")
	}
	var queue []sshWork
	var result []sshTask
	err := s.db.Update(func(tx *sql.Tx) error {
		d, err := active(tx)
		if err != nil {
			return err
		}
		if d.Job.ID != "" {
			return problem(409, "请等待当前线路作业结束后再安装")
		}
		busy, err := pendingMaintenance(tx)
		if err != nil {
			return err
		}
		tasks, err := loadSSHTasks(tx)
		if err != nil {
			return err
		}
		hosts := map[string]bool{}
		for _, t := range tasks {
			if t.active() {
				hosts[t.HostID] = true
			}
		}
		for _, row := range q.Rows {
			n := slices.IndexFunc(check.Rows, func(i sshItem) bool { return row.Node == i.Node && i.Error == "" })
			if n < 0 {
				return problem(409, "仅能部署本次确认且通过预检的主机")
			}
			i := check.Rows[n]
			g, found := policy.Match(i.Target)
			if !found || !row.Credentials.Valid(g.Jump != "") || !identity.Matches(identity.Hash(row.Proxy), i.proxyHash) {
				return problem(422, "请补齐验证凭据；更改代理须重新预检")
			}
			if !g.Allows(i.KernelActions, i.RelayFront) || !q.AllowLocal && (i.KernelActions != "" || i.RelayFront) {
				return problem(422, "须单独确认新节点持续启用的管理权限")
			}
			if i.RelaySetup && !q.RelaySetup {
				return problem(422, "须单独授权反向管理通道和受限 SSH 账号")
			}
			hid := identity.Hash(g.Fingerprint)
			if busy[i.Node] || hosts[hid] {
				return problem(409, "目标主机或节点重复或已有未结束的任务")
			}
			if _, err := s.sshBinding(tx, &i, g, false); err != nil {
				return err
			}
			busy[i.Node] = true
			hosts[hid] = true
			t := sshTask{ID: identity.Random(), KernelActions: i.KernelActions, RelayFront: i.RelayFront, Node: i.Node, Target: i.Target, Mode: i.Mode, Version: check.Version, Digest: check.Digest,
				Drivers: i.Drivers, Created: time.Now().UTC()}
			t.record("queued", "queued")
			tasks = append(sshTasks{{sshTask: t, HostID: hid, Batch: batch, Request: requestScope}}, tasks...)
			result = append(result, t)
			queue = append(queue, sshWork{id: t.ID, check: check, item: i, credentials: row.Credentials, proxy: row.Proxy})
			if err := audit(tx, "admin", "ssh_install", i.Node+"/"+t.ID); err != nil {
				return err
			}
		}
		return tasks.save(tx)
	})
	if err != nil {
		return nil, err
	}
	delete(s.remote.checks, q.Review)
	for _, work := range queue {
		work.ctx, s.remote.live[work.id] = context.WithCancel(s.remote.context)
		s.remote.queue <- work
	}
	return map[string]any{"tasks": result}, nil
}

func (s *Server) cancelSSH(r *http.Request) (any, error) {
	var q struct {
		Node string `json:"node"`
	}
	if err := decode(r, &q); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	var result sshTask
	err := s.db.Update(func(tx *sql.Tx) error {
		tasks, err := loadSSHTasks(tx)
		if err != nil {
			return err
		}
		t := tasks.get(id)
		if t == nil || t.Node != q.Node {
			return problem(404, "未找到对应的安装任务")
		}
		if t.active() && t.Status != "cancelling" {
			t.record("cancelling", "cancelling")
			if err := audit(tx, "admin", "ssh_cancel", t.Node+"/"+t.ID); err != nil {
				return err
			}
			if err := tasks.save(tx); err != nil {
				return err
			}
		}
		result = t.sshTask
		return nil
	})
	if err == nil {
		if cancel := s.remote.live[id]; cancel != nil {
			cancel()
		}
	}
	return result, err
}

func (s *Server) editSSH(id string, change func(*sql.Tx, *sshStored) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Update(func(tx *sql.Tx) error {
		tasks, err := loadSSHTasks(tx)
		if err != nil {
			return err
		}
		task := tasks.get(id)
		if task == nil || !task.active() || task.Status == "cancelling" {
			return problem(409, "任务已取消或结束")
		}
		if err := change(tx, task); err != nil {
			return err
		}
		return tasks.save(tx)
	})
}

// The token is created only once the newly started Node requests it. SSH
// transfers, driver installation and image loading cannot consume its TTL.
func (s *Server) issueSSH(w sshWork, g sshinstall.Grant) (string, error) {
	token := identity.Random()
	err := s.editSSH(w.id, func(tx *sql.Tx, t *sshStored) error {
		if t.IssueHash != "" || w.ctx.Err() != nil {
			return problem(409, "当前任务已经签发凭据或已取消")
		}
		if _, e := s.sshBinding(tx, &w.item, g, false); e != nil {
			return e
		}
		t.IssueHash = identity.Hash(token)
		if _, err := tx.Exec("INSERT INTO nodes(id,token,expires) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET token=excluded.token,expires=excluded.expires", t.Node, t.IssueHash, time.Now().Add(10*time.Minute).Unix()); err != nil {
			return err
		}
		t.record("verifying", "credential")
		return audit(tx, "admin", "ssh_enroll_token", t.Node+"/"+w.id)
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// Bind the exact CSR key in the same transaction as enrollment. A late
// heartbeat from a different installation can never complete this job.
func bindSSHKey(tx *sql.Tx, id, digest, cert string) error {
	index, e := pendingSSH(tx)
	if e != nil || index[id] == "" {
		return e
	}
	items, e := loadSSHTasks(tx)
	if e != nil {
		return e
	}
	task := items.get(index[id])
	if task == nil || task.Status != "verifying" || !identity.Matches(task.IssueHash, digest) {
		return problem(403, "当前接入任务未授权此凭据")
	}
	leaf, e := parse(cert)
	if e != nil {
		return e
	}
	task.NodeKey = identity.Fingerprint(leaf)
	task.IssueHash = ""
	task.record("verifying", "registered")
	return items.save(tx)
}
