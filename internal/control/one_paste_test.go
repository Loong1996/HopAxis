package control

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func pasteFixture(t *testing.T) (Options, *Server, webClient, pasteDecision) {
	t.Helper()
	clearPackageSettings(t)
	opts := Options{DataDir: t.TempDir(), ReleaseDir: t.TempDir(), Version: pasteMin, Password: "testing-credential-2026"}
	dir := filepath.Join(opts.ReleaseDir, opts.Version)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var manifest strings.Builder
	for _, name := range []string{"install.sh", "join-node.sh", "setup-bbr.sh", "hopaxis-node.service", "hopaxis-linux-amd64", "hopaxis-claim-linux-amd64"} {
		raw := "#!/bin/sh\n# HOPAXIS_SUMS_SHA256 HOPAXIS_MIRROR_ONLY\n"
		if strings.HasPrefix(name, "hopaxis-") && name != "hopaxis-node.service" {
			raw = "\x7fELF\x02\x01" + strings.Repeat("\x00", 12) + "\x3e\x00"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&manifest, "%s  %s\n", identity.Hash(raw), name)
	}
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(manifest.String()), 0600); err != nil {
		t.Fatal(err)
	}
	server, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	if j := submit(t, server, spec.Catalog{Nodes: []spec.Node{{ID: "a", Address: "10.0.0.1"}}}, 0); j.Status != "succeeded" {
		t.Fatal(j.Status)
	}
	state, err := server.onboarding("a", nil)
	if err != nil {
		t.Fatal(err)
	}
	plan := joinPlan{Binding: nodechannel.Binding{ID: "a", Controller: "https://panel.example.org:9800", Fingerprint: server.Fingerprint(),
		Version: opts.Version, Deploy: "native", Mode: "auto", Digest: identity.Hash(manifest.String()), Grants: strings.Repeat("1", 15)},
		Architectures: []string{"amd64"}, Source: "local", Roots: []string{"https://panel.example.org:9800/releases"}}
	return opts, server, testConsole(t, server).login(t), pasteDecision{Plan: plan, Action: "issue", Review: state.Review, Packages: server.packageView().Review}
}

const pasteRequestPath = "POST /onboarding/a/one-paste"

func newPaste(t *testing.T, admin webClient, d pasteDecision) (pasteResult, nodechannel.Claim) {
	t.Helper()
	body, _ := admin.call(t, pasteRequestPath, packageBody(t, d), 200)
	var p pasteResult
	if json.Unmarshal(body, &p) != nil || len(p.Ticket) != 52 || len(p.Scope) != 64 || p.State.Install == nil || p.State.Phase != "pending" {
		t.Fatal("issuance failed")
	}
	if strings.Contains(packageBody(t, p.State), p.Ticket) {
		t.Fatal("credential in public progress")
	}
	csr, _, err := identity.CSR(nodechannel.ClaimPrefix+"a", "")
	if err != nil {
		t.Fatal(err)
	}
	return p, nodechannel.Claim{Binding: d.Plan.Binding, Ticket: p.Ticket, CSR: csr, Arch: "amd64", Scope: p.Scope}
}

func TestOnePasteClaimRaceAndLostResponse(t *testing.T) {
	opts, s, admin, d := pasteFixture(t)
	defer func() { s.Close() }()
	p, a := newPaste(t, admin, d)
	admin.call(t, pasteRequestPath, packageBody(t, d), 409)
	leg, _, _ := identity.CSR("a", "")
	if _, e := s.enroll(spec.Enrollment{ID: "a", Token: p.Ticket, CSR: leg}); e == nil {
		t.Fatal("legacy route accepted ticket")
	}
	b := a
	b.Grants = "0" + a.Grants[1:]
	if _, e := s.claimPaste(b); e == nil {
		t.Fatal("privileges changed")
	}
	b = a
	b.CSR, _, _ = identity.CSR(nodechannel.ClaimPrefix+"a", "")
	type result struct {
		c    nodechannel.Claim
		cert string
		err  error
	}
	done := make(chan result, 2)
	for _, c := range []nodechannel.Claim{a, b} {
		go func() { cert, err := s.claimPaste(c); done <- result{c, cert, err} }()
	}
	win, lose := <-done, <-done
	if win.err != nil {
		win, lose = lose, win
	}
	if win.err != nil || lose.err == nil {
		t.Fatal("wrong number of claimants", win.err, lose.err)
	}
	again, err := s.claimPaste(win.c)
	if err != nil || again != win.cert {
		t.Fatal("claim did not replay identically")
	}
	peer, err := parse(win.cert)
	if err != nil || time.Until(peer.NotAfter) > nodechannel.ResumeWindow || authorized(s.db, peer) == nil {
		t.Fatal("claim authorized as node")
	}
	req := nodechannel.Activation{ID: "a", Controller: a.Controller, Version: a.Version, Mode: a.Mode, Scope: a.Scope, CSR: leg}
	issued, err := s.activatePaste(peer, req)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	if v, e := s.activatePaste(peer, req); e != nil || v != issued {
		t.Fatal("lost registration response did not recover after restart", e)
	}
	if _, e := s.claimPaste(win.c); e == nil {
		t.Fatal("spent ticket reused")
	}
	req.CSR, _, _ = identity.CSR("a", "")
	if _, e := s.activatePaste(peer, req); e == nil {
		t.Fatal("bound registration key changed")
	}
	req.CSR = leg
	if _, e := s.registration("a", true); e != nil {
		t.Fatal(e)
	}
	if _, e := s.activatePaste(peer, req); e == nil {
		t.Fatal("activation revived after revocation")
	}
}

func TestOnePasteExpiryAndCancellation(t *testing.T) {
	_, s, admin, d := pasteFixture(t)
	defer s.Close()
	invalid := d
	invalid.Plan.Version = "v2.6.3"
	admin.call(t, pasteRequestPath, packageBody(t, invalid), 422)
	invalid = d
	invalid.Plan.Architectures = []string{"armv7"}
	admin.call(t, pasteRequestPath, packageBody(t, invalid), 422)
	p, original := newPaste(t, admin, d)
	var g pasteGrant
	if err := persist.Load(s.db, pasteKey+"a", &g); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(packageBody(t, g), p.Ticket) {
		t.Fatal("stored ticket in the clear")
	}
	g.Progress.Expires = time.Now().Add(-time.Second)
	if err := persist.Save(s.db, pasteKey+"a", g); err != nil {
		t.Fatal(err)
	}
	if _, err := s.claimPaste(original); err == nil {
		t.Fatal("expired ticket accepted")
	}
	d.Action, d.Review = "reissue", p.State.Review
	p, c := newPaste(t, admin, d)
	if _, err := s.claimPaste(original); err == nil {
		t.Fatal("superseded ticket accepted")
	}
	cert, err := s.claimPaste(c)
	if err != nil {
		t.Fatal(err)
	}
	peer, _ := parse(cert)
	d.Action, d.Review = "cancel", p.State.Review
	admin.call(t, pasteRequestPath, packageBody(t, d), 200)
	if _, err := s.claimPaste(c); err == nil {
		t.Fatal("cancelled ticket accepted")
	}
	csr, _, _ := identity.CSR("a", "")
	if _, err = s.activatePaste(peer, nodechannel.Activation{ID: "a", Controller: c.Controller, Version: c.Version, Mode: c.Mode, Scope: c.Scope, CSR: csr}); err == nil {
		t.Fatal("cancelled lease accepted")
	}
	if err = authorized(s.db, &x509.Certificate{}); err == nil {
		t.Fatal("anonymous certificate")
	}
}

func TestOnePasteSlowDownloadAndRevocationReview(t *testing.T) {
	_, s, admin, d := pasteFixture(t)
	defer s.Close()
	p, c := newPaste(t, admin, d)
	if guardRollback(s.db, "v2.6.3") == nil {
		t.Fatal("active command survived downgrade")
	}
	if p.State.Install.Controller != d.Plan.Controller || p.State.Install.Grants != d.Plan.Grants {
		t.Fatal("settings not retained")
	}
	issued, err := s.claimPaste(c)
	if err != nil {
		t.Fatal(err)
	}
	var g pasteGrant
	if err = persist.Load(s.db, pasteKey+"a", &g); err != nil {
		t.Fatal(err)
	}
	// Model the first-claim deadline passing during a large image download.
	g.Progress.Expires = time.Now().Add(-2 * time.Minute)
	if err = persist.Save(s.db, pasteKey+"a", g); err != nil {
		t.Fatal(err)
	}
	st, err := s.onboarding("a", nil)
	if err != nil || st.Phase != "pending" || !st.ExpiresAt.Equal(g.Progress.Until) {
		t.Fatal("download changed the lease", err)
	}
	if v, e := s.claimPaste(c); e != nil || v != issued {
		t.Fatal("same host cannot continue", e)
	}
	g.Progress.Until = time.Now().Add(-time.Second)
	if err = persist.Save(s.db, pasteKey+"a", g); err != nil {
		t.Fatal(err)
	}
	if _, err = s.claimPaste(c); err == nil {
		t.Fatal("lease was extended")
	}
	csr, _, _ := identity.CSR("a", "")
	peer, _ := parse(issued)
	if _, err = s.activatePaste(peer, nodechannel.Activation{ID: "a", Scope: c.Scope, Controller: c.Controller, Mode: c.Mode, Version: c.Version, CSR: csr}); err == nil {
		t.Fatal("expired claim registered")
	}
	admin.call(t, pasteRequestPath, packageBody(t, pasteDecision{Action: "cancel", Review: p.State.Review}), 200)
	admin.call(t, pasteRequestPath, packageBody(t, d), 409)
	if err = guardRollback(s.db, "v2.6.3"); err != nil {
		t.Fatal("cancelled grant blocked rollback", err)
	}
	state, err := s.onboarding("a", nil)
	if err != nil || state.Install != nil || state.Phase != "new" || state.Review == d.Review {
		t.Fatal("stale review after cancel", err)
	}
	d.Review = state.Review
	newPaste(t, admin, d)
}

func TestOnePasteProgressCategoriesAreHints(t *testing.T) {
	var progress installationProgress
	now := time.Now()
	id := progress.create(now)
	for _, key := range []string{"outer-tls", "ws-403", "ws-404", "ws-502", "inner-pin", "node-cert", "drivers", "heartbeat", "claim-conflict"} {
		if got := progress.lookup(id, key, now); got.Stage != "failed" || got.Reason != key {
			t.Fatal(key)
		}
		for _, bogus := range []string{"online", "arbitrary", "ticket=secret", "failed"} {
			if got := progress.lookup(id, bogus, now); got.Reason != key || got.Stage != "failed" {
				t.Fatal("overrode diagnosis")
			}
		}
		if got := progress.lookup(id, "download", now); got.Reason != "" {
			t.Fatal("stale hint after retry")
		}
	}
}

func TestOnePasteReusesPreexistingCertificate(t *testing.T) {
	_, s, admin, d := pasteFixture(t)
	defer s.Close()
	m, e := s.registration("a", false)
	if e != nil {
		t.Fatal(e)
	}
	csr, _, _ := identity.CSR("a", "")
	saved, e := s.enroll(spec.Enrollment{ID: "a", Token: m["token"].(string), CSR: csr})
	if e != nil {
		t.Fatal(e)
	}
	st, e := s.onboarding("a", nil)
	if e != nil || st.Phase != "registered" || st.NodeKey == "" {
		t.Fatal(e)
	}
	d.Review = st.Review
	admin.call(t, pasteRequestPath, packageBody(t, d), 409)
	d.Action = "recover"
	d.Plan.Recovery = true
	body, _ := admin.call(t, pasteRequestPath, packageBody(t, d), 200)
	var p pasteResult
	if json.Unmarshal(body, &p) != nil || p.State.NodeKey != st.NodeKey {
		t.Fatal("lost binding")
	}
	proof, _, _ := identity.CSR(nodechannel.ClaimPrefix+"a", "")
	claim := nodechannel.Claim{Binding: d.Plan.Binding, Ticket: p.Ticket, Scope: p.Scope, Arch: "amd64", CSR: proof}
	if _, e = s.claimPaste(claim); e == nil {
		t.Fatal("missing previous key")
	}
	claim.ExpectedKey = st.NodeKey
	cert, e := s.claimPaste(claim)
	if e != nil {
		t.Fatal(e)
	}
	peer, _ := parse(cert)
	activation := nodechannel.Activation{ID: "a", Controller: claim.Controller, Mode: claim.Mode, Scope: p.Scope, Version: claim.Version}
	activation.CSR, _, _ = identity.CSR("a", "")
	if _, e = s.activatePaste(peer, activation); e == nil {
		t.Fatal("replaced an enrolled host")
	}
	activation.CSR = csr
	if v, e := s.activatePaste(peer, activation); e != nil || v != saved {
		t.Fatal("unexpected new certificate", e)
	}
}

func TestOnePastePartialCacheFallback(t *testing.T) {
	opts, s, admin, d := pasteFixture(t)
	defer s.Close()
	d.Plan.OtherArch = true
	admin.call(t, pasteRequestPath, packageBody(t, d), 403)
	path := filepath.Join(opts.ReleaseDir, opts.Version, "SHA256SUMS")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	enable := func() {
		s.nodePackages.mu.Lock()
		defer s.nodePackages.mu.Unlock()
		s.nodePackages.official = true
		cfg := &s.nodePackages.state.Settings
		cfg.AllowOfficial, cfg.MirrorOnly, cfg.Version, cfg.Digest = true, false, opts.Version, d.Plan.Digest
		d.Packages = s.nodePackages.review()
	}
	enable()
	admin.call(t, pasteRequestPath, packageBody(t, d), 422)
	// The trusted manifest includes ARM, but the controller holds only
	// the amd64 payload. No outbound request is needed for this review.
	for _, a := range []string{"arm64", "armv7"} {
		for _, name := range []string{"hopaxis-linux-", "hopaxis-claim-linux-"} {
			raw = append(raw, []byte(fmt.Sprintf("%s  %s%s\n", identity.Hash(a+name), name, a))...)
		}
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	d.Plan.Digest = identity.Hash(string(raw))
	enable()
	p, c := newPaste(t, admin, d)
	if !p.State.Install.OtherArch {
		t.Fatal("missing fallback scope")
	}
	c.Arch = "mips"
	if _, e := s.claimPaste(c); e == nil {
		t.Fatal("unexpected architecture")
	}
	c.Arch = "arm64"
	if _, e := s.claimPaste(c); e != nil {
		t.Fatal("covered fallback", e)
	}
}
