package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// Opt-in only. Real workers come from a pinned package. The optional legacy
// probe is an independently checked version-output-only fixture in testdata/.
func TestKernelLinuxLifecycle(t *testing.T) {
	dir, pin := os.Getenv("HOPAXIS_KERNEL_TEST_DIR"), os.Getenv("HOPAXIS_KERNEL_TEST_PIN")
	if dir == "" || pin == "" {
		t.Skip("requires an isolated Linux guest and a locally approved dev release")
	}
	if !filepath.IsAbs(dir) || !distribution.ValidDigest(pin) {
		t.Fatal("invalid test source")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	arch := runtime.GOARCH
	if arch == "arm" {
		arch = "armv7"
	}
	pkg := "hopaxis-drivers-linux-" + arch + ".tar.gz"
	release := t.TempDir()
	if err = os.Mkdir(filepath.Join(release, "dev"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{distribution.ManifestName, distribution.DriverVersionsName, pkg} {
		f, e := distribution.OpenNodeFile(root, "dev", pin, name)
		if e != nil {
			t.Fatal(name, e)
		}
		b, e := io.ReadAll(f)
		f.Close()
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(release, "dev", name), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	scenarios := []string{"mtls", "offline"}
	if os.Getenv("HOPAXIS_KERNEL_TEST_LEGACY") != "" {
		scenarios = append(scenarios, "upgrade", "permissions")
	}
	if os.Getenv("HOPAXIS_KERNEL_TEST_CONTAINER") == "1" {
		var fs unix.Statfs_t
		if e := unix.Statfs("/", &fs); e != nil || os.Getuid() != 65532 || fs.Flags&unix.ST_RDONLY == 0 {
			t.Fatal("test requires a non-root read-only container")
		}
		t.Log("verified read-only root and UID 65532")
	}
	for _, scenario := range scenarios {
		t.Run(scenario, func(t *testing.T) { runKernelLinux(t, release, pin, scenario) })
	}
}

func runKernelLinux(t *testing.T, release, pin, scenario string) {
	offline := scenario == "offline"
	opt := Options{Version: "dev", DataDir: t.TempDir(), Password: "testing-credential-2026"}
	if !offline {
		opt.ReleaseDir = release
	}
	s, err := Open(opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	c := spec.Catalog{Nodes: []spec.Node{{ID: "a", Name: "Kernel lab", Bind: "127.0.0.1", Address: "127.0.0.1"}}}
	base := submit(t, s, c, 0)
	guest := testConsole(t, s)
	admin := guest.login(t)
	reg, err := s.registration("a", false)
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	token := filepath.Join(data, "enrollment-token")
	if err = os.WriteFile(token, []byte(reg["token"].(string)), 0600); err != nil {
		t.Fatal(err)
	}
	optNode := node.Options{ID: "a", Version: "dev", Controller: strings.TrimSuffix(guest.base, "/api/v2"), TokenFile: token,
		Fingerprint: s.Fingerprint(), AllowKernels: true, KernelManifest: pin, Driver: driver.Options{DataDir: data,
			RealmPath: filepath.Join(data, "absent-realm"), GOSTPath: filepath.Join(data, "absent-gost")}}
	if offline {
		optNode.PackageDir = release
	}
	var legacy []byte
	if scenario == "upgrade" || scenario == "permissions" {
		legacy, err = os.ReadFile(os.Getenv("HOPAXIS_KERNEL_TEST_LEGACY"))
		digest := sha256.Sum256(legacy)
		if err != nil || hex.EncodeToString(digest[:]) != os.Getenv("HOPAXIS_KERNEL_TEST_LEGACY_SHA") {
			t.Fatal("expected the approved version-only test fixture")
		}
		optNode.AllowKernels = false
		optNode.KernelActions = "upgrade"
		mode := os.FileMode(0500)
		if scenario == "permissions" {
			mode = 0400
		}
		for _, path := range []string{optNode.Driver.RealmPath, optNode.Driver.GOSTPath} {
			if err = os.WriteFile(path, legacy, mode); err != nil {
				t.Fatal(err)
			}
		}
	}
	start := func() func() {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- node.Run(ctx, optNode) }()
		return func() {
			cancel()
			if e := <-done; e != nil {
				t.Error(e)
			}
		}
	}
	stop := start()
	defer func() { stop() }()
	wait := func(label string, ready func(kernelDirectory) bool) kernelDirectory {
		t.Helper()
		var d kernelDirectory
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); {
			d = kernelAPI[kernelDirectory](t, admin, "GET /kernels?node=a", nil, 200)
			if len(d.Nodes) == 1 && ready(d) {
				return d
			}
			time.Sleep(150 * time.Millisecond)
		}
		t.Fatalf("timeout %s: %+v", label, d)
		return d
	}
	installed := func(d kernelDirectory) bool {
		if !d.Nodes[0].Supported {
			return false
		}
		for _, name := range []string{"realm", "gost"} {
			item, _ := d.Nodes[0].Find(name)
			if !item.Managed || item.Version != driver.KernelVersion(name) || item.State != "ready" {
				return false
			}
		}
		return true
	}
	execute := func(action, want string, names ...string) kernelDirectory {
		t.Helper()
		job := queueKernelTest(t, admin, action, names...)
		if action == "install" && !offline {
			resp, e := guest.http.Get(guest.base + "/node/kernel-packages/" + job.ID + "/SHA256SUMS")
			if e != nil {
				t.Fatal(e)
			}
			resp.Body.Close()
			if resp.StatusCode != 404 {
				t.Fatalf("unauthenticated package access %d", resp.StatusCode)
			}
		}
		result := wait(action, func(d kernelDirectory) bool {
			for _, item := range d.Tasks {
				if item.ID != job.ID || item.Status == "pending" || item.Status == "running" {
					continue
				}
				if item.Status != want {
					t.Fatalf("%s got %s (%s)", action, item.Status, item.Error)
				}
				return true
			}
			return false
		})
		t.Logf("%s %v -> %s", action, names, want)
		return result
	}
	wait("negotiation", func(d kernelDirectory) bool { return d.Nodes[0].Supported })
	if e := os.WriteFile(token, nil, 0600); e != nil {
		t.Fatal(e)
	}
	if legacy != nil {
		expected, action := "incompatible", "upgrade"
		if scenario == "permissions" {
			expected, action = "permission", "repair"
		}
		before := kernelAPI[kernelDirectory](t, admin, "GET /kernels?node=a", nil, 200)
		for _, name := range []string{"realm", "gost"} {
			item, ok := before.Nodes[0].Find(name)
			if !ok || item.State != expected || item.Managed {
				t.Fatal("unexpected legacy diagnosis", item)
			}
			t.Logf("%s version-only fixture -> %s %s", name, item.State, item.Version)
		}
		requirements, err := s.kernelRequirements(s.db, spec.Plan{Listeners: []spec.Listener{{NodeID: "a", Driver: "realm"}, {NodeID: "a", Driver: "gost"}}})
		if err != nil || len(requirements) != 2 {
			t.Fatal(requirements, err)
		}
		for _, row := range requirements {
			if row.CanInstall || !row.CanRefresh || row.CanUpgrade != (scenario == "upgrade") {
				t.Fatal("wrong scoped actions", row)
			}
		}
		original := func() {
			for _, path := range []string{optNode.Driver.RealmPath, optNode.Driver.GOSTPath} {
				b, e := os.ReadFile(path)
				if e != nil || sha256.Sum256(b) != sha256.Sum256(legacy) {
					t.Fatal("unmanaged binary was changed", e)
				}
			}
		}
		archive := filepath.Join(release, "dev", "hopaxis-drivers-linux-"+before.Nodes[0].Arch+".tar.gz")
		approved, e := os.ReadFile(archive)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(archive, []byte("tamper test"), 0600); e != nil {
			t.Fatal(e)
		}
		failed := execute(action, "failed", "realm", "gost")
		original()
		for _, name := range []string{"realm", "gost"} {
			item, _ := failed.Nodes[0].Find(name)
			if item.State != expected || item.Managed {
				t.Fatal("failed upgrade selected a new worker", item)
			}
		}
		if e = os.WriteFile(archive, approved, 0600); e != nil {
			t.Fatal(e)
		}
		success := execute(action, "succeeded", "realm", "gost")
		if !installed(success) {
			t.Fatal("real compatible versions not active")
		}
		original()
		for _, name := range []string{"realm", "gost"} {
			item, _ := success.Nodes[0].Find(name)
			if item.Previous != "" {
				t.Fatal("incompatible predecessor offered for rollback")
			}
			kernelAPI[kernelPreview](t, admin, "POST /kernels/preview", kernelRequest{Action: "rollback", Targets: []spec.KernelTarget{{Node: "a", Driver: name}}}, 409)
			t.Logf("real %s %s ready; original fixture preserved and not offered for rollback", name, item.Version)
		}
		return
	}
	first := execute("install", "succeeded", "realm", "gost")
	if !installed(first) {
		t.Fatal("driver versions were not reported")
	}
	initial, _ := first.Nodes[0].Find("realm")
	if !strings.HasPrefix(initial.Path, data+string(os.PathSeparator)) {
		t.Fatal("worker outside private data")
	}
	if offline {
		execute("remove", "succeeded", "realm", "gost")
		return
	}

	// Restart against the same database and empty token file.
	prior := first.Nodes[0].Checked
	stop()
	stop = start()
	wait("restart", func(d kernelDirectory) bool { return d.Nodes[0].Checked.After(prior) && installed(d) })
	tcp := func() net.Listener {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { l.Close() })
		return l
	}
	echo, entry := tcp(), tcp()
	go func() {
		for {
			conn, e := echo.Accept()
			if e != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				c.SetDeadline(time.Now().Add(8 * time.Second))
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()
	addr := entry.Addr().String()
	port := entry.Addr().(*net.TCPAddr).Port
	entry.Close()
	c.Nodes[0].Pool = strconv.Itoa(port)
	c.Templates = []spec.Template{{ID: "realm", Protocol: "tcp", Driver: "realm", Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "a"}}}}
	c.Services = []spec.Service{{ID: "echo", TemplateID: "realm", Target: echo.Addr().String(), Port: port}}
	applied := submit(t, s, c, base.Revision)
	use := func(count int) {
		wait("listener", func(d kernelDirectory) bool {
			item, _ := d.Nodes[0].Find("realm")
			return item.Active == count && item.State == "ready"
		})
	}
	roundTrip := func() {
		t.Helper()
		conn, e := net.DialTimeout("tcp4", addr, 3*time.Second)
		if e != nil {
			t.Fatal(e)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(4 * time.Second))
		const msg = "authenticated kernel switchover"
		if _, e = conn.Write([]byte(msg)); e != nil {
			t.Fatal(e)
		}
		response := make([]byte, len(msg))
		if _, e = io.ReadFull(conn, response); e != nil || string(response) != msg {
			t.Fatal("loopback forwarding failure", e)
		}
	}
	use(1)
	roundTrip()
	kernelAPI[kernelPreview](t, admin, "POST /kernels/preview", kernelRequest{Action: "remove", Targets: []spec.KernelTarget{{Node: "a", Driver: "realm"}}}, 409)
	// Damage only this test's private copy of the release asset. Its declared
	// digest stays fixed, so no worker or listener should be replaced.
	archive := filepath.Join(release, "dev", "hopaxis-drivers-linux-"+first.Nodes[0].Arch+".tar.gz")
	approved, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(archive, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	failed := execute("repair", "failed", "realm")
	retained, _ := failed.Nodes[0].Find("realm")
	if retained.Path != initial.Path {
		t.Fatal("damaged package changed the selected kernel")
	}
	roundTrip()
	if err = os.WriteFile(archive, approved, 0600); err != nil {
		t.Fatal(err)
	}
	switched := execute("repair", "succeeded", "realm")
	current, _ := switched.Nodes[0].Find("realm")
	if current.Path == initial.Path || current.Previous == "" {
		t.Fatal("no retained backup")
	}
	roundTrip()
	// Damage only the private guest's inactive backup. A failed rollback may
	// not displace the working binary, active worker or any of its listeners.
	backup, err := os.ReadFile(initial.Path)
	sum := sha256.Sum256(backup)
	if err != nil || hex.EncodeToString(sum[:]) != initial.Digest {
		t.Fatal("untrusted backup")
	}
	if err = os.WriteFile(initial.Path, []byte("broken backup"), 0700); err != nil {
		t.Fatal(err)
	}
	execute("rollback", "failed", "realm")
	roundTrip()
	if err = os.WriteFile(initial.Path, backup, 0700); err != nil {
		t.Fatal(err)
	}
	restored := execute("rollback", "succeeded", "realm")
	selected, _ := restored.Nodes[0].Find("realm")
	if selected.Path != initial.Path {
		t.Fatal("rollback did not restore original worker")
	}
	roundTrip()
	c.Templates, c.Services = nil, nil
	submit(t, s, c, applied.Revision)
	use(0)
	removed := execute("remove", "succeeded", "realm", "gost")
	for _, name := range []string{"realm", "gost"} {
		item, _ := removed.Nodes[0].Find(name)
		if item.Managed || item.State != "missing" {
			t.Fatal("worker still present", name)
		}
	}
}
