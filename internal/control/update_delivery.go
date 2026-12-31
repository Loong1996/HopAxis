package control

import (
	"context"
	"crypto"
	"crypto/x509"
	"errors"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

// A single cache publisher keeps manual imports, cleanup and a whole wave
// of authenticated maintenance requests out of each other's staging files.
type upgradeFlight struct {
	version, name string
	done          chan struct{}
	err           error
}
type deliveryStatus struct {
	mu    sync.Mutex
	items map[string]spec.DownloadProgress
	order []string
}

func (d *deliveryStatus) report(p spec.DownloadProgress) {
	if !p.Valid() {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.items == nil {
		d.items = map[string]spec.DownloadProgress{}
	}
	if _, ok := d.items[p.ID]; !ok {
		if len(d.order) >= 512 {
			delete(d.items, d.order[0])
			d.order = d.order[1:]
		}
		d.order = append(d.order, p.ID)
	}
	d.items[p.ID] = p
}
func (d *deliveryStatus) get(id string) (spec.DownloadProgress, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	v, ok := d.items[id]
	return v, ok
}
func (s *Server) deliveryExchange(r spec.Report, reply *spec.Reply) {
	if !slices.Contains(r.Status.Drivers, spec.DeliveryFeature) {
		return
	}
	reply.Features = append(reply.Features, spec.DeliveryFeature)
	t := reply.Maintenance
	if t != nil && (t.Action == "upgrade" || t.Action == "downgrade") {
		p := &s.nodePackages
		p.mu.Lock()
		t.NoOrigin = !p.official || p.state.Settings.MirrorOnly || !p.state.Settings.AllowOfficial
		p.mu.Unlock()
	}
	if t != nil && r.Download != nil && t.ID == r.Download.ID && (t.Action == "upgrade" || t.Action == "downgrade") {
		s.delivery.report(*r.Download)
	}
}

// No request can select a version, URL, arbitrary file, or another node's
// job. Recheck the mTLS principal and pending job after all slow operations.
func (s *Server) deliveryTask(peer *x509.Certificate, taskID, name string) (spec.Maintenance, error) {
	if !distribution.UpgradeFile(name) || taskID == "" || len(taskID) > 80 {
		return spec.Maintenance{}, os.ErrInvalid
	}
	id := peer.Subject.CommonName
	if e := authorized(s.db, peer); e != nil {
		return spec.Maintenance{}, e
	}
	t, e := read[spec.Maintenance](s.db, "SELECT request FROM maintenance WHERE node=? AND status='pending' AND expires>?", id, time.Now().Unix())
	if e != nil || t.ID != taskID || t.Node != id || !updatecenter.ValidVersion(t.Version) || t.Action != "upgrade" && t.Action != "downgrade" || !time.Now().Before(t.Expires) {
		return spec.Maintenance{}, os.ErrNotExist
	}
	st, e := status(s.db, id)
	if e != nil || st.Diverged || !slices.Contains(st.Drivers, spec.DeliveryFeature) || !slices.Contains(st.Drivers, "updates-v1") {
		return spec.Maintenance{}, os.ErrNotExist
	}
	if name != distribution.ManifestName {
		image := slices.Contains(st.Drivers, "docker-updates-v1")
		permitted := false
		for _, arch := range []string{"amd64", "arm64", "armv7"} {
			asset := "hopaxis-linux-" + arch
			if image {
				asset = "hopaxis-docker-linux-" + arch + ".tar.gz"
			}
			if asset == name && slices.Contains(st.Drivers, "delivery-linux-"+arch) {
				permitted = true
			}
		}
		if !permitted {
			return spec.Maintenance{}, os.ErrNotExist
		}
	}
	return t, nil
}

const autoPinsKey = "node-packages/official-pins-v1"

func (s *Server) ensureUpgrade(ctx context.Context, t spec.Maintenance, name string, check func() error) (string, bool, error) {
	p := &s.nodePackages
	for {
		p.mu.Lock()
		cfg := p.state.Settings
		pin := p.trusted[t.Version]
		canFetch := p.official && cfg.AllowOfficial && !cfg.MirrorOnly
		if pin == "" && !canFetch && cfg.Version == t.Version {
			pin = cfg.Digest
		}
		if pin != "" && len(cfg.Mirrors) > 0 {
			canFetch = true
		}
		if cfg.Version == t.Version && cfg.Digest != "" && pin != "" && cfg.Digest != pin {
			p.mu.Unlock()
			return "", false, errors.New("发布摘要冲突")
		}
		if pin != "" {
			// Never hold a panel lock while hashing files.
			p.mu.Unlock()
			if f, err := s.openNodePackage(t.Version, pin, name); err == nil {
				f.Close()
				return pin, false, nil
			}
			p.mu.Lock()
			if cfg.Version != p.state.Settings.Version || p.state.Settings.AllowOfficial != cfg.AllowOfficial || p.state.Settings.MirrorOnly != cfg.MirrorOnly {
				p.mu.Unlock()
				continue
			}
		}
		if !canFetch || p.cache == nil || p.state.Job.busy() {
			p.mu.Unlock()
			return "", false, os.ErrNotExist
		}
		if other := p.auto; other != nil {
			p.mu.Unlock()
			select {
			case <-ctx.Done():
				return "", false, ctx.Err()
			case <-other.done:
			}
			if other.version == t.Version && other.name == name && other.err != nil {
				return "", false, other.err
			}
			continue
		}
		f := &upgradeFlight{version: t.Version, name: name, done: make(chan struct{})}
		p.auto = f
		review := p.review()
		p.mu.Unlock()
		pin, f.err = s.fillUpgrade(ctx, t, name, pin, review, check)
		p.mu.Lock()
		p.auto = nil
		close(f.done)
		p.mu.Unlock()
		return pin, true, f.err
	}
}
func (s *Server) fillUpgrade(ctx context.Context, t spec.Maintenance, name, pin, review string, check func() error) (string, error) {
	p := &s.nodePackages
	if err := check(); err != nil {
		return "", err
	}
	issued := pin == ""
	if issued {
		v, err := p.resolvePin(ctx, t.Version)
		if err != nil || !distribution.ValidDigest(v) {
			return "", errors.New("未能核实官方版本清单")
		}
		pin = v
	}
	p.mu.Lock()
	cfg := p.state.Settings
	conflict := review != p.review() || cfg.Version == t.Version && cfg.Digest != "" && cfg.Digest != pin
	p.mu.Unlock()
	if conflict {
		return "", errors.New("安装包设置已变化或摘要冲突")
	}
	stage, err := p.cache.Stage(t.Version, pin)
	if err != nil {
		return "", err
	}
	defer stage.Close()
	fetcher, err := distribution.NewFetcher(p.allowed, cfg.Mirrors, p.official && cfg.AllowOfficial && !cfg.MirrorOnly, t.Version, pin, func(ev distribution.Progress) {
		if ev.File == distribution.ManifestName {
			return
		}
		u, ok := s.delivery.get(t.ID)
		if !ok {
			u = spec.DownloadProgress{ID: t.ID, Arch: assetArch(name), Image: name == "hopaxis-docker-linux-"+assetArch(name)+".tar.gz"}
		}
		u.Source, u.Phase, u.Bytes, u.Total = "panel-fill", "fetch", ev.Bytes, ev.Total
		s.delivery.report(u)
	})
	if err != nil {
		return "", err
	}
	defer fetcher.Close()
	if t.Accelerate {
		fetcher.PreferAccelerator()
	}
	if err = fetcher.Upgrade(ctx, stage, name); err != nil {
		return "", err
	}
	if err = check(); err != nil {
		return "", err
	}
	if !s.handoff.gate.TryRLock() {
		return "", os.ErrClosed
	}
	defer s.handoff.gate.RUnlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() != nil || s.handoff.stopped || s.updates.draining || review != p.review() || p.state.Job.busy() {
		return "", os.ErrClosed
	}
	if err = stage.PublishUpgrade(name); err != nil {
		return "", err
	}
	if issued {
		if err := s.cacheOfficialPinLocked(t.Version, pin); err != nil {
			return "", err
		}
	}
	return pin, nil
}

// Callers hold nodePackages.mu. Only fixed repository attestations reach
// this store. User-supplied web settings cannot certify an executable.
func (s *Server) cacheOfficialPinLocked(version, pin string) error {
	p := &s.nodePackages
	if old := p.trusted[version]; old != "" {
		if old != pin {
			return errors.New("官方发布清单与本机记录冲突")
		}
		return nil
	}
	pins := map[string]string{}
	if err := tgLoad(s.db, autoPinsKey, &pins); err != nil {
		return err
	}
	if pins == nil {
		pins = map[string]string{}
	}
	pins[version] = pin
	if err := persist.Save(s.db, autoPinsKey, pins); err != nil {
		return err
	}
	p.trusted[version] = pin
	return nil
}
func assetArch(name string) string {
	for _, a := range []string{"amd64", "arm64", "armv7"} {
		if name == "hopaxis-linux-"+a || name == "hopaxis-docker-linux-"+a+".tar.gz" {
			return a
		}
	}
	return ""
}

func (s *Server) serveUpgrade(w http.ResponseWriter, r *http.Request) {
	fail := func() { http.NotFound(w, r) }
	if r.Method != http.MethodGet || r.URL.RawQuery != "" || r.Header.Get("Range") != "" || r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 {
		fail()
		return
	}
	peer := r.TLS.VerifiedChains[0][0]
	id, name := r.PathValue("id"), r.PathValue("name")
	task, err := s.deliveryTask(peer, id, name)
	if err != nil {
		fail()
		return
	}
	check := func() error { _, err := s.deliveryTask(peer, id, name); return err }
	ctx, cancel := context.WithTimeout(r.Context(), 80*time.Second)
	defer cancel()
	pin, filled, err := s.ensureUpgrade(ctx, task, name, check)
	if err != nil {
		fail()
		return
	}
	file, err := s.openNodePackage(task.Version, pin, name)
	if err != nil {
		fail()
		return
	}
	defer file.Close()
	if check() != nil {
		fail()
		return
	}
	s.nodePackages.mu.Lock()
	verified := s.nodePackages.trusted[task.Version] == pin
	s.nodePackages.mu.Unlock()
	if name == distribution.ManifestName && verified {
		signer, ok := s.tls.Certificates[0].PrivateKey.(crypto.Signer)
		if !ok {
			fail()
			return
		}
		proof, err := updater.SignOfficialPin(signer, task.Version, pin, id)
		if err != nil {
			fail()
			return
		}
		w.Header().Set("X-HopAxis-Package-Proof", proof)
	}
	if filled {
		w.Header().Set("X-HopAxis-Package-Source", "fill")
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, name, time.Time{}, file)
}
