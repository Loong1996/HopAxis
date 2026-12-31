package node

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

func TestUpdateMirrorsCapability(t *testing.T) {
	t.Setenv("HOPAXIS_MIRRORS", "https://mirror.example/sensitive")
	n := Node{}
	check := func(updates, mirror bool) {
		t.Helper()
		var r spec.Report
		n.maintenanceReport(&r)
		drivers := r.Status.Drivers
		if !slices.Contains(drivers, "maint-v1") || slices.Contains(drivers, "updates-v1") != updates ||
			slices.Contains(drivers, "update-mirrors-v1") != mirror || strings.Contains(strings.Join(drivers, ","), "sensitive") {
			t.Fatalf("unexpected capabilities %v", drivers)
		}
	}
	check(false, false)
	n.o.Updates = true
	check(true, true)
	n.o.PackageDir = "/offline"
	check(true, false)
	n.o.PackageDir = ""
	t.Setenv("HOPAXIS_MIRRORS", "")
	check(true, false)
}

func TestUpdateRequiresNegotiatedMaintenance(t *testing.T) {
	// A previous heartbeat is not permission to start a new download.
	n := Node{features: []string{"maint-v1", spec.DeliveryFeature}}
	task := spec.Maintenance{ID: "missing-maint", Action: "upgrade", Version: "v2.4.0", Expires: time.Now().Add(time.Minute)}
	defer n.download.close()
	done, err := n.applyUpdate(t.Context(), task, spec.Reply{Maintenance: &task, Features: []string{spec.DeliveryFeature}})
	if !done || err == nil || n.download.id != "" {
		t.Fatal("missing maintenance grant started prefetch or staging")
	}
}

func TestManagedMirrorUpgradeAndRollback(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("production update guard requires Linux")
	}
	dir := t.TempDir()
	db, err := persist.Open(dir, "node", "")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const before, after = "v2.2.0", "v2.3.1"
	const program = "#!/bin/sh\n[ \"$1\" = version ] && echo " + after + "\n"
	asset := "hopaxis-linux-" + runtime.GOARCH
	if runtime.GOARCH == "arm" {
		asset += "v7"
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(program)), asset)
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(raw)))
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/" + after + "/SHA256SUMS":
			io.WriteString(w, raw)
		case "/releases/" + after + "/SHA256SUMS.sig":
			io.WriteString(w, sig)
		case "/releases/" + after + "/" + asset:
			io.WriteString(w, program)
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	// The updater clones the default transport. Trust only the loopback fixture.
	original := http.DefaultTransport
	http.DefaultTransport = srv.Client().Transport
	defer func() { http.DefaultTransport = original }()
	t.Setenv("HOPAXIS_MANAGED_CHILD", "1")
	t.Setenv("HOPAXIS_MIRROR_ONLY", "1")
	t.Setenv("HOPAXIS_MIRRORS", srv.URL+"/releases")
	t.Setenv("HOPAXIS_CACHE_DIR", "")
	t.Setenv("HOPAXIS_SUMS_FILE", "")
	t.Setenv("HOPAXIS_SUMS_SHA256", "")
	t.Setenv("HOPAXIS_RELEASE_KEY", "")

	n := Node{db: db, proxy: "direct", features: []string{"maint-v1"}, o: Options{ID: "test", Updates: true, Version: before}}
	n.o.Driver.DataDir = dir
	if err := persist.Save(db, "identity", enrollment{ID: "test"}); err != nil {
		t.Fatal(err)
	}
	task := &spec.Maintenance{ID: "no-trust", Action: "upgrade", Node: "test", Version: after, Expires: time.Now().Add(time.Minute)}
	// Match the real legacy controller reply, without update-delivery-v1.
	reply := spec.Reply{Maintenance: task, Features: []string{"maint-v1"}}
	receipt := func(wantError bool) {
		t.Helper()
		var r spec.Report
		n.maintenanceReport(&r)
		got := r.Maintenance
		if got == nil || got.ID != task.ID || got.Version != n.o.Version || (got.Error != "") != wantError ||
			len(got.Error) > 256 || strings.Contains(got.Error, srv.URL) {
			t.Fatalf("invalid receipt: %+v", got)
		}
		if err := n.maintain(t.Context(), spec.Reply{MaintenanceAck: task.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if err := n.maintain(t.Context(), reply); err != nil {
		t.Fatal(err)
	}
	receipt(true)
	if _, err := os.Stat(filepath.Join(dir, "update.json")); !os.IsNotExist(err) {
		t.Fatal("missing trust created a candidate")
	}
	t.Setenv("HOPAXIS_RELEASE_KEY", base64.StdEncoding.EncodeToString(pub))
	for _, action := range []string{"upgrade", "rollback"} {
		task.ID, task.Action = "test-"+action, action
		if action == "rollback" {
			task.Version = ""
			t.Setenv("HOPAXIS_MIRRORS", "invalid")
		}
		if err := n.maintain(t.Context(), reply); !errors.Is(err, updater.ErrRestart) {
			var r spec.Report
			n.maintenanceReport(&r)
			t.Fatalf("%s did not stage: %v, receipt: %+v", action, err, r.Maintenance)
		}
		// Simulate the supervisor starting the candidate and its first
		// successful controller exchange, without starting a real Node.
		if err := updater.Ready(dir); err != nil {
			t.Fatal(err)
		}
		if action == "upgrade" {
			n.o.Version = after
		} else {
			n.o.Version = before
		}
		if err := n.maintain(t.Context(), reply); err != nil {
			t.Fatal(err)
		}
		receipt(false)
	}
}
