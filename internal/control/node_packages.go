package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
	releasepins "github.com/Loong1996/HopAxis/v2/scripts/release-pins"
	"golang.org/x/mod/semver"
)

const nodePackagesKey = "node-packages/v1"

type nodePackageRuntime struct {
	mu           sync.Mutex
	auto         *upgradeFlight
	trusted      map[string]string
	resolvePin   func(context.Context, string) (string, error)
	allowed      []string
	official     bool
	panelVersion string
	pins         map[string]string
	cache        *distribution.Cache
	cacheWarning string
	inventory    distribution.Inventory
	state        packageState
	wake         chan struct{}
	cancel       context.CancelFunc
	previews     map[string]packagePreview
}

type packageSettings struct {
	FollowPanel   bool     `json:"follow_panel,omitempty"`
	Version       string   `json:"version"`
	Digest        string   `json:"digest"`
	Mirrors       []string `json:"mirrors"`
	PublicURL     string   `json:"public_url"`
	MirrorOnly    bool     `json:"mirror_only"`
	AllowOfficial bool     `json:"allow_official"`
	PreferMirrors bool     `json:"prefer_mirrors"`
}

type packageSource struct {
	URL     string                    `json:"url"`
	Allowed bool                      `json:"allowed"`
	Checked time.Time                 `json:"checked,omitempty"`
	Error   string                    `json:"error,omitempty"`
	Release *distribution.NodeRelease `json:"release,omitempty"`
}

type packageState struct {
	Revision int64           `json:"revision"`
	Settings packageSettings `json:"settings"`
	Checks   []packageSource `json:"checks"`
	Job      *packageJob     `json:"job,omitempty"`
}

type packageRelease struct {
	distribution.NodeRelease
	Kind          string   `json:"kind"`
	Mirrors       []string `json:"mirrors"`
	AllowOfficial bool     `json:"allow_official"`
}

type packageView struct {
	PanelVersion string                   `json:"panel_version"`
	Following    bool                     `json:"following"`
	KnownPins    map[string]string        `json:"known_pins"`
	Settings     packageSettings          `json:"settings"`
	Review       string                   `json:"review"`
	Sources      []packageSource          `json:"sources"`
	Releases     []packageRelease         `json:"releases"`
	Capabilities map[string]bool          `json:"capabilities"`
	Cache        []distribution.CacheItem `json:"cache"`
	Job          *packageJob              `json:"job,omitempty"`
	Warnings     []string                 `json:"warnings"`
}

func init() {
	register(module{Routes: (*Server).nodePackageRoutes, Run: func(ctx context.Context, s *Server) { s.packageWorker(ctx) }})
}

func packageHash(v any) string {
	data, _ := json.Marshal(v)
	return identity.Hash(string(data))
}

func (p *nodePackageRuntime) review() string {
	return packageHash([]any{p.state.Revision, p.state.Settings, p.allowed, p.official, p.cache != nil, p.panelVersion, p.pins[p.state.Settings.Version]})
}

func (s *Server) savePackageState(state packageState, action, object string) error {
	err := s.db.Update(func(tx *sql.Tx) error {
		if err := persist.Save(tx, nodePackagesKey, state); err != nil {
			return err
		}
		if action != "" {
			return audit(tx, "admin", "node_package_"+action, object)
		}
		return nil
	})
	if err == nil {
		s.nodePackages.state = state
	}
	return err
}

func packageOrigin(address string) string {
	base, err := distribution.MirrorURL(address)
	if err != nil {
		return ""
	}
	u, _ := url.Parse(base)
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || net.ParseIP(host).IsLoopback() || net.ParseIP(host).IsUnspecified() {
		return ""
	}
	return base
}

func (s *Server) initNodePackages() error {
	p := &s.nodePackages
	p.wake = make(chan struct{}, 1)
	p.trusted = releasepins.Known()
	p.resolvePin = distribution.OfficialDigest
	var prior map[string]string
	if err := tgLoad(s.db, autoPinsKey, &prior); err != nil {
		return err
	}
	for version, pin := range prior {
		if p.trusted[version] == "" && updatecenter.ValidVersion(version) && distribution.ValidDigest(pin) {
			p.trusted[version] = pin
		}
	}
	var err error
	p.allowed, err = distribution.AllowedMirrors(s.options.NodePackageSources)
	if err != nil {
		return err
	}
	version := s.options.Version
	if strings.HasPrefix(version, "2.") {
		version = "v" + version
	}
	if !distribution.ValidVersion(version) {
		version = "dev"
	}
	// A stock release can offer GitHub on user action without granting the
	// separate native component loader any new network access. Keep explicit
	// sources and offline deployments private unless the host opts in.
	mode := os.Getenv("HOPAXIS_MIRROR_ONLY")
	// The repository publishes independent installer pins from v2.3.0.
	stock := semver.Compare(version, "v2.3.0") >= 0 && len(p.allowed) == 0 && s.options.ReleaseDir == "" &&
		s.options.UpdateDir == "" && os.Getenv("HOPAXIS_MIRRORS") == "" && os.Getenv("HOPAXIS_UPDATE_INDEX") == ""
	p.official = !s.options.DisableOfficialPackages && (mode == "" || mode == "0") && (stock || s.options.AllowOfficialPackages)
	switch dir := s.options.NodePackageDir; dir {
	case "off", "0":
		// A read-only release directory and verified mirrors remain available.
	case "", "auto":
		p.cache, err = distribution.ControllerCache(s.options.DataDir, s.options.ReleaseDir, s.options.UpdateDir, s.options.UpdateBridge)
		if err != nil {
			// An unrelated file at the new reserved name on an older host
			// must neither be served nor block the rest of the controller.
			p.cacheWarning = "自动缓存目录不可用，请检查数据目录下的 .node-packages 或指定独立的 --node-package-dir。"
		}
	default:
		p.cache, err = distribution.NewCache(dir, s.options.DataDir, s.options.ReleaseDir, s.options.UpdateDir, s.options.UpdateBridge)
		if err != nil {
			return err
		}
	}
	pin := strings.ToLower(os.Getenv("HOPAXIS_SUMS_SHA256"))
	if bound := os.Getenv("HOPAXIS_SUMS_VERSION"); bound != "" && bound != version {
		// A Docker upgrade can retain the original installer's environment.
		pin = ""
	}
	direct := stock && p.official
	if pin != "" && !distribution.ValidDigest(pin) {
		pin, direct = "", false
		p.cacheWarning = "本机指定的清单摘要无效。请核对 HOPAXIS_SUMS_SHA256。"
	}
	p.panelVersion = version
	p.pins = releasepins.Known()
	for v, hash := range p.pins {
		if !distribution.ValidDigest(hash) || !updatecenter.ValidVersion(v) {
			return errors.New("内置发布摘要无效")
		}
	}
	if pin != "" {
		p.pins[version] = pin
		// An explicit host pin scoped to this version is independent from browser settings.
		if p.trusted[version] == "" && os.Getenv("HOPAXIS_SUMS_VERSION") == version {
			p.trusted[version] = pin
		}
	}
	if m, ok := s.setting(mirrorSourceID).parsed.(managedMirrors); ok {
		for _, root := range m.urls {
			if !slices.Contains(p.allowed, root) && len(p.allowed) < 8 {
				p.allowed = append(p.allowed, root)
			}
		}
	}
	err = persist.Load(s.db, nodePackagesKey, &p.state)
	if errors.Is(err, sql.ErrNoRows) {
		p.state.Settings = packageSettings{Version: version, Digest: pin, Mirrors: slices.Clone(p.allowed), MirrorOnly: !direct, AllowOfficial: direct}
		return nil
	}
	if err != nil {
		return err
	}
	// Restores and setting changes must never grant network access or
	// automatically resume a transfer with a previous host's permissions.
	cfg := p.state.Settings
	// A follow choice tracks this controller, never "latest". Earlier
	// saved settings remain fixed unless an administrator opts in.
	if cfg.Version != version && p.followsPanel(cfg) {
		cfg.Version, cfg.Digest = version, pin
		p.state.Checks = nil
	}
	cfg.Mirrors = slices.DeleteFunc(slices.Clone(cfg.Mirrors), func(v string) bool { return !slices.Contains(p.allowed, v) })
	if !p.official || cfg.Version == "dev" || cfg.MirrorOnly {
		cfg.AllowOfficial = false
	}
	cfg.MirrorOnly = !cfg.AllowOfficial
	if err := p.validate(&cfg); err != nil {
		return err
	}
	p.state.Settings = cfg
	if j := p.state.Job; j != nil && j.busy() {
		j.Status = "interrupted"
		j.Error = "控制器已重启，未自动继续。请核对源配置后重试，已核验文件可以复用。"
		j.Updated = time.Now().UTC()
		if p.cache != nil && (j.Action == "prepare" || j.Action == "import") && s.completedNodePackage(j) {
			j.Status = "succeeded"
			j.Error = ""
		}
		return s.savePackageState(p.state, j.Status, j.ID)
	}
	return nil
}

func (s *Server) completedNodePackage(j *packageJob) bool {
	p := &s.nodePackages
	releases, _, err := p.cache.List(&p.inventory)
	if err != nil {
		return false
	}
	for _, release := range releases {
		if release.Version == j.Version && release.Digest == j.Digest {
			if _, err := release.Required(j.Selection); err == nil {
				return true
			}
		}
	}
	return false
}

func (p *nodePackageRuntime) followsPanel(cfg packageSettings) bool {
	return cfg.FollowPanel || p.state.Revision == 0 && len(cfg.Mirrors) == 0 && (cfg.githubOnly() || cfg.Digest == "")
}

func (cfg packageSettings) githubOnly() bool {
	return cfg.AllowOfficial && !cfg.MirrorOnly && len(cfg.Mirrors) == 0 && cfg.Version != "dev"
}

func (p *nodePackageRuntime) validate(cfg *packageSettings) error {
	cfg.Digest = strings.ToLower(strings.TrimSpace(cfg.Digest))
	if !distribution.ValidVersion(cfg.Version) || (cfg.Digest != "" && !distribution.ValidDigest(cfg.Digest)) {
		return problem(422, "请填写 dev 或 v2.x.y 版本及独立核对的 64 位 SHA256SUMS 摘要")
	}
	if cfg.AllowOfficial == cfg.MirrorOnly || (cfg.AllowOfficial && (!p.official || cfg.Version == "dev")) {
		return problem(422, "默认只使用指定镜像。官方直连须本机和管理员同时授权，开发版禁止回源")
	}
	if cfg.PublicURL != "" {
		base, err := distribution.MirrorURL(cfg.PublicURL)
		if err != nil {
			return problem(422, err.Error())
		}
		cfg.PublicURL = base
	}
	if cfg.Mirrors == nil {
		cfg.Mirrors = []string{}
	}
	for i, base := range cfg.Mirrors {
		if !slices.Contains(p.allowed, base) || slices.Contains(cfg.Mirrors[:i], base) {
			return problem(422, "镜像地址未获授权或重复，请在功能开关中检查节点安装包镜像")
		}
	}
	return nil
}

type packageChoice struct {
	Source      string `json:"source"`
	Version     string `json:"version,omitempty"`
	FollowPanel bool   `json:"follow_panel"`
}

// A simple choice changes neither the public base address nor host grants.
// Recompute trust for the selected version; never carry a hash across versions.
func (p *nodePackageRuntime) choose(c packageChoice) (packageSettings, error) {
	version := strings.TrimSpace(c.Version)
	if c.FollowPanel {
		version = p.panelVersion
	} else if strings.HasPrefix(version, "2.") {
		version = "v" + version
	}
	if version != "dev" && !updatecenter.ValidVersion(version) {
		return packageSettings{}, problem(422, "请选择面板版本或填写 v2.x.y 正式版")
	}
	cfg := packageSettings{FollowPanel: c.FollowPanel, Version: version, PublicURL: p.state.Settings.PublicURL,
		Mirrors: []string{}, Digest: p.pins[version]}
	switch c.Source {
	case "github":
		if version == "dev" || !p.official {
			return packageSettings{}, problem(422, "本机未允许 GitHub 下载或版本不适用")
		}
		cfg.AllowOfficial = true
		if cfg.Digest == "" && version == p.state.Settings.Version && p.state.Settings.githubOnly() {
			cfg.Digest = p.state.Settings.Digest
		}
	case "offline":
		cfg.MirrorOnly = true
		if version == p.state.Settings.Version && p.state.Settings.Digest != "" {
			cfg.Digest = p.state.Settings.Digest
		}
	default:
		return packageSettings{}, problem(422, "未知的安装包来源")
	}
	return cfg, nil
}

func (s *Server) packageSettingsRoute(r *http.Request) (any, error) {
	var req struct {
		Review   string           `json:"review"`
		Settings *packageSettings `json:"settings"`
		Choice   *packageChoice   `json:"choice"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	p := &s.nodePackages
	p.mu.Lock()
	defer p.mu.Unlock()
	if (req.Settings == nil) == (req.Choice == nil) {
		return nil, problem(422, "请选择一种安装包设置方式")
	}
	if req.Choice != nil {
		cfg, err := p.choose(*req.Choice)
		if err != nil {
			return nil, err
		}
		req.Settings = &cfg
	}
	if req.Settings.FollowPanel && req.Settings.Version != p.panelVersion {
		return nil, problem(409, "面板版本已改变，请刷新后重试")
	}
	if err := p.validate(req.Settings); err != nil {
		return nil, err
	}
	if req.Review != p.review() {
		return nil, problem(409, "分发设置已更新，请重新核对")
	}
	if p.auto != nil || p.state.Job != nil && p.state.Job.busy() {
		return nil, problem(409, "请先等待或取消进行中的安装包任务")
	}
	next := p.state
	next.Revision++
	next.Settings = *req.Settings
	if req.Settings.Version != p.state.Settings.Version || req.Settings.Digest != p.state.Settings.Digest {
		next.Checks = nil
	}
	if err := s.savePackageState(next, "settings", req.Settings.Version+" "+req.Settings.Digest); err != nil {
		return nil, err
	}
	return map[string]string{"review": p.review()}, nil
}

func (s *Server) nodePackageRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v2/node/update-packages/{id}/{name}", s.serveUpgrade)
	s.adminRoute(mux, "GET /node-packages", func(r *http.Request) (any, error) { return s.packageView(), nil })
	s.adminRoute(mux, "POST /node-packages/settings", s.packageSettingsRoute)
	s.adminRoute(mux, "POST /node-packages/preview", func(r *http.Request) (any, error) { return s.submitPackage(r, true) })
	s.adminRoute(mux, "POST /node-packages/jobs", func(r *http.Request) (any, error) { return s.submitPackage(r, false) })
	s.adminRoute(mux, "GET /node-packages/jobs/{id}", s.packageJobRoute)
	s.adminRoute(mux, "POST /node-packages/jobs/{id}/cancel", s.cancelPackage)
	s.adminRoute(mux, "POST /node-packages/jobs/{id}/retry", s.retryPackage)
	s.adminRoute(mux, "POST /node-packages/jobs/{id}/chunk", s.uploadPackage)
}

func (p *nodePackageRuntime) packageSources() []packageSource {
	cfg := p.state.Settings
	bases := slices.Clone(cfg.Mirrors)
	for _, base := range p.allowed {
		if !slices.Contains(bases, base) {
			bases = append(bases, base)
		}
	}
	if p.official && cfg.Version != "dev" {
		bases = append(bases, distribution.Official)
	}
	sources := []packageSource{}
	for _, base := range bases {
		source := packageSource{URL: base, Allowed: true}
		for _, check := range p.state.Checks {
			if check.URL == base {
				source = check
				break
			}
		}
		sources = append(sources, source)
	}
	return sources
}

func (s *Server) packageView() packageView {
	p := &s.nodePackages
	p.mu.Lock()
	cfg := p.state.Settings
	view := packageView{Settings: cfg, Review: p.review(), Sources: p.packageSources(),
		PanelVersion: p.panelVersion, KnownPins: p.pins, Following: p.followsPanel(cfg),
		Releases: []packageRelease{}, Cache: []distribution.CacheItem{}, Warnings: []string{}, Job: p.state.Job.copy(),
		Capabilities: map[string]bool{"cache": p.cache != nil, "official": p.official, "local": s.options.ReleaseDir != ""}}
	if p.cacheWarning != "" {
		view.Warnings = append(view.Warnings, p.cacheWarning)
	}
	p.mu.Unlock()
	base := cfg.PublicURL
	if base == "" {
		base = packageOrigin(s.options.Advertise)
	}
	add := func(kind, path string, r distribution.NodeRelease) {
		item := packageRelease{NodeRelease: r, Kind: kind, Mirrors: []string{}}
		if base != "" {
			item.Mirrors = append(item.Mirrors, base+path)
		}
		view.Releases = append(view.Releases, item)
	}
	if p.cache != nil {
		releases, items, err := p.cache.List(&p.inventory)
		if err != nil {
			view.Warnings = append(view.Warnings, "缓存不可用，请在控制器检查 --node-package-dir 和权限")
		} else {
			view.Cache = items
			for _, r := range releases {
				add("cache", "/node-packages/"+r.Digest, r)
			}
		}
	}
	if path := s.options.ReleaseDir; path != "" {
		root, err := os.OpenRoot(path)
		if err == nil {
			var entries []distribution.Snapshot
			entries, err = distribution.ReadCatalog(root)
			for _, meta := range entries {
				add("local", "/releases", p.inventory.Inspect(root, meta))
			}
			root.Close()
		}
		if err != nil {
			view.Warnings = append(view.Warnings, "只读分发目录不可用，请检查 --release-dir")
		}
	}
	// Keep each verified scope as its own record. A subset can fail over
	// to a complete mirror later, never the converse.
	for _, source := range view.Sources {
		r := source.Release
		if r == nil || r.Digest != cfg.Digest || r.Version != cfg.Version || source.Error != "" {
			continue
		}
		official := source.URL == distribution.Official
		if (official && !cfg.AllowOfficial) || (!official && !slices.Contains(cfg.Mirrors, source.URL)) {
			continue
		}
		var found bool
		for i := range view.Releases {
			target := &view.Releases[i]
			if target.Kind != "remote" || target.Version != r.Version || target.Digest != r.Digest || len(target.Files) != len(r.Files) || !hasPackageFiles(target.Files, r.Files) {
				continue
			}
			if official {
				target.AllowOfficial = true
			} else {
				target.Mirrors = append(target.Mirrors, source.URL)
			}
			found = true
			break
		}
		if !found {
			item := packageRelease{NodeRelease: *r, Kind: "remote", Mirrors: []string{}, AllowOfficial: official}
			if !official {
				item.Mirrors = append(item.Mirrors, source.URL)
			}
			view.Releases = append(view.Releases, item)
		}
	}
	orderPackageSources(view.Releases, cfg)
	score := func(r packageRelease) int {
		n := 0
		if r.Version == cfg.Version {
			n += 10
		}
		if r.Digest == cfg.Digest {
			n += 10
		}
		if len(r.Native)+len(r.Docker) > 0 {
			n += 40
		}
		if (r.Kind == "remote") == cfg.PreferMirrors {
			n += 5
		}
		return n
	}
	slices.SortStableFunc(view.Releases, func(a, b packageRelease) int {
		if n := score(b) - score(a); n != 0 {
			return n
		}
		return strings.Compare(b.Version, a.Version)
	})
	return view
}

func hasPackageFiles(available, requested map[string]string) bool {
	for name, sum := range requested {
		if available[name] != sum {
			return false
		}
	}
	return len(requested) > 0
}

func orderPackageSources(releases []packageRelease, cfg packageSettings) {
	original := slices.Clone(releases)
	for i := range releases {
		target := &releases[i]
		var local, remote []string
		for _, source := range original {
			if source.Version != target.Version || source.Digest != target.Digest || !hasPackageFiles(source.Files, target.Files) {
				continue
			}
			if source.Kind == "remote" {
				remote = append(remote, source.Mirrors...)
				target.AllowOfficial = target.AllowOfficial || source.AllowOfficial
			} else {
				local = append(local, source.Mirrors...)
			}
		}
		// Interleaved probe scopes must still obey the selected root order.
		priority := []string{}
		for _, root := range cfg.Mirrors {
			if slices.Contains(remote, root) {
				priority = append(priority, root)
			}
		}
		if !cfg.PreferMirrors {
			priority, local = local, priority
		}
		target.Mirrors = []string{}
		for _, roots := range [][]string{priority, local} {
			for _, root := range roots {
				if !slices.Contains(target.Mirrors, root) {
					target.Mirrors = append(target.Mirrors, root)
				}
			}
		}
	}
}

// openNodePackage is the only controller-local reader for transfers to SSH
// bootstrap targets and authorized driver maintenance. No path or URL input.
func (s *Server) openNodePackage(version, digest, name string) (*os.File, error) {
	if cache := s.nodePackages.cache; cache != nil {
		if f, err := cache.OpenFile(version, digest, name); err == nil {
			return f, nil
		}
	}
	if s.options.ReleaseDir != "" {
		root, err := os.OpenRoot(s.options.ReleaseDir)
		if err != nil {
			return nil, os.ErrNotExist
		}
		defer root.Close()
		return distribution.OpenNodeFile(root, version, digest, name)
	}
	return nil, os.ErrNotExist
}
