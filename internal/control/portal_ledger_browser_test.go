package control

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestPortalLedgerBrowser(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_LEDGER_UI")
	if engine != "chromium" && engine != "webkit" {
		t.Skip("set HOPAXIS_TEST_LEDGER_UI=chromium or webkit with Python Playwright")
	}
	f := newPortalLedgerSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "../commerce/testdata/portal_ledger.py")
	data, err := json.Marshal([]string{engine, strings.TrimSuffix(f.guest.base, "/api/v2"), f.password, f.alice, f.bob})
	settlementCheck(t, err)
	cmd.Stdin = bytes.NewReader(data)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	} else {
		t.Log(string(output))
	}
}
