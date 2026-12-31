package updatecenter

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

// The Node can transport, but never authorize, image bytes. The host chooses
// the task, architecture, target, nonce and trust policy. No service socket,
// private host directory or controller credential crosses this mailbox.
const (
	pullFile     = "package-request.json"
	offeredFile  = "package-offer.json"
	payloadFile  = "package-body"
	progressFile = "package-progress.json"
	protocolFile = "package-protocol.json"
)

// Generation changes on restart and after every task. An old marker cannot
// accidentally enable the extended wire format on a legacy host.
func DeliveryEnabled(dir string, st Status) bool {
	var generation string
	return st.Role == Node && st.Mode == Docker && idFormat.MatchString(st.Generation) &&
		readJSON(dir, protocolFile, &generation) == nil && generation == st.Generation
}

type PackageDemand struct {
	ID, Version, Name, Nonce string
}
type packageOffer struct {
	Demand          PackageDemand
	Proof           string
	Filled, Failure bool
}

func trustedController(cmd []string, env map[string]string) string {
	key := env["HOPAXIS_FINGERPRINT"]
	for i, word := range cmd {
		option, value, inline := strings.Cut(strings.TrimLeft(word, "-"), "=")
		if option == "fingerprint" && strings.HasPrefix(word, "-") {
			if !inline && i+1 < len(cmd) {
				value = cmd[i+1]
			}
			key = value
		}
	}
	return key
}

func (d *composePlatform) deliveryContext(ctx context.Context, job deliveryRequest) context.Context {
	if d.Role != Node || d.Bridge == "" {
		return ctx
	}
	var last spec.DownloadProgress
	var at time.Time
	cfg := updater.Delivery{ID: job.ID, Fingerprint: d.panelFingerprint, DataDir: d.StateDir, NoOrigin: job.NoOrigin}
	cfg.Progress = func(v spec.DownloadProgress) {
		if v.Phase == last.Phase && v.Source == last.Source && time.Since(at) < time.Second {
			return
		}
		last, at = v, time.Now()
		_ = writeJSON(d.Bridge, progressFile, v, 0644)
	}
	if job.Panel && d.Packages == "" && d.panelFingerprint != "" {
		cfg.Panel = func(ctx context.Context, name string) (updater.PanelFile, error) {
			request := PackageDemand{job.ID, job.Target, name, rand.Text()}
			return demandFile(ctx, d.Bridge, request)
		}
	}
	return updater.WithDelivery(ctx, cfg)
}

func demandFile(ctx context.Context, dir string, need PackageDemand) (updater.PanelFile, error) {
	var empty updater.PanelFile
	if !distribution.UpgradeFile(need.Name) {
		return empty, os.ErrInvalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return empty, err
	}
	defer root.Close()
	if err := writeJSON(dir, pullFile, need, 0644); err != nil {
		return empty, err
	}
	defer root.Remove(pullFile)
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return empty, ctx.Err()
		case <-tick.C:
			var offer packageOffer
			if readJSON(dir, offeredFile, &offer) != nil || offer.Demand != need {
				continue
			}
			if offer.Failure {
				return empty, os.ErrNotExist
			}
			info, err := root.Lstat(payloadFile)
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > distribution.NodeLimit(need.Name) {
				return empty, os.ErrInvalid
			}
			f, err := openRecord(root, payloadFile)
			if err != nil {
				return empty, err
			}
			actual, err := f.Stat()
			if err != nil || !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
				f.Close()
				return empty, os.ErrInvalid
			}
			// Unlink only the fixed mailbox names. The open descriptor stays valid.
			root.Remove(payloadFile)
			root.Remove(offeredFile)
			return updater.PanelFile{ReadCloser: f, Size: actual.Size(), Proof: offer.Proof, Filled: offer.Filled}, nil
		}
	}
}
func ReadDemand(dir, task, version, arch string) (PackageDemand, bool) {
	var v PackageDemand
	if readJSON(dir, pullFile, &v) != nil || v.ID != task || v.Version != version || !idFormat.MatchString(v.Nonce) ||
		v.Name != distribution.ManifestName && v.Name != "hopaxis-docker-linux-"+arch+".tar.gz" {
		return PackageDemand{}, false
	}
	h, err := Read(dir, Node)
	return v, err == nil && h.Fresh(time.Now()) && h.Mode == Docker && h.Phase == Download && h.Task != nil && h.Task.ID == task && h.Task.Target == version
}
func ReadProgress(dir string) (spec.DownloadProgress, bool) {
	var v spec.DownloadProgress
	return v, readJSON(dir, progressFile, &v) == nil && v.Valid()
}

func OfferDelivery(ctx context.Context, dir string, v PackageDemand, reader updater.PanelReader) error {
	offer := packageOffer{Demand: v, Failure: true}
	defer func() { _ = writeJSON(dir, offeredFile, offer, 0600) }()
	if reader == nil || !distribution.UpgradeFile(v.Name) {
		return os.ErrInvalid
	}
	data, err := reader(ctx, v.Name)
	if err != nil {
		return err
	}
	defer data.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	name := ".panel-" + rand.Text()
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	limit := distribution.NodeLimit(v.Name)
	n, err := io.Copy(f, io.LimitReader(data, limit+1))
	if err = errors.Join(err, f.Close(), ctx.Err()); err != nil || n < 1 || n > limit || data.Size > 0 && n != data.Size {
		return os.ErrInvalid
	}
	var pending PackageDemand
	if readJSON(dir, pullFile, &pending) != nil || pending != v {
		return os.ErrInvalid
	}
	if err = root.Rename(name, payloadFile); err != nil {
		return err
	}
	offer.Proof, offer.Filled, offer.Failure = data.Proof, data.Filled, false
	return nil
}
