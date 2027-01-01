package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

// No root, Docker or system service. Use real file copies, digest records,
// locks and atomic renames; substitute only systemd and ELF version execution.
type supervisorFixture struct {
	t       *testing.T
	s       *supervisorSite
	v       updatecenter.Status
	active  bool
	failure string
	count   int
	changes []string
}

func (f *supervisorFixture) put(path, value string, mode os.FileMode) {
	f.t.Helper()
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		f.t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte(value), mode); e != nil {
		f.t.Fatal(e)
	}
}
func (f *supervisorFixture) status() {
	b, e := json.Marshal(f.v)
	if e != nil {
		f.t.Fatal(e)
	}
	f.put(f.s.base+"/mailbox/status.json", string(b), 0644)
}
func (f *supervisorFixture) run(_ context.Context, command string, args ...string) (string, error) {
	s := f.s
	if command != "/usr/bin/systemctl" && command != "/bin/systemctl" || len(args) < 5 || args[4] != filepath.Base(s.unit) {
		f.t.Fatalf("unexpected command %q %q", command, args)
	}
	switch args[0] {
	case "show":
		pid, active := "0", "inactive"
		if f.active {
			pid, active = "998", "active"
		}
		drop := ""
		if f.failure == "custom" {
			drop = "/etc/extra.conf"
		}
		return "MainPID=" + pid + "\nActiveState=" + active + "\nLoadState=loaded\nFragmentPath=" + s.unit + "\nDropInPaths=" + drop + "\nNeedDaemonReload=no", nil
	case "stop":
		f.changes = append(f.changes, "stop")
		f.active = false
		f.v.Updated = time.Time{}
		if f.failure == "new-request" {
			f.put(s.base+"/mailbox/request.json", fmt.Sprintf(`{"role":%q,"generation":%q}`, s.role, f.v.Generation), 0644)
		}
	case "start":
		f.changes = append(f.changes, "start")
		f.count++
		if f.count == 1 && f.failure == "start" {
			return "", errors.New("simulated systemd failure")
		}
		f.active = true
		f.v.Updated = time.Now()
		if f.count != 1 || f.failure != "stale" {
			f.v.Generation = fmt.Sprintf("generation-%d", f.count)
		}
	default:
		f.t.Fatalf("unexpected service action %s", args[0])
	}
	f.status()
	return "", nil
}

func fakeSupervisor(t *testing.T, role string, upgraded bool) *supervisorFixture {
	t.Helper()
	root := t.TempDir()
	s := newSupervisorSite(root, role, root+"/usr/local/bin/hopaxis-cli")
	s.owner, s.containerUser = uint32(os.Geteuid()), uint32(os.Geteuid())
	s.limit = 30 * time.Millisecond
	f := &supervisorFixture{t: t, s: s, active: true}
	s.run = f.run
	s.version = func(_ context.Context, path string) (string, error) {
		raw, e := os.ReadFile(path)
		v := string(raw)
		if e != nil || !updatecenter.ValidVersion(v) {
			return "", errors.New("invalid fixture")
		}
		return v, nil
	}
	const old = "v2.10.0"
	const newV = "v2.11.0"
	f.put(s.candidate, newV, 0755)
	f.put(s.cliRecord(), supervisorHash(newV)+"\n", 0600)
	f.put(s.program, old, 0700)
	f.put(s.stamp, supervisorHash(old)+"\n", 0600)
	if err := os.MkdirAll(root+"/proc/998", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(s.program, root+"/proc/998/exe"); err != nil {
		t.Fatal(err)
	}
	f.put(root+"/proc/998/cmdline", strings.ReplaceAll(s.startCommand(), " ", "\x00")+"\x00", 0600)
	f.put(s.unit, s.unitText(), 0644)
	pin := strings.Repeat("b", 64)
	img := "sha256:" + strings.Repeat("c", 64)
	box := s.base + "/mailbox"
	if role == "node" {
		base := root + "/etc/hopaxis/.node-install/"
		f.put(root+"/etc/hopaxis/.installed-"+filepath.Base(s.unit), supervisorHash(s.unitText())+"\n", 0600)
		f.put(base+"request", "docker\n1\n"+old+"\n"+updatecenter.Arch()+"\nedge\nhttps://ctrl.example\n"+pin+"\n\n\n0\n0\n", 0600)
		f.put(base+"manifest", pin+"\n", 0600)
		f.put(base+"image", img+"\n", 0600)
		yaml := fmt.Sprintf(`{"services":{"node":{"image":"ghcr.io/loong1996/hopaxis:2.10.0","command":["node","--data","/data","--id","edge","--controller","https://ctrl.example","--fingerprint",%q],"environment":{"HOPAXIS_UPDATE_BRIDGE":"/run/hopaxis-update"},"volumes":[{"source":%q,"target":"/run/hopaxis-update"}]}}}`, pin, box)
		f.put(s.folder+"/compose.yaml", yaml, 0600)
		f.put(base+"compose.sha256", supervisorHash(yaml)+"\n", 0600)
	} else {
		marker := strings.Repeat("a", 32)
		yaml := "services:\n  controller:\n    image: ghcr.io/loong1996/hopaxis:2.10.0\n    labels:\n      io.hopaxis.install: \"" + marker + "\"\n"
		f.put(s.folder+"/compose.yaml", yaml, 0600)
		f.put(s.folder+"/.install", strings.Join([]string{marker, old, "full", "127.0.0.1", "9800", "-", pin, "1", img, supervisorHash(yaml)}, " ")+"\n", 0600)
		f.put(s.base+"/bridge.json", `{"services":{"controller":{"environment":{"HOPAXIS_UPDATE_BRIDGE":"/run/hopaxis-update"},"volumes":["`+box+`:/run/hopaxis-update"]}}}`+"\n", 0600)
	}
	current, container := old, ""
	if upgraded {
		current = newV
		img = "sha256:" + strings.Repeat("d", 64)
		container = strings.Repeat("e", 64)
		f.put(s.base+"/private/image.override.json", `{"services":{"`+role+`":{"image":"hopaxis-local-update:`+strings.TrimPrefix(img, "sha256:")+`","pull_policy":"never"}}}`, 0600)
	}
	id := "docker/" + s.project + "/" + role + "/" + role + "/" + s.files() + "/" + box
	f.put(s.base+"/private/journal.json", fmt.Sprintf(`{"Identity":%q,"Container":%q,"DataMount":"volume:%s-data","Active":{"Version":%q,"Digest":%q},"Pending":null}`, id, container, s.project, current, img), 0600)
	f.put(s.base+"/private/lock", "", 0600)
	f.put(s.base+"/source.env", "HOPAXIS_MIRROR_ONLY=1\n", 0600)
	f.v = updatecenter.Status{Role: role, Mode: "docker", Phase: "idle", Version: current, Generation: "previous-generation", Updated: time.Now()}
	f.status()
	return f
}

func (f *supervisorFixture) refresh(check bool) error {
	return f.s.refresh(f.t.Context(), &hostUpgrade{hostCommand: hostCommand{role: f.s.role, check: check, yes: true}})
}

func (f *supervisorFixture) checkVersion(v string) {
	f.t.Helper()
	p, e := f.s.plan(f.t.Context(), true)
	if e != nil || p.from != v || p.oldDigest != supervisorHash(v) {
		f.t.Fatal("unexpected service state", p, e)
	}
	for _, path := range []string{f.s.program, f.s.stamp} {
		names, e := filepath.Glob(filepath.Dir(path) + "/.supervisor-*")
		if _, err := os.Lstat(path + ".before-supervisor"); !os.IsNotExist(err) || e != nil || len(names) > 0 {
			f.t.Fatal("unexpected leftover", path, names, err)
		}
	}
}

func TestSupervisorRefresh(t *testing.T) {
	for _, role := range []string{"node", "controller"} {
		for _, upgraded := range []bool{false, true} {
			t.Run(fmt.Sprint(role, upgraded), func(t *testing.T) {
				f := fakeSupervisor(t, role, upgraded)
				before, e := f.s.plan(t.Context(), true)
				if e != nil {
					t.Fatal(e)
				}
				if e = f.refresh(true); e != nil || len(f.changes) > 0 {
					t.Fatal(e, f.changes)
				}
				f.checkVersion("v2.10.0")
				if e = f.refresh(false); e != nil {
					t.Fatal(e)
				}
				f.checkVersion("v2.11.0")
				after, e := f.s.plan(t.Context(), true)
				if e != nil || before.binding != after.binding || before.generation == after.generation || before.active != after.active {
					t.Fatal(e, before, after)
				}
				if e = f.refresh(false); e != nil || !reflect.DeepEqual(f.changes, []string{"stop", "start"}) {
					t.Fatal(e, f.changes)
				}
			})
		}
	}
}

func TestSupervisorRejectsUnexpectedState(t *testing.T) {
	cases := map[string]func(*supervisorFixture){
		"manual override":   func(f *supervisorFixture) { f.failure = "custom" },
		"runtime arguments": func(f *supervisorFixture) { f.put(f.s.root+"/proc/998/cmdline", "another-unit", 0600) },
		"wrong service":     func(f *supervisorFixture) { f.put(f.s.unit, "ExecStart=/bin/other", 0644) },
		"untrusted CLI":     func(f *supervisorFixture) { f.put(f.s.candidate, "v2.12.0", 0755) },
		"wrong owner mode": func(f *supervisorFixture) {
			if e := os.Chmod(f.s.program, 0777); e != nil {
				f.t.Fatal(e)
			}
		},
		"downgrade": func(f *supervisorFixture) {
			f.put(f.s.candidate, "v2.9.0", 0755)
			f.put(f.s.cliRecord(), supervisorHash("v2.9.0"), 0600)
		},
		"unbound previous": func(f *supervisorFixture) { f.put(f.s.stamp, strings.Repeat("f", 64), 0600) },
		"busy":             func(f *supervisorFixture) { f.v.Phase = "preparing"; f.status() },
		"queued": func(f *supervisorFixture) {
			f.put(f.s.base+"/mailbox/request.json", `{"role":"node","generation":"previous-generation"}`, 0644)
		},
		"expired":     func(f *supervisorFixture) { f.v.Updated = time.Now().Add(-time.Minute); f.status() },
		"binding":     func(f *supervisorFixture) { f.put(f.s.folder+"/compose.yaml", "changed", 0600) },
		"wrong role":  func(f *supervisorFixture) { f.v.Role = "controller"; f.status() },
		"stale files": func(f *supervisorFixture) { f.put(f.s.program+".before-supervisor", "protected", 0600) },
		"wrong arch": func(f *supervisorFixture) {
			p := f.s.root + "/etc/hopaxis/.node-install/request"
			req, _ := os.ReadFile(p)
			f.put(p, strings.Replace(string(req), "\n"+updatecenter.Arch()+"\n", "\nforeign\n", 1), 0600)
		},
		"pending": func(f *supervisorFixture) {
			p := f.s.base + "/private/journal.json"
			raw, _ := os.ReadFile(p)
			f.put(p, strings.Replace(string(raw), "null", "{}", 1), 0600)
		},
		"link": func(f *supervisorFixture) {
			p := f.s.folder + "/.env"
			if err := os.Symlink(f.s.candidate, p); err != nil {
				f.t.Fatal(err)
			}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := fakeSupervisor(t, "node", true)
			mutate(f)
			if e := f.refresh(false); e == nil || len(f.changes) != 0 {
				t.Fatal(e, f.changes)
			}
		})
	}
}

func TestSupervisorRestoresPrevious(t *testing.T) {
	for _, failure := range []string{"start", "stale", "new-request"} {
		t.Run(failure, func(t *testing.T) {
			f := fakeSupervisor(t, "controller", true)
			f.failure = failure
			if e := f.refresh(false); e == nil || !strings.Contains(e.Error(), "已恢复") {
				t.Fatal("did not withdraw", e)
			}
			f.checkVersion("v2.10.0")
			if !f.active {
				t.Fatal("supervisor stopped")
			}
		})
	}
}

func TestSupervisorLocalSelection(t *testing.T) {
	for _, args := range [][]string{
		{"update", "--supervisor"},
		{"update", "node", "--supervisor", "--native"},
		{"update", "controller", "--supervisor", "--dir", "/opt/other"},
		{"update", "node", "--supervisor", "--controller", "https://example.test"},
		{"update", "node", "--supervisor", "--version", "latest"},
	} {
		if err := Run(t.Context(), "v2.11.0", args); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
	f := fakeSupervisor(t, "controller", false)
	h := &hostUpgrade{hostCommand: hostCommand{role: f.s.role, yes: true}, version: "v2.12.0"}
	if err := f.s.refresh(t.Context(), h); err == nil || len(f.changes) > 0 {
		t.Fatal("version mismatch", err, f.changes)
	}
	f.put(f.s.folder+"/.panel-sums", "changed", 0600)
	if err := f.refresh(false); err == nil || len(f.changes) > 0 {
		t.Fatal("manifest changed", err, f.changes)
	}
}

func TestSupervisorProjectLock(t *testing.T) {
	f := fakeSupervisor(t, "node", true)
	lock, e := supervisorLock(f.s.folder, true)
	if e != nil {
		t.Fatal(e)
	}
	defer lock.Close()
	if e = f.refresh(false); !errors.Is(e, updatecenter.ErrBusy) || len(f.changes) > 0 {
		t.Fatal(e, f.changes)
	}
}
