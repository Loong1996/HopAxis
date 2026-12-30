package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/federation"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

// All identities and the SMTP inbox are local to the test fixture. Third-party
// requests are denied by Playwright and both cookies are passed over stdin.
func TestCustomerBrowser(t *testing.T) {
	engine := os.Getenv("HOPAXIS_TEST_CUSTOMER_UI")
	if engine != "chromium" && engine != "webkit" {
		t.Skip("HOPAXIS_TEST_CUSTOMER_UI=chromium|webkit")
	}
	h := accessFixture(t)
	id := seedCustomerBrowser(t, h)
	user := h.loginCustomer(t, "primary@example.test")
	h.config.GoogleRegistration = true
	h.config.RequireEmail = true
	h.config.Domains = []string{"example.test"}
	h.save(t)
	raw, _ := user.call(t, "GET /portal/state", "", 200)
	invite := accessRead[struct{ Accounts []struct{ Invite string } }](t, raw).Accounts[0].Invite
	// Begin at the verified return handoff. TestOIDCWithLocalProvider separately
	// exercises the signed token exchange against an isolated local issuer.
	mux := http.NewServeMux()
	server := httptest.NewUnstartedServer(mux)
	server.TLS = testTLSConfig(t, h.Server)
	server.StartTLS()
	defer server.Close()
	l := loginServices{providers: map[string]*federation.Provider{"google": {ID: "google", Origin: server.URL}}}
	l.routes(h.Server, mux)
	mux.Handle("/", h.Handler())
	handoff := identity.Random()
	if !l.pending.put(handoff, externalFlow{Provider: "google", Subject: "synthetic-handoff", Email: "new-oidc@example.test", Signup: true, Policy: h.config.Revision, Expires: time.Now().Add(time.Minute)}) {
		t.Fatal("missing local handoff")
	}
	data, _ := json.Marshal([]string{engine, server.URL, h.admin.cookie.Value, user.cookie.Value, id, invite, handoff})
	ctx, cancel := context.WithTimeout(t.Context(), 110*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-B", "testdata/customer_accounts.py")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Log(string(out))
	var registered string
	settlementCheck(t, h.db.QueryRow("SELECT account FROM external_links WHERE provider=? AND subject=?", "google", "synthetic-handoff").Scan(&registered))
	var enabled bool
	var sponsor sql.NullString
	settlementCheck(t, h.db.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", registered).Scan(&enabled, &sponsor))
	if !enabled || sponsor.String != id {
		t.Fatal("signup attribution missing")
	}
	select {
	case m := <-h.delivered:
		if m.channel != "email" || m.to != "primary@example.test" || len(h.delivered) != 0 {
			t.Fatal("incorrect delivery")
		}
	default:
		t.Fatal("missing test message")
	}
}
