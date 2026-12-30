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

// Use the repository's isolated TLS browser harness. Route interception in
// shop_browser permits only this fixture origin, including for the QR target.
func TestCommercePromotionsBrowserV24(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_COMMERCE_UI")
	if engine != "webkit" && engine != "chromium" {
		t.Skip("HOPAXIS_TEST_COMMERCE_UI=webkit|chromium")
	}
	f := bonusSharedFixture(t)
	inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "settings", Settings: commerceSettings{Registration: true}}, 200)
	input, e := json.Marshal([]string{engine, strings.TrimSuffix(f.admin.base, "/api/v2"), f.admin.cookie.Value, f.alice.cookie.Value, f.plan, t.TempDir()})
	settlementCheck(t, e)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "python3", "-B", "../commerce/testdata/shop_promotions.py")
	command.Stdin = bytes.NewReader(input)
	log, e := command.CombinedOutput()
	if e != nil {
		t.Fatalf("%v\n%s", e, log)
	}
	t.Log(string(log))
}
