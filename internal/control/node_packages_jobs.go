package control

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

type packagePreview struct {
	Scope   string
	Expires time.Time
}

type packageRequest struct {
	Action    string                 `json:"action"`
	Selection distribution.Selection `json:"selection"`
	Version   string                 `json:"version,omitempty"`
	Digest    string                 `json:"digest,omitempty"`
	Review    string                 `json:"review"`
	Approval  string                 `json:"approval,omitempty"`
	Manifest  []byte                 `json:"manifest,omitempty"`
	Files     []distribution.Upload  `json:"files,omitempty"`
}

type packageJob struct {
	ID        string                  `json:"id"`
	Action    string                  `json:"action"`
	Status    string                  `json:"status"`
	Review    string                  `json:"review"`
	Version   string                  `json:"version"`
	Digest    string                  `json:"digest"`
	Selection distribution.Selection  `json:"selection"`
	Created   time.Time               `json:"created"`
	Updated   time.Time               `json:"updated"`
	Progress  distribution.Progress   `json:"progress"`
	Failures  []distribution.Progress `json:"failures,omitempty"`
	Error     string                  `json:"error,omitempty"`
	Uploads   []distribution.Upload   `json:"uploads,omitempty"`
	Reused    int                     `json:"reused"`
}

func (j *packageJob) busy() bool {
	return j != nil && slices.Contains([]string{"queued", "running", "uploading", "cancelling", "publishing"}, j.Status)
}

func (j *packageJob) copy() *packageJob {
	if j == nil {
		return nil
	}
	copy := *j
	copy.Failures = slices.Clone(j.Failures)
	copy.Uploads = slices.Clone(j.Uploads)
	return &copy
}

func (p *nodePackageRuntime) validateJob(req *packageRequest) (*packageJob, error) {
	cfg := p.state.Settings
	if req.Review != p.review() {
		return nil, problem(409, "分发设置已更新，请重新核对")
	}
	if p.state.Job.busy() || p.auto != nil {
		return nil, problem(409, "已有安装包任务正在进行，请等待或取消后重试")
	}
	j := &packageJob{Action: req.Action, Selection: req.Selection, Review: req.Review, Version: cfg.Version, Digest: cfg.Digest, Status: "queued"}
	if req.Action != "verify" && req.Action != "test" && p.cache == nil {
		return nil, problem(409, "控制器未授权写入缓存，请在本机配置 --node-package-dir")
	}
	if req.Action != "import" && (len(req.Manifest) > 0 || len(req.Files) > 0) {
		return nil, problem(422, "该任务不接受上传文件")
	}
	switch req.Action {
	case "clean":
		if !distribution.ValidVersion(req.Version) || !distribution.ValidDigest(req.Digest) {
			return nil, problem(422, "清理须指定缓存版本和清单摘要")
		}
		j.Version, j.Digest = req.Version, req.Digest
	case "verify":
	case "prepare", "test", "import":
		autoPin := req.Action != "import" && p.official && cfg.githubOnly() && cfg.Digest == ""
		if req.Action == "import" {
			if j.Digest == "" {
				j.Digest = p.pins[j.Version]
			}
			if req.Digest != "" && req.Digest != j.Digest && j.Digest != "" {
				return nil, problem(422, "离线包摘要与已核验的版本不一致")
			}
			if j.Digest == "" {
				j.Digest = req.Digest
			}
		}
		if !autoPin && !distribution.ValidDigest(j.Digest) {
			return nil, problem(422, "请先保存独立核对的清单 SHA-256")
		}
		if err := req.Selection.Validate(); err != nil {
			return nil, problem(422, err.Error())
		}
		if req.Action == "import" {
			j.Status = "uploading"
			if err := j.validateUploads(req); err != nil {
				return nil, problem(422, err.Error())
			}
		} else if len(cfg.Mirrors) == 0 && !cfg.AllowOfficial {
			return nil, problem(409, "请在本机和面板配置允许使用的 HTTPS 镜像")
		}
	default:
		return nil, problem(422, "未知的分发操作")
	}
	return j, nil
}

func (j *packageJob) validateUploads(req *packageRequest) error {
	if len(req.Files) == 0 || len(req.Files) > 64 {
		return errors.New("请选择一个 ZIP 包或同版发布文件")
	}
	if len(req.Files) == 1 && req.Files[0].Name == "bundle.zip" {
		u := req.Files[0]
		if len(req.Manifest) != 0 || u.Size < 1 || u.Size > distribution.MaxUpload || u.Offset != 0 {
			return errors.New("ZIP 离线包须小于或等于 4 GiB")
		}
		j.Uploads = []distribution.Upload{u}
		return nil
	}
	meta, err := distribution.ParseManifest(j.Version, j.Digest, req.Manifest)
	if err != nil {
		return err
	}
	names, err := meta.Required(j.Selection)
	if err != nil {
		return err
	}
	files := map[string]distribution.Upload{}
	for _, file := range req.Files {
		if file.Size <= 0 || file.Size > distribution.NodeLimit(file.Name) || file.Offset != 0 || files[file.Name].Name != "" {
			return errors.New("离线文件不在允许范围、大小异常或重名")
		}
		files[file.Name] = file
	}
	for _, name := range names {
		file, ok := files[name]
		if !ok {
			return fmt.Errorf("离线导入缺少 %s", name)
		}
		j.Uploads = append(j.Uploads, file)
	}
	return nil
}

func (p *nodePackageRuntime) signal() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (s *Server) submitPackage(r *http.Request, preview bool) (any, error) {
	var req packageRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	p := &s.nodePackages
	p.mu.Lock()
	defer p.mu.Unlock()
	j, err := p.validateJob(&req)
	if err != nil {
		return nil, err
	}
	approval := req.Approval
	req.Approval = ""
	last := ""
	if p.state.Job != nil {
		last = p.state.Job.ID
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil {
		return nil, problem(403, "分发操作须使用管理员会话")
	}
	scope := packageHash([]any{"node-package", req, last, identity.Hash(cookie.Value)})
	if preview {
		if p.previews == nil {
			p.previews = make(map[string]packagePreview)
		}
		for id, record := range p.previews {
			if time.Now().After(record.Expires) {
				delete(p.previews, id)
			}
		}
		if len(p.previews) >= 128 {
			return nil, problem(429, "预览请求过多，请稍后重试")
		}
		ticket := identity.Random()
		p.previews[ticket] = packagePreview{Scope: scope, Expires: time.Now().Add(10 * time.Minute)}
		return map[string]any{"approval": ticket, "job": j, "settings": p.state.Settings}, nil
	}
	record, ok := p.previews[approval]
	if !ok || record.Scope != scope || !time.Now().Before(record.Expires) {
		return nil, problem(409, "请先预览并核对分发操作，任务或设置可能已改变")
	}
	delete(p.previews, approval)
	j.ID = identity.Random()
	j.Created = time.Now().UTC()
	j.Updated = j.Created
	if j.Action == "import" {
		stage, err := p.cache.Stage(j.Version, j.Digest)
		if err != nil {
			return nil, problem(409, packageError(err))
		}
		defer stage.Close()
		if len(req.Manifest) > 0 {
			if _, err := stage.WriteManifest(req.Manifest); err != nil {
				return nil, problem(422, packageError(err))
			}
		}
	}
	next := p.state
	next.Job = j
	if err := s.savePackageState(next, j.Action, j.ID+" "+j.Version+" "+j.Digest); err != nil {
		return nil, err
	}
	if j.Status == "queued" {
		p.signal()
	}
	return j.copy(), nil
}

func (p *nodePackageRuntime) lookup(r *http.Request) (*packageJob, error) {
	if p.state.Job == nil || p.state.Job.ID != r.PathValue("id") {
		return nil, problem(404, "未找到当前安装包任务，请刷新任务记录")
	}
	return p.state.Job.copy(), nil
}

func (s *Server) packageJobRoute(r *http.Request) (any, error) {
	p := &s.nodePackages
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lookup(r)
}

func (s *Server) cancelPackage(r *http.Request) (any, error) {
	if err := decode(r, &struct{}{}); err != nil {
		return nil, err
	}
	p := &s.nodePackages
	p.mu.Lock()
	defer p.mu.Unlock()
	j, err := p.lookup(r)
	if err != nil {
		return nil, err
	}
	if !j.busy() || j.Status == "publishing" {
		return nil, problem(409, "任务已完成或正在提交，请刷新结果")
	}
	j.Status = "cancelled"
	if p.cancel != nil {
		j.Status = "cancelling"
	}
	j.Updated = time.Now().UTC()
	next := p.state
	next.Job = j
	if err := s.savePackageState(next, "cancel", j.ID); err != nil {
		return nil, err
	}
	if p.cancel != nil {
		p.cancel()
	}
	return j.copy(), nil
}

func (s *Server) retryPackage(r *http.Request) (any, error) {
	if err := decode(r, &struct{}{}); err != nil {
		return nil, err
	}
	p := &s.nodePackages
	p.mu.Lock()
	defer p.mu.Unlock()
	j, err := p.lookup(r)
	if err != nil {
		return nil, err
	}
	if p.auto != nil || !slices.Contains([]string{"failed", "interrupted", "cancelled"}, j.Status) || j.Review != p.review() || j.Action == "clean" {
		return nil, problem(409, "任务或设置已改变，请重新预览操作")
	}
	j.Status = "queued"
	j.Updated = time.Now().UTC()
	j.Error = ""
	j.Failures = nil
	j.Progress = distribution.Progress{}
	j.Reused = 0
	if j.Action == "import" {
		if p.cache == nil {
			return nil, problem(409, "缓存未启用")
		}
		stage, err := p.cache.Stage(j.Version, j.Digest)
		if err != nil {
			return nil, problem(409, packageError(err))
		}
		defer stage.Close()
		for i, file := range j.Uploads {
			offset := stage.UploadOffset(file.Name)
			if offset > file.Size {
				offset = 0
			}
			j.Uploads[i].Offset = offset
			if offset != file.Size {
				j.Status = "uploading"
			}
		}
	}
	next := p.state
	next.Job = j
	if err := s.savePackageState(next, "retry", j.ID); err != nil {
		return nil, err
	}
	if j.Status == "queued" {
		p.signal()
	}
	return j.copy(), nil
}

func (s *Server) uploadPackage(r *http.Request) (any, error) {
	var req struct {
		Name   string `json:"name"`
		Offset int64  `json:"offset"`
		Data   []byte `json:"data"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	p := &s.nodePackages
	p.mu.Lock()
	defer p.mu.Unlock()
	j, err := p.lookup(r)
	if err != nil {
		return nil, err
	}
	if j.Status != "uploading" || j.Review != p.review() || p.cache == nil {
		return nil, problem(409, "任务当前不接受分片，请刷新")
	}
	idx := slices.IndexFunc(j.Uploads, func(u distribution.Upload) bool { return u.Name == req.Name })
	if idx == -1 || j.Uploads[idx].Offset != req.Offset {
		return nil, problem(409, "文件或续传位置与任务不符")
	}
	stage, err := p.cache.Stage(j.Version, j.Digest)
	if err != nil {
		return nil, problem(409, packageError(err))
	}
	defer stage.Close()
	offset, err := stage.UploadChunk(req.Name, req.Offset, req.Data, j.Uploads[idx].Size)
	if err != nil {
		return nil, problem(422, packageError(err))
	}
	j.Uploads[idx].Offset = offset
	j.Updated = time.Now().UTC()
	j.Progress = distribution.Progress{File: req.Name, Bytes: offset, Total: j.Uploads[idx].Size}
	if !slices.ContainsFunc(j.Uploads, func(u distribution.Upload) bool { return u.Size != u.Offset }) {
		j.Status = "queued"
	}
	next := p.state
	next.Job = j
	if offset == j.Uploads[idx].Size {
		if err := s.savePackageState(next, "", ""); err != nil {
			return nil, err
		}
	} else {
		p.state = next
	}
	if j.Status == "queued" {
		p.signal()
	}
	return j.copy(), nil
}

func packageError(err error) string {
	var path *os.PathError
	var link *os.LinkError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "下载或校验超时，请检查镜像并重试"
	case errors.Is(err, context.Canceled):
		return "任务已取消"
	case errors.As(err, &path), errors.As(err, &link), errors.Is(err, os.ErrPermission), errors.Is(err, os.ErrNotExist):
		return "缓存读写失败，请在本机检查权限、目录和可用空间"
	default:
		return err.Error()
	}
}

func (s *Server) packageWorker(ctx context.Context) {
	p := &s.nodePackages
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
		}
		p.mu.Lock()
		j := p.state.Job.copy()
		if j == nil || j.Status != "queued" || ctx.Err() != nil {
			p.mu.Unlock()
			continue
		}
		j.Status = "running"
		j.Updated = time.Now().UTC()
		next := p.state
		next.Job = j
		if err := s.savePackageState(next, "", ""); err != nil {
			p.state.Job.Status = "failed"
			p.state.Job.Error = "保存任务失败，请检查控制器数据库"
			p.mu.Unlock()
			continue
		}
		jobCtx, cancel := context.WithTimeout(ctx, 30*time.Minute)
		p.cancel = cancel
		cfg := p.state.Settings
		job := j.copy()
		p.mu.Unlock()
		checks, err := s.runPackageJob(jobCtx, job, cfg)
		cancel()
		p.mu.Lock()
		p.cancel = nil
		next = p.state
		j = next.Job.copy()
		j.Updated = time.Now().UTC()
		switch {
		case j.Status == "cancelling":
			j.Status = "cancelled"
		case ctx.Err() != nil && err != nil:
			j.Status = "interrupted"
			j.Error = "控制器已停止，请重新核对后重试"
		case err != nil:
			j.Status = "failed"
			j.Error = packageError(err)
		default:
			j.Status = "succeeded"
			if next.Settings.Digest == "" && ((j.Action == "prepare" || j.Action == "test") && next.Settings.githubOnly() ||
				j.Action == "import" && next.Settings.MirrorOnly) {
				next.Settings.Digest = j.Digest
			}
		}
		if checks != nil && j.Status != "cancelled" && j.Status != "interrupted" {
			next.Checks = checks
		}
		next.Job = j
		if err := s.savePackageState(next, j.Status, j.ID+" "+j.Action+" "+j.Version+" "+j.Digest); err != nil {
			p.state.Job.Status = "failed"
			p.state.Job.Error = "无法保存任务结果，请重新核验缓存并检查数据库"
		}
		p.mu.Unlock()
	}
}

func (s *Server) bindPackageDigest(ctx context.Context, j *packageJob, digest string) error {
	p := &s.nodePackages
	p.mu.Lock()
	defer p.mu.Unlock()
	next := p.state
	if ctx.Err() != nil || next.Job == nil || next.Job.ID != j.ID || next.Job.Status != "running" ||
		next.Job.Digest != "" || p.review() != j.Review || !p.official || !next.Settings.githubOnly() ||
		next.Settings.Version != j.Version || !distribution.ValidDigest(digest) {
		return errors.New("任务或下载授权已改变，未绑定清单摘要")
	}
	// Never leave a conflicting pin in a retryable job. The trust decision
	// must precede both durable writes, including when the worker restarts.
	if known := p.trusted[j.Version]; known != "" && known != digest {
		return errors.New("官方发布清单与本机记录冲突")
	}
	next.Job = next.Job.copy()
	next.Job.Digest = digest
	if err := s.savePackageState(next, "pin", j.ID+" "+j.Version+" "+digest); err != nil {
		return err
	}
	if err := s.cacheOfficialPinLocked(j.Version, digest); err != nil {
		return err
	}
	j.Digest = digest
	return nil
}

func (s *Server) runPackageJob(ctx context.Context, j *packageJob, cfg packageSettings) ([]packageSource, error) {
	p := &s.nodePackages
	report := func(event distribution.Progress) {
		p.mu.Lock()
		defer p.mu.Unlock()
		current := p.state.Job
		current.Progress = event
		current.Updated = time.Now().UTC()
		if event.Reused {
			current.Reused++
		}
		if event.Error != "" && len(current.Failures) < 16 {
			current.Failures = append(current.Failures, event)
		}
	}
	var fetcher *distribution.Fetcher
	if j.Action == "test" || j.Action == "prepare" {
		var err error
		if cfg.Digest == "" && p.official && cfg.githubOnly() {
			// Resolve only after approval. Preserve the first valid pin for
			// retries, even after a transfer interrupted by a restart.
			if j.Digest == "" {
				report(distribution.Progress{File: cfg.Version + ".sha256"})
				digest, err := distribution.OfficialDigest(ctx, cfg.Version)
				if err != nil {
					return nil, err
				}
				if err := s.bindPackageDigest(ctx, j, digest); err != nil {
					return nil, err
				}
			}
			cfg.Digest = j.Digest
		}
		fetcher, err = distribution.NewFetcher(p.allowed, cfg.Mirrors, p.official && cfg.AllowOfficial && !cfg.MirrorOnly, cfg.Version, cfg.Digest, report)
		if err != nil {
			return nil, err
		}
		defer fetcher.Close()
	}
	switch j.Action {
	case "test":
		bases := slices.Clone(cfg.Mirrors)
		if cfg.AllowOfficial {
			bases = append(bases, distribution.Official)
		}
		results := []packageSource{}
		good := 0
		for _, base := range bases {
			source := packageSource{URL: base, Allowed: true}
			release, err := fetcher.Probe(ctx, base, j.Selection)
			source.Checked = time.Now().UTC()
			if err != nil {
				source.Error = packageError(err)
				report(distribution.Progress{URL: base, Error: source.Error})
			} else {
				source.Release = &release
				good++
			}
			results = append(results, source)
			if ctx.Err() != nil {
				return results, ctx.Err()
			}
		}
		if good == 0 {
			return results, errors.New("未找到完整且通过校验的镜像，请检查各源的检测结果")
		}
		return results, nil
	case "verify":
		p.inventory.Reset()
		view := s.packageView()
		if len(view.Warnings) > 0 {
			return nil, errors.New(view.Warnings[0])
		}
		for _, release := range view.Releases {
			if release.Kind != "remote" && len(release.Native)+len(release.Docker) > 0 {
				return nil, nil
			}
		}
		return nil, errors.New("未发现完整的本地安装包，请查看缺失文件并重新准备")
	}
	if p.cache == nil {
		return nil, errors.New("未启用节点安装包缓存")
	}
	var stage *distribution.Stage
	if j.Action != "clean" {
		var err error
		stage, err = p.cache.Stage(j.Version, j.Digest)
		if err != nil {
			return nil, err
		}
		defer stage.Close()
		if j.Action == "prepare" {
			if err := fetcher.Prefetch(ctx, stage, j.Selection); err != nil {
				return nil, err
			}
		} else if len(j.Uploads) == 1 && j.Uploads[0].Name == "bundle.zip" {
			if err := stage.ImportZIP(ctx, j.Selection, func(name string, n int64) { report(distribution.Progress{File: name, Bytes: n, Total: n}) }); err != nil {
				return nil, err
			}
		}
	}
	// Stop before publication if a transition owns the write gate. During
	// the drain window the flags below continue to fence new publications.
	if !s.handoff.gate.TryRLock() {
		return nil, errors.New("控制器正在切换，未提交安装包，请稍后再试")
	}
	defer s.handoff.gate.RUnlock()
	p.mu.Lock()
	if err := ctx.Err(); err != nil {
		p.mu.Unlock()
		return nil, err
	}
	if s.handoff.stopped || s.updates.draining || p.review() != j.Review {
		p.mu.Unlock()
		return nil, errors.New("控制器或授权范围已改变，请重新预览")
	}
	p.state.Job.Status = "publishing"
	p.mu.Unlock()
	if j.Action == "clean" {
		return nil, p.cache.Clean(j.Version, j.Digest)
	}
	return nil, stage.Publish(j.Selection)
}
