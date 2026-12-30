package node

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestKernelNegotiationAndRestart(t *testing.T) {
	dir := t.TempDir()
	db, e := persist.Open(dir, "node", nodeSchema)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	m, e := driver.New(driver.Options{DataDir: dir})
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	id := rand.Text()
	if e = persist.Save(db, kernelStateKey, kernelLocalState{Running: id}); e != nil {
		t.Fatal(e)
	}
	n := Node{db: db, driver: m, o: Options{ID: "a", Version: "dev"}}
	defer n.stopKernels()
	var r spec.Report
	n.kernelReport(&r)
	if !slices.Contains(r.Status.Drivers, spec.KernelFeature) || r.Kernels != nil {
		t.Fatal("new report sent before negotiation")
	}
	n.features = []string{spec.KernelFeature}
	n.kernelReport(&r)
	if r.Kernels == nil || r.Kernels.Receipt == nil || r.Kernels.Receipt.ID != id || r.Kernels.Receipt.State != "failed" {
		t.Fatal("missing interrupted receipt")
	}
	if e = n.kernelReply(t.Context(), spec.Reply{Kernels: &spec.KernelReply{Ack: "other"}}); e != nil || n.kernels.state.Receipt == nil {
		t.Fatal("unrelated ACK consumed receipt")
	}
	if e = n.kernelReply(t.Context(), spec.Reply{Kernels: &spec.KernelReply{Ack: id}}); e != nil || n.kernels.state.Receipt != nil {
		t.Fatal("matching ACK failed")
	}
	next := rand.Text()
	inv := r.Kernels.KernelInventory
	task := &spec.KernelCommand{ID: next, Action: "refresh", Node: "a", Arch: inv.Arch, Expected: inv.Fingerprint(), Release: "dev", Expires: time.Now().Add(time.Minute),
		Targets: []spec.KernelTarget{{Node: "a", Driver: "native"}}}
	if err := n.kernelReply(t.Context(), spec.Reply{Kernels: &spec.KernelReply{Task: task}}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); {
		if err := n.syncKernels(); err != nil {
			t.Fatal(err)
		}
		if n.kernels.state.Receipt != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if result := n.kernels.state.Receipt; result == nil || result.State != "succeeded" || result.ID != next {
		t.Fatal("refresh failed", result)
	}
	if e = n.kernelReply(t.Context(), spec.Reply{Kernels: &spec.KernelReply{Ack: next, Task: task}}); e != nil || n.kernels.done != nil {
		t.Fatal("duplicate action ran twice")
	}
}

func TestKernelAuthorizationIsLocal(t *testing.T) {
	for _, opts := range []Options{{}, {Updates: true}, {KernelActions: "install,invalid", AllowKernels: true}, {KernelActions: "install,install"}} {
		if len(kernelPermissions(opts)) != 0 {
			t.Fatal("unexpected implicit access")
		}
	}
	if grants := kernelPermissions(Options{KernelActions: "install, remove", AllowKernels: true}); !slices.Equal(grants, []string{"install", "remove"}) {
		t.Fatal(grants)
	}
	if len(kernelPermissions(Options{AllowKernels: true})) != 3 {
		t.Fatal("missing explicit grants")
	}
}

func TestKernelTransferRejectsRedirectAndCorruption(t *testing.T) {
	data := t.TempDir()
	var redirects int
	redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirects++; w.Write([]byte("forbidden")) }))
	defer redirect.Close()
	for _, mode := range []string{"redirect", "bad", "cancel", "offline"} {
		t.Run(mode, func(t *testing.T) {
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "redirect" {
					http.Redirect(w, r, redirect.URL, http.StatusFound)
					return
				}
				w.Write([]byte("damaged"))
			}))
			defer s.Close()
			sum := sha256.Sum256([]byte("trusted"))
			task := spec.KernelCommand{ID: rand.Text(), Release: "dev", Manifest: hex.EncodeToString(sum[:]), Arch: "arm64"}
			source := kernelSource{client: *s.Client(), origin: s.URL, data: data}
			if mode == "offline" {
				source.local = t.TempDir()
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "cancel" {
				cancel()
			}
			if _, e := source.archive(ctx, task); e == nil || mode == "bad" && !errors.Is(e, errKernelDigest) {
				t.Fatalf("unexpected source result %v", e)
			}
			files, e := os.ReadDir(data)
			if e != nil || len(files) > 0 {
				t.Fatal("partial transfers retained", files)
			}
		})
	}
	if redirects != 0 {
		t.Fatal("followed untrusted redirect")
	}
	if v := kernelPermissions(Options{KernelActions: strings.Repeat("x", 512)}); len(v) > 0 {
		t.Fatal("invalid grant")
	}
}

func TestKernelDownloadsFollowAuthorizedManagementRoutes(t *testing.T) {
	visited := make(chan string, 3)
	server := func(label string) *httptest.Server {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/SHA256SUMS") || !strings.HasPrefix(r.URL.Path, "/api/v2/node/kernel-packages/") {
				t.Error("unexpected package path")
				http.NotFound(w, r)
				return
			}
			visited <- label
			w.Write([]byte(label))
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	primary, backup, direct := server("primary"), server("backup"), server("direct")
	n := Node{o: Options{Controller: direct.URL}, client: primary.Client()}
	n.managementRelay.client = managementRouteState{Paths: []spec.ManagementEndpoint{{ID: "a", Endpoint: primary.URL}, {ID: "b", Endpoint: backup.URL}}, Active: "a"}
	first := n.kernelDownloadSource()
	n.managementRelay.client.Active = "b"
	n.client = backup.Client()
	second := n.kernelDownloadSource()
	n.managementRelay.client = managementRouteState{Direct: direct.URL}
	n.client = direct.Client()
	for label, source := range map[string]kernelSource{"primary": first, "backup": second, "direct": n.kernelDownloadSource()} {
		digest := sha256.Sum256([]byte(label))
		var body strings.Builder
		task := spec.KernelCommand{ID: rand.Text(), Release: "dev"}
		if err := source.fetch(t.Context(), task, "SHA256SUMS", hex.EncodeToString(digest[:]), &body); err != nil {
			t.Fatal(err)
		}
		if <-visited != label || body.String() != label {
			t.Fatal("package bypassed active transport")
		}
	}
}
