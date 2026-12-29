package updatecenter

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRollbackPackageDirUnavailable(t *testing.T) {
	h, rt := testHost(t)
	if err := os.Mkdir(h.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	h.Packages = filepath.Join(t.TempDir(), "unmounted")
	h.mode = Native
	h.record = journal{Identity: rt.identity(), Active: rt.active, Pending: &transaction{Request: Request{Role: Controller, ID: "recovery01", From: rt.active.Version, Action: "upgrade", Target: "v2.2.0"}, Switching: true, Backup: "controller-recovery01.db"}}
	if err := h.persist(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err := h.run(ctx)
	if len(rt.starts) == 0 {
		t.Errorf("missing release source prevented local recovery: %v", err)
	}
}

func TestRollbackComposeDataSelection(t *testing.T) {
	d, a, cfg := recoveryCompose(t)
	if err := d.check(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string][2]string{
		"data-env":          {`"environment":{`, `"environment":{"HOPAXIS_DATA":"/data/fresh",`},
		"data-arg":          {`"command":["node"]`, `"command":["node","--data","/data/fresh"]`},
		"bridge-arg":        {`"command":["node"]`, `"command":["node","--update-bridge=/data/mail"]`},
		"short-form":        {`"command":["node"]`, `"command":["node","-data=/fresh"]`},
		"bridge-short":      {`"command":["node"]`, `"command":["node","-update-bridge","/new"]`},
		"mixed-supervisors": {`"command":["node"]`, `"command":["node","--allow-updates"]`},
		"entrypoint":        {`"command":["node"]`, `"command":["node"],"entrypoint":["/bin/sh"]`},
	} {
		t.Run(name, func(t *testing.T) {
			updated := strings.Replace(cfg, change[0], change[1], 1)
			if cfg == updated {
				t.Fatal("bad fixture")
			}
			recoveryFile(t, filepath.Join(d.StateDir, "config.json"), updated, 0600)
			recoveryFile(t, filepath.Join(d.StateDir, "calls"), "", 0600)
			err := d.replace(t.Context(), a)
			calls, e := os.ReadFile(filepath.Join(d.StateDir, "calls"))
			if e != nil {
				t.Fatal(e)
			}
			if err == nil || strings.Contains(string(calls), " up ") {
				t.Errorf("replacement reached simulated up after %s drift", name)
			}
		})
	}
}

func TestRollbackPrepareProof(t *testing.T) {
	h, _ := testHost(t)
	h.record = journal{Active: artifact{"v2.1.0", "original"}, Pending: &transaction{Request: Request{Role: Controller, ID: "current01", Action: "upgrade", Target: "v2.2.0"}}}
	st, err := h.publish(Prepare, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, backup := range []string{"node-snapshot01.db", "controller-unrelated.db", "controller-current01.db", "controller-current01.age"} {
		if err := Acknowledge(h.Bridge, st, st.Version, backup, nil); err != nil {
			t.Fatal(err)
		}
		got, err := h.waitProof(t.Context(), st)
		want := strings.HasPrefix(backup, "controller-current01.")
		if (err == nil) != want {
			t.Errorf("accepted %q: %v, want accepted=%t", got, err, want)
		}
	}
}

func TestRollbackMissingExecuteBit(t *testing.T) {
	n := &native{home: t.TempDir()}
	version := "v2.2.0"
	recoveryFile(t, n.binary(version), recoveryProgram(version), 0700)
	hash, err := hashFile(n.binary(version))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(n.binary(version), 0600); err != nil {
		t.Fatal(err)
	}
	if err := n.verify(t.Context(), artifact{version, hash}); err == nil {
		t.Error("non-executable backup qualified for replacement")
	}
}

func TestRollbackRetryAfterRollback(t *testing.T) {
	const old, prev = "v2.1.0", "v2.2.0"
	h, _ := testHost(t)
	h.mode, h.Packages = Native, t.TempDir()
	n := &native{home: h.StateDir, version: old, packages: h.Packages, args: []string{"controller", filepath.Join(t.TempDir(), "starts")}}
	h.platform = n
	for _, dir := range []string{n.home, filepath.Join(n.packages, prev)} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	local := func(v string) artifact {
		recoveryFile(t, n.binary(v), recoveryProgram(v), 0700)
		hash, err := hashFile(n.binary(v))
		if err != nil {
			t.Fatal(err)
		}
		return artifact{v, hash}
	}
	h.record = journal{Identity: n.identity(), Active: local(old), Previous: local(prev)}
	saved := h.record.Previous
	if err := h.persist(); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(n.packages, prev)
	program := recoveryProgram(prev) + "# rebuilt\n"
	asset := "hopaxis-linux-" + Arch()
	recoveryFile(t, filepath.Join(src, asset), program, 0600)
	recoveryFile(t, filepath.Join(src, "SHA256SUMS"), fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(program)), asset), 0600)
	h.timeout = 5 * time.Second
	defer runTestHost(t, h)()
	id := testRequest(t, h, "upgrade", prev)
	st := hostStatus(t, h, func(s Status) bool { return s.Phase == Prepare || s.Phase == Idle && len(s.History) > 0 })
	if st.Phase == Prepare {
		replyToHost(t, h, Prepare, errors.New("busy"))
	}
	assertOutcome(t, h, id, "failed", old, prev)
	if err := n.verify(t.Context(), saved); err != nil {
		t.Errorf("previous program changed after aborted retry: %v", err)
	}
}

func TestNativeRetireOnlyOwnedPrograms(t *testing.T) {
	n := native{home: t.TempDir()}
	save := func(v string) artifact {
		t.Helper()
		p := filepath.Join(t.TempDir(), "release")
		recoveryFile(t, p, recoveryProgram(v), 0700)
		a, err := n.install(p, v, true)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	first, previous, active := save("v2.1.0"), save("v2.2.0"), save("v2.3.0")
	j := journal{Previous: previous, Active: active}
	n.prune(j, first)
	if _, err := os.Stat(n.binary(first.Version)); !os.IsNotExist(err) {
		t.Fatal("retired program retained")
	}
	for _, a := range []artifact{previous, active} {
		if err := n.verify(t.Context(), a); err != nil {
			t.Fatal("retired live program", err)
		}
	}
	mine := save("v2.4.0")
	n.prune(j, artifact{})
	if _, err := os.Stat(n.binary(mine.Version)); !os.IsNotExist(err) {
		t.Fatal("failed candidate was retained")
	}
	p := n.binary("v2.5.0")
	recoveryFile(t, p, "local change", 0700)
	if _, err := n.install(n.binary(previous.Version), "v2.5.0", true); err == nil {
		t.Fatal("replaced an unrelated copy")
	}
	n.prune(j, artifact{"v2.5.0", previous.Digest})
	if b, err := os.ReadFile(p); err != nil || string(b) != "local change" {
		t.Fatal("changed an operator file", err)
	}
}
