package control

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDeliveryCacheSingleFlightAndPolicy(t *testing.T) {
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	const version = "v2.9198.1"
	const name = "hopaxis-linux-arm64"
	asset := "\x7fELF\x02\x01\x01" + strings.Repeat("\x00", 11) + "\xb7\x00test-program"
	manifest := fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(asset)), name)
	pin := fmt.Sprintf("%x", sha256.Sum256([]byte(manifest)))
	var count, meta atomic.Int64
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + version + "/" + name:
			count.Add(1)
			time.Sleep(50 * time.Millisecond)
			fmt.Fprint(w, asset)
		case "/" + version + "/SHA256SUMS":
			meta.Add(1)
			fmt.Fprint(w, manifest)
		default:
			t.Errorf("unexpected download %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOPAXIS_NODE_PACKAGE_CA_FILE", file)
	s, _ := fixture(t)
	p := &s.nodePackages
	p.mu.Lock()
	p.allowed = []string{server.URL}
	p.state.Settings = packageSettings{Version: version, Mirrors: p.allowed, MirrorOnly: true, Digest: pin}
	p.resolvePin = func(context.Context, string) (string, error) { panic("strict mirror attempted official network") }
	p.mu.Unlock()
	task := spec.Maintenance{ID: "job", Version: version}
	check := func() error { return nil }
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			digest, _, err := s.ensureUpgrade(t.Context(), task, name, check)
			if err != nil || pin != digest {
				t.Errorf("upgrade cache: %v", err)
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 || meta.Load() != 1 {
		t.Fatal("duplicate fills", count.Load(), meta.Load())
	}
	p.mu.Lock()
	if p.trusted[version] != "" {
		t.Fatal("mirror authorized its own update")
	}
	p.state.Settings.Mirrors = nil
	p.mu.Unlock()
	if _, filled, err := s.ensureUpgrade(t.Context(), task, name, check); err != nil || filled {
		t.Fatal(err)
	}
	if _, _, err := s.ensureUpgrade(t.Context(), task, "hopaxis-linux-amd64", check); err == nil {
		t.Fatal("missing architecture unexpectedly allowed")
	}
}

func TestDeliveryTaskRequiresMatchingMTLS(t *testing.T) {
	s, _ := fixture(t)
	peer := join(t, s, "a")
	other := join(t, s, "ix")
	const name = "hopaxis-linux-arm64"
	const v = "v2.9198.1"
	r := spec.Report{Status: spec.NodeStatus{ID: "a", Version: "v2.8.0", Drivers: []string{"native", "maint-v1", "updates-v1", spec.DeliveryFeature, "delivery-linux-arm64"}}}
	beat := func() spec.Reply {
		rep, err := s.exchange(peer, r)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	beat()
	if err := s.queueMaintenance(maintRequest{Nodes: []string{"a"}, Action: "upgrade", Version: v}); err != nil {
		t.Fatal(err)
	}
	rep := beat()
	if rep.Maintenance == nil || !slices.Contains(rep.Features, spec.DeliveryFeature) {
		t.Fatal("no negotiated maintenance task")
	}
	job := rep.Maintenance.ID
	payload := "\x7fELF\x02\x01\x01" + strings.Repeat("\x00", 11) + "\xb7\x00test-package"
	manifest := fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(payload)), name)
	pin := fmt.Sprintf("%x", sha256.Sum256([]byte(manifest)))
	p := &s.nodePackages
	stage, err := p.cache.Stage(v, pin)
	if err != nil {
		t.Fatal(err)
	}
	defer stage.Close()
	if _, err = stage.WriteManifest([]byte(manifest)); err != nil {
		t.Fatal(err)
	}
	part, err := stage.Part(name, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.WriteString(payload); err != nil {
		t.Fatal(err)
	}
	part.Close()
	if err = stage.PublishUpgrade(name); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	p.trusted[v] = pin
	p.mu.Unlock()
	read := func(cert *x509.Certificate, id, asset string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", "https://local/api/v2/node/update-packages/"+id+"/"+asset, nil)
		req.SetPathValue("id", id)
		req.SetPathValue("name", asset)
		if cert != nil {
			req.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{cert}}}
		}
		w := httptest.NewRecorder()
		s.serveUpgrade(w, req)
		if w.Code != want {
			t.Fatalf("asset %s got %d want %d", asset, w.Code, want)
		}
		return w
	}
	read(nil, job, name, 404)
	read(other, job, name, 404)
	read(peer, "wrong", name, 404)
	for _, asset := range []string{"hopaxis-linux-amd64", "hopaxis-docker-linux-arm64.tar.gz", "install.sh", "controller.db"} {
		read(peer, job, asset, 404)
	}
	if w := read(peer, job, distribution.ManifestName, 200); w.Header().Get("X-HopAxis-Package-Proof") == "" || w.Body.String() != manifest {
		t.Fatal("manifest not bound")
	}
	if read(peer, job, name, 200).Body.String() != payload {
		t.Fatal("wrong bytes")
	}
	r.Download = &spec.DownloadProgress{ID: job, Arch: "arm64", Phase: "fetch", Source: "panel", Bytes: 23, Total: 24}
	beat()
	if v, ok := s.delivery.get(job); !ok || v.Bytes != 23 {
		t.Fatal(v)
	}
	r.Status.Version = v
	r.Maintenance = &spec.MaintenanceReceipt{ID: job, Version: v}
	beat()
	read(peer, job, name, 404)
}
