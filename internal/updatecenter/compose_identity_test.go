package updatecenter

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestComposeLaunchIdentity(t *testing.T) {
	d, a, cfg := recoveryCompose(t)
	const pin = "private-test-pin"
	container := filepath.Join(d.StateDir, "container.json")
	config := filepath.Join(d.StateDir, "config.json")
	original, err := os.ReadFile(container)
	if err != nil {
		t.Fatal(err)
	}
	running := strings.Replace(string(original), `"Env":[`,
		`"Env":["PATH=/usr/bin","HOPAXIS_NODE_ID=edge","HOPAXIS_CONTROLLER=https://panel:9810","HOPAXIS_FINGERPRINT=private-test-pin",`, 1)
	recoveryFile(t, container, running, 0600)
	match := strings.Replace(cfg, `"environment":{`,
		`"environment":{"HOPAXIS_FINGERPRINT":"private-test-pin","HOPAXIS_CONTROLLER":"https://panel:9810","HOPAXIS_NODE_ID":"edge",`, 1)
	recoveryFile(t, config, match, 0600)
	if err := d.check(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if err := d.checkOverlay(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	for _, setup := range []bool{false, true} {
		d.CheckSetup = setup
		for name, change := range map[string][2]string{
			"missing-var":    {`"HOPAXIS_FINGERPRINT":"private-test-pin",`, ""},
			"empty-var":      {pin, ""},
			"new-key":        {pin, "another-private-test-pin"},
			"new-node":       {`"HOPAXIS_NODE_ID":"edge"`, `"HOPAXIS_NODE_ID":"exit"`},
			"new-controller": {"https://panel:9810", "https://other:9810"},
			"override":       {`"command":["node"]`, `"command":["node","--id","exit"]`},
		} {
			model := strings.Replace(match, change[0], change[1], 1)
			if model == match {
				t.Fatal("missing test input", name)
			}
			recoveryFile(t, config, model, 0600)
			if err := d.validateCompose(t.Context(), "", "hopaxis-local-update:"+strings.TrimPrefix(a.Digest, "sha256:"), a); err == nil || !strings.Contains(err.Error(), ".env") || strings.Contains(err.Error(), pin) {
				t.Fatalf("unexpected validation of %s, setup=%t: %v", name, setup, err)
			}
		}
	}
	d.CheckSetup = false
	recoveryFile(t, container, strings.Replace(running, pin, "", 1), 0600)
	if err := d.check(t.Context(), a); err == nil {
		t.Fatal("changed running service adopted")
	}

	// A restarted host must compare with the original launch config even
	// when the candidate has already exited and cannot be inspected.
	if err := os.Chmod(d.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(d.Bridge, 0700); err != nil {
		t.Fatal(err)
	}
	next := &composePlatform{DockerConfig: d.DockerConfig, docker: d.docker}
	h := Host{Role: Node, Bridge: d.Bridge, StateDir: d.StateDir, mode: Docker, platform: next}
	h.record = journal{Identity: d.identity(), Active: a, DataMount: d.dataMount, Pending: &transaction{
		Request:   Request{ID: "request01", Role: Node, From: a.Version, Target: "v2.4.0", Action: "upgrade", Created: time.Now()},
		Switching: true, ComposeLaunch: d.launchDigest}}
	if err := h.persist(); err != nil {
		t.Fatal(err)
	}
	recoveryFile(t, config, cfg, 0600)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := h.run(ctx); err == nil || next.launchDigest != d.launchDigest || ctx.Err() != nil {
		t.Fatal("recovery guard", err, ctx.Err())
	}
	for _, path := range []string{filepath.Join(d.StateDir, "calls"), filepath.Join(d.StateDir, "journal.json"), filepath.Join(d.Bridge, stateFile)} {
		raw, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(raw), pin) || strings.Contains(string(raw), " up ") {
			t.Fatal("launch or raw setting in protected path", err)
		}
	}
}
