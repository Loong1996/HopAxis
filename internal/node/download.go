package node

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

type nodeDownload struct {
	preflight string
	checked   time.Time
	nonce     string
	id        string
	done      chan struct{}
	wake      chan struct{}
	cancel    context.CancelFunc
	step      *atomic.Pointer[spec.DownloadProgress]
	prepared  *updater.Prepared
	err       error
}

func (d *nodeDownload) close() {
	if d.cancel != nil {
		d.cancel()
		<-d.done
		d.prepared.Close()
	}
	*d = nodeDownload{preflight: d.preflight, checked: d.checked}
}

// Snapshot the already authenticated control channel. HTTP redirects and
// arbitrary names are never accepted, including on management relay/WSS.
func (n *Node) panelReader(task spec.Maintenance) updater.PanelReader {
	if n.client == nil || task.ID == "" || !n.negotiated(spec.DeliveryFeature) {
		return nil
	}
	client := *n.client
	client.Timeout = 90 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	origin := n.managementOrigin()
	return func(ctx context.Context, name string) (updater.PanelFile, error) {
		var out updater.PanelFile
		if !distribution.UpgradeFile(name) || time.Now().After(task.Expires) {
			return out, errors.New("无效的安装包任务")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v2/node/update-packages/"+url.PathEscape(task.ID)+"/"+url.PathEscape(name), nil)
		if err != nil {
			return out, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return out, err
		}
		if resp.StatusCode != http.StatusOK || resp.ContentLength > distribution.NodeLimit(name) {
			resp.Body.Close()
			return out, errors.New("面板未提供经过验证的版本文件")
		}
		out.ReadCloser = resp.Body
		out.Size = resp.ContentLength
		out.Proof = resp.Header.Get("X-HopAxis-Package-Proof")
		out.Filled = resp.Header.Get("X-HopAxis-Package-Source") == "fill"
		return out, nil
	}
}

func (n *Node) downloadReport(r *spec.Report) {
	if (!n.o.Updates && n.o.UpdateBridge == "") || len(r.Status.Drivers)+2 > spec.MaxNodeCapabilities {
		return
	}
	r.Status.Drivers = append(r.Status.Drivers, spec.DeliveryFeature, "delivery-linux-"+updatecenter.Arch())
	if n.o.Updates && n.o.UpdateBridge == "" && len(r.Status.Drivers)+2 <= spec.MaxNodeCapabilities {
		d := &n.download
		if time.Since(d.checked) >= 30*time.Second {
			d.preflight, _ = updater.Preflight(n.o.Driver.DataDir)
			d.checked = time.Now()
		}
		r.Status.Drivers = append(r.Status.Drivers, "upgrade-check-"+d.preflight)
		if _, err := os.Stat("/.dockerenv"); err == nil {
			r.Status.Drivers = append(r.Status.Drivers, "upgrade-container")
		}
	}
	if n.o.UpdateBridge != "" && len(r.Status.Drivers) < spec.MaxNodeCapabilities {
		if h, ok := n.updateService(); ok && h.Source != "offline" && h.Source != "mirrors-only" && !updatecenter.DeliveryEnabled(n.o.UpdateBridge, h) {
			r.Status.Drivers = append(r.Status.Drivers, "delivery-host-legacy")
		}
	}
	if !n.negotiated(spec.DeliveryFeature) {
		return
	}
	if n.download.step != nil {
		r.Download = n.download.step.Load()
	}
	if n.o.UpdateBridge != "" {
		if p, ok := updatecenter.ReadProgress(n.o.UpdateBridge); ok {
			r.Download = &p
		}
	}
}

func (n *Node) prepareUpdate(ctx context.Context, t spec.Maintenance) (*updater.Prepared, bool, error) {
	if t.Action == "rollback" || !n.negotiated(spec.DeliveryFeature) {
		return nil, true, nil
	}
	d := &n.download
	if d.id != "" && d.id != t.ID {
		d.close()
	}
	if d.id == "" {
		job, cancel := context.WithDeadline(ctx, t.Expires)
		d.id, d.done, d.wake, d.cancel = t.ID, make(chan struct{}), make(chan struct{}, 1), cancel
		d.step = &atomic.Pointer[spec.DownloadProgress]{}
		dir, local, proxy := n.o.Driver.DataDir, n.o.PackageDir, n.proxy
		cfg := updater.Delivery{ID: t.ID, Fingerprint: n.o.Fingerprint, Panel: n.panelReader(t), NoOrigin: t.NoOrigin}
		cfg.Progress = func(v spec.DownloadProgress) { d.step.Store(&v) }
		go func() {
			defer close(d.done)
			d.prepared, d.err = updater.Prepare(job, dir, local, t, proxy, cfg)
			d.wake <- struct{}{}
		}()
		return nil, false, nil
	}
	select {
	case <-d.done:
		return d.prepared, true, d.err
	default:
		return nil, false, nil
	}
}
func (n *Node) applyUpdate(ctx context.Context, t spec.Maintenance, reply spec.Reply) (bool, error) {
	if err := n.allowUpdate(t.Version, reply); err != nil {
		return true, err
	}
	// The current authenticated reply must still authorize maintenance.
	// Check before launching a download as well as on the staging exchange.
	if !slices.Contains(reply.Features, "maint-v1") || !time.Now().Before(t.Expires) {
		return true, errors.New("维护任务已失效")
	}
	p, ready, err := n.prepareUpdate(ctx, t)
	if !ready || err != nil {
		return ready, err
	}
	if !time.Now().Before(t.Expires) {
		return true, errors.New("维护任务已失效")
	}
	if _, err := n.updateBackup(ctx, t.ID); err != nil {
		return true, err
	}
	stage, cancel := context.WithDeadline(p.Context(ctx), t.Expires)
	defer cancel()
	return true, updater.Stage(stage, n.o.Driver.DataDir, n.o.PackageDir, n.o.Version, t, n.proxy)
}

func (n *Node) offerImage(ctx context.Context, t spec.Maintenance) {
	if t.Action == "rollback" || !n.negotiated(spec.DeliveryFeature) {
		return
	}
	dir := n.o.UpdateBridge
	demand, ok := updatecenter.ReadDemand(dir, t.ID, t.Version, updatecenter.Arch())
	if !ok || demand.Nonce == n.download.nonce {
		return
	}
	d := &n.download
	d.close()
	job, cancel := context.WithDeadline(ctx, t.Expires)
	d.id, d.nonce, d.done, d.cancel = t.ID, demand.Nonce, make(chan struct{}), cancel
	reader := n.panelReader(t)
	if n.o.PackageDir != "" || os.Getenv("HOPAXIS_MIRROR_ONLY") == "1" {
		reader = nil
	}
	go func() {
		defer close(d.done)
		_ = updatecenter.OfferDelivery(job, dir, demand, reader)
	}()
}
