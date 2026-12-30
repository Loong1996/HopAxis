package control

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func TestLifecycleCredentialsAndExpiry(t *testing.T) {
	s, _ := fixture(t)
	web := testConsole(t, s)
	admin := web.login(t)
	raw, _ := admin.call(t, "POST /keys", `{"name":"lifecycle","scope":"write"}`, 200)
	api := admin
	var key struct{ Token string }
	if json.Unmarshal(raw, &key) != nil || key.Token == "" {
		t.Fatal("missing scoped key")
	}
	api.token = key.Token
	for _, path := range []string{"GET /maintenance/waves", "POST /maintenance/waves", "POST /maintenance/waves/stop", "GET /maintenance/removal/a", "POST /maintenance/removal/a", "POST /maintenance/origin/a", "GET /maintenance/origin/a", "POST /updates/history", "GET /updates/compare?panel=v2.3.0&node=v2.3.0", "GET /handoff/pair", "POST /handoff/pair"} {
		web.call(t, path, "", 401)
		api.call(t, path, "", 403)
	}
	t.Setenv("HOPAXIS_MANAGEMENT_ORIGINS", "https://127.0.0.1:1234")
	c := MigrationClaim{Code: identity.Random(), Receiver: identity.Random(), Fingerprint: s.fingerprint, Driver: "sqlite", Version: s.options.Version, Revision: 1, Address: "https://127.0.0.1:1234"}
	r := HandoffRequest{Revision: &c.Revision, Fingerprint: c.Fingerprint, Retire: true, Passphrase: identity.Random(), Claim: &c}
	web.call(t, "POST /handoff/takeover", requestJSON(t, r), 403)
	data := lifecyclePost(t, admin, "/handoff/pair", map[string]any{"revision": 1, "action": "issue", "address": c.Address}, 200)
	var offer struct {
		Code  string
		Offer MigrationStatus
	}
	if json.Unmarshal(data, &offer) != nil || offer.Code == "" {
		t.Fatal("missing code")
	}
	c.Code = offer.Code
	web.call(t, "POST /handoff/claim", requestJSON(t, c), 200)
	web.call(t, "POST /handoff/takeover", requestJSON(t, r), 403)
	hijack := c
	hijack.Receiver = identity.Random()
	web.call(t, "POST /handoff/claim", requestJSON(t, hijack), 403)
	s.mu.Lock()
	s.handoff.offer.Record.Expires = time.Now().Add(-time.Minute)
	s.mu.Unlock()
	lifecyclePost(t, admin, "/handoff/pair", map[string]any{"action": "approve", "id": offer.Offer.ID, "challenge": identity.Hash(c.Receiver)[:16]}, 409)
	web.call(t, "POST /handoff/claim", requestJSON(t, c), 403)
	admin.call(t, "GET /handoff", "", 200)
}
