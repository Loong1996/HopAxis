package updatecenter

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func recoveryFile(t *testing.T, name, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(name, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// This is a local stand-in for the controller. Only the supervisor, child
// lifecycle, offline staging and mailbox are real. No ports are opened.
func recoveryProgram(version string) string {
	return fmt.Sprintf(`#!/bin/sh
if [ "$1" = version ]; then echo %s; exit 0; fi
[ "$HOPAXIS_CONTROLLER_CHILD" = 1 ] && [ "$1" = controller ] || exit 1
echo %s >> "$2"
exec /bin/sleep 45
`, version, version)
}

func TestRecoveryNativeRollback(t *testing.T) {
	if !slices.Contains([]string{"amd64", "arm64", "armv7"}, Arch()) {
		t.Skip("no native release for this architecture")
	}
	const old, next = "v2.1.0", "v2.2.0"
	h, _ := testHost(t)
	h.mode, h.Packages = Native, t.TempDir()
	log := filepath.Join(t.TempDir(), "starts")
	n := &native{home: h.StateDir, version: old, packages: h.Packages, args: []string{"controller", log}}
	h.platform = n
	for _, dir := range []string{n.home, filepath.Join(n.packages, next)} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	recoveryFile(t, n.binary(old), recoveryProgram(old), 0700)
	digest, err := hashFile(n.binary(old))
	if err != nil {
		t.Fatal(err)
	}
	h.record = journal{Identity: n.identity(), Active: artifact{old, digest}}
	if err = h.persist(); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(n.packages, next)
	program := recoveryProgram(next)
	asset := "hopaxis-linux-" + Arch()
	recoveryFile(t, filepath.Join(src, asset), program, 0600)
	recoveryFile(t, filepath.Join(src, "SHA256SUMS"), fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(program)), asset), 0600)

	defer runTestHost(t, h)()
	waitStarts := func(phase string, versions ...string) {
		t.Helper()
		hostStatus(t, h, func(st Status) bool {
			raw, err := os.ReadFile(log)
			return err == nil && st.Phase == phase && slices.Equal(strings.Fields(string(raw)), versions)
		})
	}
	waitStarts(Idle, old)
	id := testRequest(t, h, "upgrade", next)
	replyToHost(t, h, Prepare, nil)
	waitStarts(Switch, old, next)
	replyToHost(t, h, Switch, nil)
	assertOutcome(t, h, id, "succeeded", next, old)

	// A rollback copy writable by the group must fail before stopping the
	// current service or even asking it to prepare a backup.
	if err = os.Chmod(n.binary(old), 0720); err != nil {
		t.Fatal(err)
	}
	id = testRequest(t, h, "rollback", "")
	checked := hostStatus(t, h, func(st Status) bool {
		_, done := st.Find(id)
		return done || st.Phase == Prepare
	})
	if checked.Phase == Prepare {
		t.Fatal("requested a backup despite unusable rollback copy")
	}
	if st := assertOutcome(t, h, id, "failed", next, old); st.History[0].Backup != "" {
		t.Fatal("unusable copy received a backup")
	}
	if err = os.Chmod(n.binary(old), 0700); err != nil {
		t.Fatal(err)
	}
	id = testRequest(t, h, "rollback", "")
	replyToHost(t, h, Prepare, nil)
	waitStarts(Switch, old, next, old)
	replyToHost(t, h, Switch, nil)
	assertOutcome(t, h, id, "succeeded", old, next)
}

func TestRecoveryRestartBoundaries(t *testing.T) {
	for _, switching := range []bool{false, true} {
		t.Run(fmt.Sprintf("switching=%t", switching), func(t *testing.T) {
			h, rt := testHost(t)
			if err := os.Mkdir(h.StateDir, 0700); err != nil {
				t.Fatal(err)
			}
			req := Request{ID: rand.Text(), Role: h.Role, Action: "upgrade", From: rt.active.Version, Target: "v2.2.0", Created: time.Now().UTC(), Generation: rand.Text()}
			prev := artifact{"v2.0.0", "saved"}
			h.record = journal{Identity: rt.identity(), Active: rt.active, Previous: prev, Pending: &transaction{Request: req, Switching: switching}}
			backup := ""
			if switching {
				backup = "controller-" + req.ID + ".db"
				h.record.Pending.Backup = backup
				rt.active = artifact{req.Target, "unconfirmed"}
			}
			if err := h.persist(); err != nil {
				t.Fatal(err)
			}
			restart := func() *Host {
				return &Host{Bridge: h.Bridge, StateDir: h.StateDir, Role: h.Role, mode: h.mode, platform: rt, clock: h.clock, timeout: h.timeout}
			}
			outcome := "failed"
			if switching {
				// Even a failed recovery must leave the switch journal intact.
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() { done <- restart().run(ctx) }()
				replyToHost(t, h, Recover, errors.New("not healthy"))
				select {
				case err := <-done:
					if err == nil {
						t.Fatal("unconfirmed fallback reported success")
					}
				case <-time.After(5 * time.Second):
					t.Fatal("fallback did not stop")
				}
				st, err := Read(h.Bridge, h.Role)
				if err != nil || st.Phase != Blocked || st.Task == nil || st.Task.ID != req.ID || len(st.History) != 0 {
					t.Fatalf("lost blocked task: %+v, %v", st, err)
				}
				outcome = "reverted"
			}
			again := restart()
			defer runTestHost(t, again)()
			if switching {
				// The previous failure proof must not match this new challenge.
				replyToHost(t, again, Recover, nil)
			}
			st := assertOutcome(t, again, req.ID, outcome, req.From, prev.Version)
			if len(st.History) != 1 || st.History[0].Backup != backup || st.Generation == req.Generation {
				t.Fatalf("incorrect terminal state: %+v", st)
			}
			var wantStarts []string
			if switching {
				wantStarts = []string{req.From, req.From}
			}
			if !slices.Equal(rt.starts, wantStarts) {
				t.Fatal("unexpected replacements", rt.starts)
			}
			if err := Submit(h.Bridge, h.Role, req.From, req.Action, req.Target, req.ID, st.Generation); !errors.Is(err, ErrStale) {
				t.Fatalf("completed request accepted again: %v", err)
			}
		})
	}
}

// No Docker binary or daemon is involved. The fixture records the exact
// arguments, and serves only locally generated inspect/config responses.
func recoveryCompose(t *testing.T) (*composePlatform, artifact, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	d := &composePlatform{DockerConfig: DockerConfig{Project: "one", Service: "edge", Role: Node,
		Files: []string{filepath.Join(dir, "compose.yaml")}, Bridge: filepath.Join(dir, "mailbox"), StateDir: dir},
		docker: filepath.Join(dir, "compose-fixture")}
	a := artifact{"v2.3.0", "sha256:" + strings.Repeat("a", 64)}
	tag := "hopaxis-local-update:" + strings.Repeat("a", 64)
	recoveryFile(t, d.docker, `#!/bin/sh
printf '%s\n' "$*" >> calls
case "$*" in
  "compose "*" ps -q edge") echo 1111111111111111111111111111111111111111111111111111111111111111 ;;
  "container inspect "*) /bin/cat container.json ;;
  "image inspect "*) /bin/cat image.json ;;
  "image tag "*) exit 0 ;;
  "compose "*" config --format json") /bin/cat config.json ;;
  "compose "*" up "*) exit 0 ;;
  *) exit 1 ;;
esac
`, 0700)
	recoveryFile(t, filepath.Join(dir, "container.json"), fmt.Sprintf(`[{
	"Image":%q,"State":{"Running":true},
	"Config":{"Cmd":["node"],"Entrypoint":["/usr/local/bin/hopaxis"],
	"Labels":{"com.docker.compose.project":"one","com.docker.compose.service":"edge"},
	"Env":["HOPAXIS_DATA=/data","HOPAXIS_UPDATE_BRIDGE=/run/hopaxis-update"]},
	"Mounts":[{"Type":"volume","Name":"one_data","Destination":"/data","RW":true},
	{"Type":"bind","Source":%q,"Destination":"/run/hopaxis-update","RW":true}]}]`, a.Digest, d.Bridge), 0600)
	recoveryFile(t, filepath.Join(dir, "image.json"), fmt.Sprintf(`[{
	"Id":%q,"Os":"linux","Architecture":"arm64","Config":{"Entrypoint":["/usr/local/bin/hopaxis"],
	"Labels":{"org.opencontainers.image.version":%q,"org.opencontainers.image.source":"https://github.com/Loong1996/HopAxis"}}}]`, a.Digest, a.Version), 0600)
	cfg := fmt.Sprintf(`{"services":{"edge":{"image":%q,"command":["node"],
	"environment":{"HOPAXIS_UPDATE_BRIDGE":"/run/hopaxis-update"},
	"volumes":[{"target":"/data","source":"data","type":"volume"},
	{"target":"/run/hopaxis-update","source":%q,"type":"bind"}]}},
	"volumes":{"data":{"name":"one_data"}}}`, tag, d.Bridge)
	return d, a, cfg
}

func TestRecoveryComposePreservesService(t *testing.T) {
	d, a, cfg := recoveryCompose(t)
	if err := d.check(t.Context(), a); err != nil || d.dataMount != "volume:one_data" {
		t.Fatalf("original mount %q: %v", d.dataMount, err)
	}
	config := filepath.Join(d.StateDir, "config.json")
	for _, change := range [][2]string{
		{"one_data", "another_volume"},
		{`"node"`, `"controller"`},
		{`"target":"/data"`, `"target":"/data","read_only":true`},
		{d.Bridge, d.Bridge + "-other"},
	} {
		recoveryFile(t, config, strings.Replace(cfg, change[0], change[1], 1), 0600)
		if err := d.replace(t.Context(), a); err == nil {
			t.Fatalf("accepted unexpected service change %q", change)
		}
	}
	recoveryFile(t, config, cfg, 0600)
	if err := d.replace(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(d.StateDir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	want := "compose --project-name one --profile * -f " + d.Files[0] + " -f " + filepath.Join(d.StateDir, "image.override.json") + " up -d --no-deps --force-recreate --no-build --pull never edge"
	var ups []string
	for line := range strings.Lines(string(raw)) {
		if strings.Contains(line, " up ") {
			ups = append(ups, strings.TrimSpace(line))
		}
	}
	if !slices.Equal(ups, []string{want}) {
		t.Fatalf("unexpected recreation commands: %q", ups)
	}
}

func TestRecoverySQLiteBackupBoundaries(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "node.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE kv(k TEXT PRIMARY KEY,v TEXT); INSERT INTO kv VALUES ('identity','original')"); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(dir, "update-backups")
	id := "snapshot00"
	if _, err = SQLiteBackup(t.Context(), db, dir, Controller, id); err == nil {
		t.Fatal("accepted node identity for controller backup")
	}
	if err = os.Chmod(base, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = SQLiteBackup(t.Context(), db, dir, Node, id); err == nil {
		t.Fatal("non-private directory accepted")
	}
	if err = os.Chmod(base, 0700); err != nil {
		t.Fatal(err)
	}
	recoveryFile(t, filepath.Join(base, "controller-"+id+".db"), "other role", 0600)
	recoveryFile(t, filepath.Join(base, "manual.db"), "manual", 0600)
	for i := 0; i < 6; i++ {
		name, err := SQLiteBackup(t.Context(), db, dir, Node, fmt.Sprintf("snapshot%02d", i))
		if err != nil {
			t.Fatal(err)
		}
		at := time.Unix(1000+int64(i), 0)
		if err := os.Chtimes(filepath.Join(base, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec("UPDATE kv SET v='newer'"); err != nil {
		t.Fatal(err)
	}
	if _, err = SQLiteBackup(t.Context(), db, dir, Node, "snapshot05"); err == nil {
		t.Fatal("existing snapshot overwritten")
	}
	files, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range files {
		names = append(names, f.Name())
	}
	if !slices.Equal(names, []string{"controller-snapshot00.db", "manual.db", "node-snapshot01.db", "node-snapshot02.db", "node-snapshot03.db", "node-snapshot04.db", "node-snapshot05.db"}) {
		t.Fatal("unexpected backup retention", names)
	}
	snap, err := sql.Open("sqlite", filepath.Join(base, "node-snapshot05.db")+"?mode=ro&immutable=1")
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	for source, want := range map[*sql.DB]string{snap: "original", db: "newer"} {
		var got string
		if err := source.QueryRow("SELECT v FROM kv WHERE k='identity'").Scan(&got); err != nil || got != want {
			t.Fatalf("identity = %q, want %q, error %v", got, want, err)
		}
	}
}
