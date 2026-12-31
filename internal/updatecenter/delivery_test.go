package updatecenter

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

func TestDeliveryComposeHostVerifiesBeforeImport(t *testing.T) {
	for _, k := range []string{"MIRRORS", "MIRROR_ONLY", "SUMS_SHA256", "SUMS_FILE", "RELEASE_KEY", "CACHE_DIR"} {
		t.Setenv("HOPAXIS_"+k, "")
	}
	const v = "v2.9.3"
	const image = "hopaxis-docker-linux-arm64.tar.gz"
	const data = "verified compressed bytes fixture"
	manifest := fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(data)), image)
	signer, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	pub, _ := x509.MarshalPKIXPublicKey(&signer.PublicKey)
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(pub))
	r := Request{ID: "docker-task", Target: v, Role: Node, Action: "upgrade", From: "v2.8.0"}
	d := &composePlatform{DockerConfig: DockerConfig{Role: Node, StateDir: t.TempDir(), Bridge: t.TempDir()}, panelFingerprint: trustedController([]string{"node", "--fingerprint", fingerprint}, nil)}
	st := Status{Role: Node, Mode: Docker, Phase: Download, Task: &r, Generation: "generation", Updated: time.Now()}
	if err := writeJSON(d.Bridge, stateFile, st, 0644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tr := d.deliveryContext(ctx, deliveryRequest{Request: r, Panel: true, NoOrigin: true})
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	done := make(chan error, 1)
	go func() {
		_, err := updater.FetchRelease(tr, d.StateDir, "", v, "arm64", true)
		done <- err
	}()
	for _, want := range []string{"SHA256SUMS", image} {
		for {
			select {
			case <-ctx.Done():
				t.Fatal("mailbox timeout")
			case err := <-done:
				t.Fatal("ended too early", err)
			default:
			}
			ticket, ok := ReadDemand(d.Bridge, r.ID, v, "arm64")
			if !ok || ticket.Name != want {
				time.Sleep(20 * time.Millisecond)
				continue
			}
			if _, ok := ReadDemand(d.Bridge, "other", v, "arm64"); ok {
				t.Fatal("unbound task")
			}
			err := OfferDelivery(ctx, d.Bridge, ticket, func(ctx context.Context, name string) (updater.PanelFile, error) {
				body := data
				if name == "SHA256SUMS" {
					body = manifest
				}
				proof, err := updater.SignOfficialPin(signer, v, fmt.Sprintf("%x", sha256.Sum256([]byte(manifest))), r.ID)
				return updater.PanelFile{ReadCloser: io.NopCloser(strings.NewReader(body)), Size: int64(len(body)), Proof: proof, Filled: true}, err
			})
			if err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(d.StateDir, "hopaxis-"+v+".tar.gz"))
	if err != nil || string(got) != data {
		t.Fatal(err)
	}
	p, ok := ReadProgress(d.Bridge)
	if !ok || p.Source != "panel-fill" || p.Phase != "ready" || !p.Image {
		t.Fatal(p)
	}
	// No Node available on the second call. Only a host-local verified cache works.
	if _, err := updater.FetchRelease(tr, d.StateDir, "", v, "arm64", true); err != nil {
		t.Fatal(err)
	}
	if p, ok = ReadProgress(d.Bridge); !ok || p.Source != "cache" {
		t.Fatal(p)
	}
}

func TestDeliveryHostBoundGeneration(t *testing.T) {
	h := Host{Bridge: t.TempDir(), Role: Node, mode: Docker, record: journal{Active: artifact{Version: "v2.8.0"}}}
	s, err := h.publish(Idle, "")
	if err != nil || !DeliveryEnabled(h.Bridge, s) {
		t.Fatal(s, err)
	}
	send := func(restrict bool) error {
		return SubmitNode(h.Bridge, s.Version, "upgrade", "v2.9.1", "upgrade01", s.Generation, restrict, true)
	}
	if err := send(true); err != nil {
		t.Fatal(err)
	}
	if err := send(true); err != nil {
		t.Fatal("idempotent retry", err)
	}
	if err := send(false); !errors.Is(err, ErrBusy) {
		t.Fatal("relaxed existing policy", err)
	}
	var incoming deliveryRequest
	if err := readJSON(h.Bridge, requestFile, &incoming); err != nil || !incoming.NoOrigin || !incoming.Panel {
		t.Fatal(incoming, err)
	}
	if err := readJSON(h.Bridge, requestFile, &Request{}); err == nil {
		t.Fatal("old strict decoder accepted an extended request")
	}
	h.record.Pending = &transaction{Request: incoming.Request}
	if _, err := h.publish(Download, ""); err != nil {
		t.Fatal(err)
	}
	legacy, err := Read(h.Bridge, Node)
	if err != nil || legacy.Task == nil || legacy.Task.ID != incoming.ID {
		t.Fatal("status must remain legacy readable", legacy, err)
	}
	h.record.Pending = nil
	fresh, err := h.publish(Idle, "")
	if err != nil || DeliveryEnabled(h.Bridge, s) || !DeliveryEnabled(h.Bridge, fresh) {
		t.Fatal("marker did not rotate", err)
	}
	if err := send(true); !errors.Is(err, ErrStale) {
		t.Fatal("stale generation should fail", err)
	}
	if err := Submit(h.Bridge, Node, s.Version, "upgrade", "v2.9.1", "upgrade02", fresh.Generation); err != nil {
		t.Fatal(err)
	}
	if err := readJSON(h.Bridge, requestFile, &Request{}); err != nil {
		t.Fatal("legacy request must stay compatible", err)
	}
}

func TestDeliveryHostCannotContactOrigin(t *testing.T) {
	for _, k := range []string{"MIRRORS", "MIRROR_ONLY", "SUMS_SHA256", "SUMS_FILE", "RELEASE_KEY", "CACHE_DIR"} {
		t.Setenv("HOPAXIS_"+k, "")
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	d := composePlatform{DockerConfig: DockerConfig{Bridge: t.TempDir(), StateDir: t.TempDir(), Role: Node}, panelFingerprint: "no-implicit-panel"}
	job := deliveryRequest{Request: Request{ID: "task_12345", Role: Node, Target: "v2.9001.1"}, NoOrigin: true}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := updater.FetchRelease(d.deliveryContext(ctx, job), d.StateDir, "", job.Target, "arm64", true)
	if err == nil || !strings.Contains(err.Error(), "禁止回源") {
		t.Fatal("missing panel must not relax restriction", err)
	}
	if _, err := os.Stat(filepath.Join(d.Bridge, pullFile)); !os.IsNotExist(err) {
		t.Fatal("unexpected panel request", err)
	}
}
