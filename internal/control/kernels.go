package control

import (
	"database/sql"
	"errors"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Keep the hot pending index separate from the bounded audit history. All
// updates share the controller's existing single-writer transaction and KV
// schema, including installations backed by external databases.
const (
	kernelQueueKey    = "kernels/v1/queue"
	kernelHistoryKey  = "kernels/v1/history"
	kernelReviewKey   = "kernels/v1/reviews"
	kernelSnapshotTTL = 55 * time.Second
)

func kernelSnapshotKey(id string) string { return "kernels/v1/node/" + id }

type kernelSnapshot struct {
	Inventory spec.KernelInventory `json:"inventory"`
	Seen      time.Time            `json:"seen"`
	Checked   time.Time            `json:"checked"`
	Release   string               `json:"release"`
	Identity  string               `json:"identity"`
}

type kernelJob struct {
	spec.KernelCommand
	Group   string    `json:"group"`
	Status  string    `json:"status"`
	Error   string    `json:"error,omitempty"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
}

// Store host identity separately from the public job. Never transfer approval
// to a replacement host reusing the same catalog ID.
type kernelWork struct {
	Job      kernelJob `json:"job"`
	Identity string    `json:"identity"`
}

type kernelQueue map[string]kernelWork

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /kernels", s.listKernels)
		s.adminRoute(mux, "POST /kernels/preview", func(r *http.Request) (any, error) { return s.submitKernels(r, true) })
		s.adminRoute(mux, "POST /kernels/apply", func(r *http.Request) (any, error) { return s.submitKernels(r, false) })
		s.adminRoute(mux, "POST /kernels/{id}/cancel", s.cancelKernel)
		mux.HandleFunc("GET /api/v2/node/kernel-packages/{id}/{name}", s.serveKernelPackage)
	}})
}

func loadKernelData(db persist.DB, key string, dst any) error {
	err := persist.Load(db, key, dst)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func kernelIdentity(db persist.DB, id string) (string, error) {
	var cert string
	if err := db.QueryRow("SELECT cert FROM nodes WHERE id=?", id).Scan(&cert); err != nil {
		return "", err
	}
	leaf, err := parse(cert)
	if err != nil {
		return "", err
	}
	return identity.Fingerprint(leaf), nil
}

func finishKernel(tx *sql.Tx, q kernelQueue, node, state, detail string) error {
	w, ok := q[node]
	if !ok {
		return nil
	}
	job := w.Job
	job.Status, job.Error, job.Updated = state, detail, time.Now().UTC()
	var history []kernelJob
	if err := loadKernelData(tx, kernelHistoryKey, &history); err != nil {
		return err
	}
	history = append([]kernelJob{job}, history...)
	if err := persist.Save(tx, kernelHistoryKey, history[:min(len(history), 128)]); err != nil {
		return err
	}
	delete(q, node)
	if err := persist.Save(tx, kernelQueueKey, q); err != nil {
		return err
	}
	return audit(tx, node, "kernel_"+job.Action+"_"+state, job.ID)
}

func activeKernels(tx *sql.Tx) (kernelQueue, error) {
	q := kernelQueue{}
	if err := loadKernelData(tx, kernelQueueKey, &q); err != nil {
		return nil, err
	}
	for id, w := range q {
		if !time.Now().Before(w.Job.Expires) {
			if err := finishKernel(tx, q, id, "expired", "任务已过期，请刷新本机状态后重新预览"); err != nil {
				return nil, err
			}
		}
	}
	return q, nil
}

func pendingKernels(tx *sql.Tx) (map[string]bool, error) {
	q, err := activeKernels(tx)
	if err != nil {
		return nil, err
	}
	pending := make(map[string]bool, len(q))
	for node := range q {
		pending[node] = true
	}
	return pending, nil
}

var kernelValue = regexp.MustCompile(`^[a-zA-Z0-9_.+-]{0,64}$`)

func validKernelReport(r spec.Report) bool {
	v := r.Kernels
	if v == nil || v.Generation != r.Applied || !kernelValue.MatchString(v.OS) || !kernelValue.MatchString(v.Arch) ||
		len(v.Items) != len(spec.KernelNames()) || len(v.Allowed) > 3 || v.Manifest != "" && !distribution.ValidDigest(v.Manifest) ||
		len(v.Running) > 64 || v.Checked.IsZero() {
		return false
	}
	seen := map[string]bool{}
	for _, grant := range v.Allowed {
		if seen[grant] || grant != "install" && grant != "upgrade" && grant != "remove" {
			return false
		}
		seen[grant] = true
	}
	for _, row := range v.Items {
		if seen[row.Driver] || !slices.Contains(spec.KernelNames(), row.Driver) || row.Active < 0 || row.Active > 100000 ||
			!kernelValue.MatchString(row.Version) || !kernelValue.MatchString(row.Latest) || !kernelValue.MatchString(row.Previous) ||
			!kernelValue.MatchString(row.Reason) || row.Digest != "" && !distribution.ValidDigest(row.Digest) ||
			len(row.Path) > 1024 || row.Path != "" && (!path.IsAbs(row.Path) || strings.ContainsAny(row.Path, "\x00\n\r")) {
			return false
		}
		switch row.State {
		case "ready", "error", "missing", "unavailable", "dependency", "incompatible", "permission", "unsupported":
		default:
			return false
		}
		seen[row.Driver] = true
	}
	if receipt := v.Receipt; receipt != nil {
		if len(receipt.ID) > 64 || receipt.ID == "" || len(receipt.Error) > 512 {
			return false
		}
		switch receipt.State {
		case "succeeded", "failed", "cancelled":
		default:
			return false
		}
	}
	return true
}

func kernelApplied(job kernelJob, r spec.Report) bool {
	if r.Status.Version != job.Release || r.Kernels == nil || r.Kernels.Manifest != job.Manifest ||
		r.Kernels.Arch != job.Arch {
		return false
	}
	for _, target := range job.Targets {
		item, ok := r.Kernels.Find(target.Driver)
		if !ok {
			return false
		}
		switch job.Action {
		case "refresh":
		case "remove":
			if item.Managed {
				return false
			}
		default:
			if item.State != "ready" || !item.Managed || item.Version != target.Version ||
				!slices.Contains(r.Status.Drivers, target.Driver) {
				return false
			}
		}
	}
	return true
}

// Called only inside a verified, non-divergent exchange. A task without its
// matching receipt and freshly observed capability cannot be marked successful.
func (s *Server) kernelExchange(tx *sql.Tx, id string, r spec.Report, reply *spec.Reply) error {
	if !slices.Contains(r.Status.Drivers, spec.KernelFeature) {
		return nil
	}
	reply.Features = append(reply.Features, spec.KernelFeature)
	q := kernelQueue{}
	if err := loadKernelData(tx, kernelQueueKey, &q); err != nil {
		return err
	}
	w, pending := q[id]
	if r.Kernels == nil && !pending {
		return nil
	}
	binding, err := kernelIdentity(tx, id)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if r.Kernels != nil {
		if !validKernelReport(r) {
			return nil
		}
		snap := kernelSnapshot{Inventory: r.Kernels.KernelInventory, Seen: now, Checked: r.Kernels.Checked, Release: r.Status.Version, Identity: binding}
		if err := persist.Save(tx, kernelSnapshotKey(id), snap); err != nil {
			return err
		}
		if ack := r.Kernels.Receipt; ack != nil {
			reply.Kernels = &spec.KernelReply{Ack: ack.ID}
			if !pending || ack.ID != w.Job.ID {
				return nil
			}
		}
	}
	if !pending {
		return nil
	}
	job := &w.Job
	if w.Identity != binding {
		return finishKernel(tx, q, id, "failed", "原节点身份已变化，拒绝继续")
	}
	if !now.Before(job.Expires) {
		return finishKernel(tx, q, id, "expired", "授权已过期，未采纳迟到回执")
	}
	if r.Kernels != nil && r.Kernels.Receipt != nil {
		ack := r.Kernels.Receipt
		outcome, detail := ack.State, ack.Error
		if outcome == "succeeded" && (job.Status == "pending" || detail != "" || !kernelApplied(*job, r)) {
			outcome, detail = "failed", "实际驱动上报与批准的内核任务不符"
		}
		return finishKernel(tx, q, id, outcome, detail)
	}
	if job.Status == "cancelling" {
		reply.Kernels = &spec.KernelReply{Cancel: job.ID}
		return nil
	}
	if reply.Target != nil || reply.Maintenance != nil || r.Status.Update != nil && r.Status.Update.Busy {
		return nil
	}
	if r.Kernels != nil && r.Kernels.Running != "" {
		return nil
	}
	if job.Status == "pending" {
		if r.Status.Version != job.Release || r.Kernels != nil && r.Kernels.Fingerprint() != job.Expected {
			return finishKernel(tx, q, id, "failed", "节点版本、内核状态或操作授权已改变")
		}
		job.Status, job.Updated = "running", now
		q[id] = w
		if err := persist.Save(tx, kernelQueueKey, q); err != nil {
			return err
		}
	}
	reply.Kernels = &spec.KernelReply{Task: &job.KernelCommand}
	return nil
}

func (s *Server) serveKernelPackage(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 {
		http.NotFound(w, r)
		return
	}
	peer := r.TLS.VerifiedChains[0][0]
	id := peer.Subject.CommonName
	name := r.PathValue("name")
	q := kernelQueue{}
	if s.db.Update(func(tx *sql.Tx) error {
		if err := authorized(tx, peer); err != nil {
			return err
		}
		return loadKernelData(tx, kernelQueueKey, &q)
	}) != nil {
		http.NotFound(w, r)
		return
	}
	active := q[id]
	job := active.Job
	if active.Identity != identity.Fingerprint(peer) || job.ID != r.PathValue("id") || job.Status != "running" ||
		!job.NeedsPackage() || !time.Now().Before(job.Expires) ||
		name != distribution.ManifestName && name != distribution.DriverVersionsName && name != "hopaxis-drivers-linux-"+job.Arch+".tar.gz" {
		http.NotFound(w, r)
		return
	}
	f, err := s.openNodePackage(job.Release, job.Manifest, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, name, time.Time{}, f)
}
