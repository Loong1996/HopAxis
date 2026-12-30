package control

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestHostProtectionBrowserV24(t *testing.T) {
	if os.Getenv("HOPAXIS_TEST_GUARD_UI") != "chromium" {
		t.Skip("opt-in local Chromium test")
	}
	testAddressRecoveryDelegatedNode(t, true)
}
func guardBrowserFixture(t *testing.T, s *Server, admin webClient) {
	// The controller's workers were stopped before any fixtures were added.
	now := time.Now().UTC()
	p := &powerPolicy{powerRule: powerRule{Stage: "unknown", Threshold: 900, Period: "2026-11-01"}, ClaimedUntil: "2026-12-01", Challenge: &spec.PowerChallenge{ID: identity.Random(), Expires: now.Unix() - 10, Reading: 1000}}
	p.record(now)
	if err := persist.Save(s.db, powerBookKey, powerBook{"a": p}); err != nil {
		t.Fatal(err)
	}
	admin.call(t, "POST /sources", `{"action":"enable","confirm":true,"hours":24,"days":30}`, 200)
	s.sources.mu.Lock()
	s.sources.add(sourceRecord{sourceKey{netip.MustParseAddr("223.5.5.5"), "a", "entry"}, now.Unix()/3600 - 9*24, "one"}, 10, 20)
	s.sources.add(sourceRecord{sourceKey{netip.MustParseAddr("8.8.8.8"), "ix", "other"}, now.Unix() / 3600, "two"}, 2, 3)
	s.sources.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "testdata/host_guard.py")
	input, _ := json.Marshal([]string{strings.TrimSuffix(admin.base, "/api/v2"), s.fingerprint, admin.cookie.Name, admin.cookie.Value})
	cmd.Stdin = bytes.NewReader(input)
	out, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatalf("%v %.3000s", e, bytes.ReplaceAll(out, []byte(admin.cookie.Value), []byte("[redacted]")))
	}
	t.Log(string(out))
}
