package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

// Use the TLS httptest console, a fresh SQLite database and synthetic reports.
// Never inherit a configured database, bot, payment channel or download source.
func permissionSite(t *testing.T) *staffSite {
	t.Helper()
	for _, pair := range os.Environ() {
		if key, _, _ := strings.Cut(pair, "="); strings.HasPrefix(key, "HOPAXIS_") {
			t.Setenv(key, "")
		}
	}
	f := newStaffSite(t)
	f.stop()
	f.workers.Wait()
	return f
}

func permissionKey(t *testing.T, f *staffSite, scope string) (webClient, string) {
	t.Helper()
	raw, _ := f.admin.call(t, "POST /keys", fmt.Sprintf(`{"name":"matrix-%s","scope":%q}`, scope, scope), 200)
	var v struct {
		Key   spec.APIKey
		Token string
	}
	if json.Unmarshal(raw, &v) != nil || v.Key.ID == "" || v.Token == "" || v.Key.Scope != scope {
		t.Fatal("missing scoped API key")
	}
	c := f.guest
	c.token = v.Token
	return c, v.Key.ID
}

func permissionStaff(t *testing.T, f *staffSite, role string) webClient {
	t.Helper()
	credentials := fmt.Sprintf(`{"username":%q,"password":"staff-matrix-fixture"}`, role)
	grant := fmt.Sprintf(`"role":%q`, role)
	switch role {
	case "operator":
		grant = opGrant
	case "custom":
		grant += `,"permissions":["routes.read","observe.read","usage.read","jobs.read","audit.read"]`
	}
	f.admin.call(t, "POST /staff", strings.TrimSuffix(credentials, "}")+`,"mfa":false,`+grant+"}", 200)
	return loginStaff(t, f.guest, credentials)
}

func TestPermissionMatrixRoutes(t *testing.T) {
	f := permissionSite(t)
	read, _ := permissionKey(t, f, "read")
	write, _ := permissionKey(t, f, "write")
	write.cookie = f.admin.cookie // Explicit scopes take precedence over a browser login.
	observer := permissionStaff(t, f, "observer")
	auditor := permissionStaff(t, f, "auditor")
	operator := permissionStaff(t, f, "operator")
	custom := permissionStaff(t, f, "custom")

	// A body with one unknown field reaches the decoder for authorized
	// management writes. It cannot schedule work, download or change state.
	const invalid = `{"unexpected":true}`
	view, err := current(f.db)
	if err != nil {
		t.Fatal(err)
	}
	adminReads := []string{
		"GET /ix-sources?node=a", fmt.Sprintf("GET /inbound-access?node=a&revision=%d", view.Revision),
		"GET /installation-address", "GET /installation-config", "GET /installation-stage/sample", "GET /ssh-installs", "GET /kernels", "GET /management-relays", "GET /node-packages",
		"GET /apps", "GET /onboarding/a", "GET /external-services", "GET /target-policy",
		"GET /member-rollouts", "GET /batch-tasks", "GET /updates", "GET /market",
		"GET /plugins", "GET /plugins/remote", "GET /staff", "GET /staff/services",
		"GET /releases", "GET /maintenance", "GET /dispatch-quota", "GET /discovery", "GET /handoff", "GET /admin/factor",
	}
	adminWrites := []string{
		"POST /route-health/watch", "POST /ix-sources/check", "POST /maintenance/ssh",
		"POST /installation-address", "POST /ssh-installs/preview", "POST /ssh-installs/apply", "POST /ssh-installs/missing/cancel",
		"POST /management-relays/preview", "POST /management-relays/apply",
		"POST /kernels/preview", "POST /kernels/apply", "POST /kernels/missing/cancel",
		"POST /node-packages/settings", "POST /node-packages/preview", "POST /node-packages/jobs",
		"POST /apps", "POST /onboarding/a", "POST /onboarding/a/one-paste", "POST /external-services/preview", "POST /external-services/apply",
		"POST /target-policy/preview", "POST /target-policy/apply",
		"POST /member-rollouts/preview", "POST /member-rollouts/apply", "POST /member-rollouts/missing/cancel", "POST /member-rollouts/missing/retry",
		"POST /batch-tasks/preview", "POST /batch-tasks/apply", "POST /batch-tasks/missing/cancel", "POST /batch-tasks/missing/retry",
		"POST /updates/settings", "POST /updates/check", "POST /updates/preview", "POST /updates/apply",
		"POST /market/check", "POST /market/import", "POST /market/refresh", "POST /market/manage", "POST /market/records/missing",
		"POST /plugins/sources", "POST /plugins/manage", "POST /plugins/prepare", "POST /plugins/actions",
		"POST /plugins/runtime", "POST /plugins/settings", "POST /plugins/resources",
		"POST /plugins/remote/check", "POST /plugins/remote/import", "POST /plugins/remote/refresh",
		"POST /maintenance", "POST /dispatch-quota", "POST /discovery", "POST /keys", "POST /backup/encrypted",
		"POST /nodes/a/enroll", "POST /nodes/a/revoke",
		"POST /admin/factor/setup", "POST /admin/factor/enable", "POST /admin/factor/disable", "POST /admin/factor/rotate",
		"POST /staff", "POST /staff/observer/grant", "POST /staff/observer/disable", "POST /staff/observer/revoke",
		"POST /staff/observer/enable", "POST /staff/observer/password", "POST /staff/observer/mfa",
	}
	appReads := []string{
		"GET /themes", "GET /notifications", "GET /notifications/rules", "GET /notifications/history",
		"GET /assistant/config", aiHistory, "GET /dns", "GET /commerce/state", "GET /commerce/overview",
		"GET /commerce/history?type=orders", "GET /metered", "GET /account-limits",
		"GET /sources", "GET /statusboard", "GET /payments", "GET /bulletins", "GET /commerce/tickets", "GET /commerce/renewals",
	}
	appWrites := []string{
		"POST /themes", "POST /themes/archive", "POST /notifications", "POST /notifications/rules", "POST /notifications/test",
		"POST /notifications/history/delete", "POST /assistant/config", "POST /assistant/chat", aiPreview,
		"POST /assistant/plans/missing/apply", "POST /assistant/plans/missing/resume", "POST /assistant/plans/missing/discard",
		"POST /observe/authorize", "POST /observe/tests", "POST /observe/schedule", "POST /dns",
		"POST /commerce/action", "POST /metered", "POST /account-limits",
		"POST /sources", "POST /statusboard", "POST /payments/settings", "POST /bulletins", "POST /selfservice",
		"POST /commerce/accounts", "POST /commerce/renewals", "POST /commerce/tickets",
	}
	observe := []string{"GET /observe/history?node=a", "GET /observe/tests", "GET /observe/latency?kind=tcp&service_id=other&entry=a"}
	appTestChange(t, f.admin, "light", "")
	for _, c := range []webClient{f.admin, observer, read, write, f.guest} {
		for _, path := range slices.Concat(appReads, appWrites, observe, []string{"POST /portal/ledger", "GET /portal/state", "GET /themes/media/missing"}) {
			c.call(t, path, "", 404)
		}
		raw, _ := c.call(t, "GET /public/theme", "", 200)
		if string(bytes.TrimSpace(raw)) != "{}" {
			t.Fatal("disabled theme should use login defaults")
		}
	}
	appTestChange(t, f.admin, "full", "")
	account, buyer := paymentBuyer(t, f.Server, f.guest, "matrix@example.test")
	f.admin.call(t, "POST /commerce/action", `{"action":"settings","settings":{"tickets":true}}`, 200)
	portalReads := []string{
		"GET /portal/state", "GET /portal/metered", "GET /portal/account-limits", "GET /portal/selfservice", "GET /portal/renewals",
		"GET /portal/telegram", "GET /portal/discord", "GET /pay", "GET /portal/history?type=orders&account=" + account,
		"GET /portal/notices?account=" + account, "GET /portal/bulletins?account=" + account, "GET /portal/tickets?account=" + account,
	}
	ledger := fmt.Sprintf(`{"type":"ledger","account":%q}`, account)
	state, err := f.state("", false)
	if err != nil || len(state.Jobs) == 0 {
		t.Fatal("missing fixture job", err)
	}

	for _, actor := range []struct {
		name   string
		c      webClient
		denied int
	}{
		{"admin", f.admin, 403}, {"observer", observer, 403}, {"auditor", auditor, 403},
		{"operator", operator, 403}, {"custom", custom, 403}, {"read", read, 403},
		{"write", write, 403}, {"customer", buyer, 401}, {"anonymous", f.guest, 401},
	} {
		t.Run(actor.name, func(t *testing.T) {
			check := func(paths []string, allowedStatus int, roles ...string) {
				t.Helper()
				want := actor.denied
				if slices.Contains(roles, actor.name) {
					want = allowedStatus
				}
				for _, path := range paths {
					body := ""
					if strings.HasPrefix(path, "POST ") {
						body = invalid
					}
					actor.c.call(t, path, body, want)
				}
			}
			check(slices.Concat(adminReads, appReads), 200, "admin")
			check([]string{"GET /selfservice?account=" + account}, 200, "admin")
			check(slices.Concat(adminWrites, appWrites), 400, "admin")
			check([]string{"GET /route-health?service=absent&entry=a", "GET /batch-tasks/missing", "GET /market/export/missing", "GET /market/records/missing", "GET /themes/media/missing",
				"GET /commerce/ticket?id=missing"}, 404, "admin")
			// The optional encrypted vault may have zero profiles. An unknown
			// record therefore fails independently of a filesystem credential file.
			check([]string{"POST /dns/missing/sync"}, 404, "admin")
			check([]string{"GET /map/sharing"}, 200, "admin")
			check([]string{"POST /map/locations", "POST /map/sharing"}, 400, "admin")
			check(observe, 200, "admin", "observer", "custom")
			check([]string{"GET /audit"}, 200, "admin", "auditor", "custom")
			check([]string{"GET /nodes/a/ports?protocol=tcp"}, 200, "admin", "observer", "custom")
			check([]string{"GET /jobs/" + state.Jobs[0].ID}, 200, "admin", "auditor", "custom", "read", "write")
			check([]string{"GET /services/other/endpoints"}, 200, "admin", "observer", "custom", "read", "write")
			check([]string{"GET /state"}, 200, "admin", "observer", "auditor", "operator", "custom", "read", "write")
			check([]string{"POST /plans", "POST /plans/missing/apply", "POST /history/1/preview", "POST /jobs/missing/cancel"}, 400, "admin", "write")
			check([]string{"GET /staff/me"}, 200, "admin", "observer", "auditor", "operator", "custom")
			check([]string{"POST /staff/me/password"}, 400, "observer", "auditor", "operator", "custom")
			check([]string{opPreview, opApply}, 400, "operator")
			handoff := 403 // Handoff requires admin even before account-type errors.
			if actor.name == "admin" {
				handoff = 400
			}
			actor.c.call(t, "POST /handoff", invalid, handoff)
			want := 401
			if actor.name == "customer" {
				want = 200
			}
			actor.c.call(t, "POST /portal/ledger", ledger, want)
			for _, path := range portalReads {
				actor.c.call(t, path, "", want)
			}
			for _, path := range []string{"GET /public/mobile", "GET /public/theme", "GET /portal/options"} {
				actor.c.call(t, path, "", 200)
			}
		})
	}
}

// Changing a grant in a second browser invalidates all open operator dialogs.
// An unrelated session, including the one that approved the change, survives.
func TestPermissionMatrixRegrant(t *testing.T) {
	f := permissionSite(t)
	manager := f.guest.login(t)
	f.admin.call(t, "POST /staff", opCreate, 200)
	a := loginStaff(t, f.guest, staffCredentials)
	b := loginStaff(t, f.guest, staffCredentials)
	old := staffConfirmBody(t, a, opStart)
	b.call(t, opApply, old, 409)
	manager.call(t, "POST /staff/alice/grant", `{"version":1,"role":"custom","permissions":["observe.read"]}`, 200)
	for _, session := range []webClient{a, b} {
		session.call(t, "GET /state", "", 401)
		session.call(t, opApply, old, 401)
	}
	fresh := loginStaff(t, f.guest, staffCredentials)
	fresh.call(t, "GET /observe/tests", "", 200)
	fresh.call(t, opApply, old, 403)
	raw, _ := fresh.call(t, "GET /state", "", 200)
	var st struct {
		spec.State
		Staff    staffProfile
		Operator *staffOverview
	}
	if json.Unmarshal(raw, &st) != nil || st.Staff.Version != 2 || st.Operator != nil || len(st.Nodes) == 0 ||
		len(st.Catalog.Services)+len(st.Jobs)+len(st.Staff.Operations) != 0 || bytes.Contains(raw, []byte("private.test")) {
		t.Fatal("new session did not receive the reduced permissions")
	}
	manager.call(t, "POST /staff/alice/grant", `{"version":2,`+opGrant+"}", 200)
	fresh.call(t, "GET /observe/tests", "", 401)
	regranted := loginStaff(t, f.guest, staffCredentials)
	regranted.call(t, opApply, old, 409)
	regranted.call(t, opPreview, opStart, 403)
	cmd := strings.Replace(opStart, `"version":1`, `"version":3`, 1)
	now := staffConfirmBody(t, regranted, cmd)
	f.admin.call(t, "POST /staff/alice/disable", `{"version":3}`, 200)
	regranted.call(t, opApply, now, 401)
	manager.call(t, "POST /staff/alice/enable", `{"version":4}`, 200)
	regranted.call(t, "GET /state", "", 401)
	if d, err := active(f.db); err != nil || d.Job.ID != "" {
		t.Fatal("a stale operator confirmation changed the deployment", err)
	}
}

func TestPermissionMatrixConfirmations(t *testing.T) {
	f := permissionSite(t)
	other := f.guest.login(t)
	writer, keyID := permissionKey(t, f, "write")
	writer.cookie = f.admin.cookie
	_, customer := paymentBuyer(t, f.Server, f.guest, "approvals@example.test")
	draft := aiReadPreview(t, f.admin, aiPreview, aiStart)
	policy := targetCheck(t, f.admin, `{"revision":2,"version":0,"action":"set","targets":["blocked.test:443"]}`)
	batch := batchCall[batchPreview](t, f.admin, "/preview", `{"revision":2,"operation":"pause","items":[{"id":"other"}]}`)
	if batch.Ticket == "" || len(batch.Items) != 1 || batch.Items[0].State != "queued" {
		t.Fatal("expected an actionable batch preview")
	}
	// Each operation uses the same administrator and catalog revision.
	// Neither another feature's approval nor another browser is sufficient.
	for _, v := range []struct{ path, ticket, foreign string }{
		{targetApply, policy.Ticket, batch.Ticket},
		{"POST /batch-tasks/apply", batch.Ticket, draft.Ticket},
		{aiAction(draft, "apply"), draft.Ticket, policy.Ticket},
	} {
		body := fmt.Sprintf(`{"ticket":%q}`, v.ticket)
		if v.ticket == draft.Ticket {
			f.admin.call(t, v.path, body, 422)
			body = aiConfirm(draft)
		}
		f.admin.call(t, v.path, strings.Replace(body, v.ticket, v.foreign, 1), 409)
		other.call(t, v.path, body, 409)
		writer.call(t, v.path, body, 403)
		customer.call(t, v.path, body, 401)
	}
	if targetCheck(t, f.admin, "").Version != 0 || len(batchCall[[]batchSummary](t, f.admin, "", "")) != 0 {
		t.Fatal("a rejected confirmation changed the policy or queue")
	}
	appTestChange(t, other, "disable", "assistant")
	f.admin.call(t, aiAction(draft, "apply"), aiConfirm(draft), 404)
	appTestChange(t, other, "enable", "assistant")
	f.admin.call(t, aiAction(draft, "apply"), aiConfirm(draft), 409)
	if d, err := active(f.db); err != nil || d.Job.ID != "" {
		t.Fatal("a rejected confirmation created a job", err)
	}
	review := aiReadPreview(t, other, aiAction(draft, "resume"), "{}")
	if review.Ticket == draft.Ticket || review.ID != draft.ID {
		t.Fatal("a resumed draft must require fresh approval")
	}
	f.admin.call(t, aiAction(review, "apply"), aiConfirm(review), 409)
	other.call(t, aiAction(review, "apply"), aiConfirm(review), 200)
	f.ack(t)
	other.call(t, aiAction(review, "apply"), aiConfirm(review), 409)
	f.admin.call(t, "POST /batch-tasks/apply", fmt.Sprintf(`{"ticket":%q}`, batch.Ticket), 409)
	f.admin.call(t, targetApply, fmt.Sprintf(`{"ticket":%q}`, policy.Ticket), 409)
	cur, err := current(f.db)
	if err != nil || cur.Revision != 3 || len(cur.Catalog.Services) < 2 || cur.Catalog.Services[0].Disabled || cur.Catalog.Services[1].Disabled {
		t.Fatal("expected only one approved change to edge", err)
	}
	other.call(t, "DELETE /keys/"+keyID, "", 200)
	writer.call(t, "GET /state", "", 401)
	writer.call(t, aiHistory, "", 401)
	for _, path := range []string{"GET /audit", aiHistory, "GET /batch-tasks", "GET /target-policy", "GET /state"} {
		raw, _ := f.admin.call(t, path, "", 200)
		for _, token := range []string{writer.token, draft.Ticket, review.Ticket, policy.Ticket, batch.Ticket, f.admin.cookie.Value, other.cookie.Value} {
			if bytes.Contains(raw, []byte(token)) {
				t.Fatalf("%s returned a credential or approval token", path)
			}
		}
	}
}

func TestPermissionMatrixProjections(t *testing.T) {
	f := permissionSite(t)
	observer := permissionStaff(t, f, "observer")
	reader, _ := permissionKey(t, f, "read")
	writer, _ := permissionKey(t, f, "write")
	now := time.Now().UTC()
	const addr = "192.0.2.113"
	grant := spec.GOSTWGPeers([]byte("fixture"), []byte("peers"))
	f.report.Status.Resources = &spec.Resources{Addresses: []string{addr}, SampledAt: now, ProbePort: 31002}
	f.report.Status.Drivers = append(f.report.Status.Drivers, spec.PluginFeature, spec.PluginBBRWrite, spec.PluginBBRFeature, spec.GOSTWireGuardFeature)
	f.report.Status.GOSTWGGrants = map[string]string{grant: grant}
	if _, err := f.exchange(f.peer, f.report); err != nil {
		t.Fatal(err)
	}
	f.updateBadge(updateSettings{Release: updatecenter.Release{Version: "v2.1.1", Android: true, Notes: "release-private-note"}})
	for _, c := range []webClient{f.admin, reader, writer, observer} {
		raw, _ := c.call(t, "GET /state", "", 200)
		var st spec.State
		if json.Unmarshal(raw, &st) != nil || len(st.Nodes) != 2 || len(st.Catalog.Services) == 0 {
			t.Fatal("missing visible node or service")
		}
		if bytes.Contains(raw, []byte(grant)) || bytes.Contains(raw, []byte(reader.token)) || bytes.Contains(raw, []byte(writer.token)) {
			t.Fatal("state contains a grant or API token")
		}
		admin := c.cookie == f.admin.cookie
		if (st.Controller != "") != admin || (st.UpdateAvailable != "") != admin || (len(st.Keys) > 0) != admin {
			t.Fatalf("incorrect management fields in state for admin=%t", admin)
		}
		for _, field := range []string{addr, spec.PluginFeature, spec.PluginBBRWrite, spec.PluginBBRFeature, f.Fingerprint(), "matrix-write"} {
			if bytes.Contains(raw, []byte(field)) != admin {
				t.Fatalf("incorrect state projection for admin=%t, field %q", admin, field)
			}
		}
	}
	mobile, _ := f.guest.call(t, "GET /public/mobile", "", 200)
	var info map[string]string
	if json.Unmarshal(mobile, &info) != nil || len(info) != 3 || info["version"] != "v2.1.1" || info["android"] != info["version"] || !strings.HasSuffix(info["url"], "/v2.1.1") {
		t.Fatal("public update response must contain only available platform, version and release URL")
	}

	// Seed both history and the polling fast path. Synthetic commands
	// remain in storage and must never be serialized into either response.
	path := []speedEdge{{From: "a", To: "ix", Endpoint: addr + ":20001", ProbePort: 31002}}
	speed := probeRun{
		Summary: probeSummary{
			probeInput: probeInput{Kind: "tcp-rate"}, ID: "active-speed", Revision: 2,
			Created: now, Expires: now.Add(time.Minute), Speed: &speedSummary{Live: true, Mbps: 12, Path: path},
		},
		Commands: []spec.ProbeCommand{{Secret: "synthetic-command-secret"}},
	}
	trace := probeRun{Summary: probeSummary{probeInput: probeInput{Kind: "mtr"}, ID: "trace-result", Finished: true, Created: now.Add(-time.Minute)}}
	if err := f.db.Update(func(tx *sql.Tx) error {
		if err := trace.persist(tx); err != nil {
			return err
		}
		return speed.persist(tx)
	}); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "?live=active-speed"} {
		for _, c := range []webClient{f.admin, observer} {
			raw, _ := c.call(t, "GET /observe/tests"+suffix, "", 200)
			admin := c.cookie == f.admin.cookie
			var rows []probeSummary
			if json.Unmarshal(raw, &rows) != nil || len(rows) == 0 || rows[0].ID != "active-speed" || rows[0].Speed == nil || rows[0].Speed.Mbps != 12 ||
				bytes.Contains(raw, []byte("synthetic-command-secret")) || bytes.Contains(raw, []byte("trace-result")) != (admin && suffix == "") {
				t.Fatalf("unexpected measurement projection for admin=%t, query %q", admin, suffix)
			}
			got := rows[0].Speed.Path
			if admin && !slices.Equal(got, path) || !admin && (len(got) != 0 || bytes.Contains(raw, []byte(addr)) || bytes.Contains(raw, []byte(`"probe_port"`))) {
				t.Fatalf("unexpected speed path for admin=%t, query %q", admin, suffix)
			}
		}
	}
}

func TestPermissionMatrixPortalSessions(t *testing.T) {
	f := permissionSite(t)
	const credentials = `{"email":"portal-owner@example.test","password":"matrix-fixture-pass"}`
	raw, _ := f.admin.call(t, "POST /commerce/accounts", credentials, 200)
	var owner struct{ ID string }
	if json.Unmarshal(raw, &owner) != nil || owner.ID == "" {
		t.Fatal("missing customer account")
	}
	login := func() webClient {
		t.Helper()
		c := f.guest
		_, r := c.call(t, "POST /portal/login", credentials, 200)
		c.cookie = r.Cookies()[0]
		return c
	}
	a, b := login(), login()
	_, separate := paymentBuyer(t, f.Server, f.guest, "unrelated@example.test")
	adjust := fmt.Sprintf(`{"action":"adjust","account":%q,"amount":215,"text":"owner-note","key":"matrix-adjust-1"}`, owner.ID)
	a.call(t, "POST /portal/action", adjust, 403)
	f.admin.call(t, "POST /commerce/action", adjust, 200)
	q := portalLedgerRequest{portalLedgerFilter: portalLedgerFilter{Account: owner.ID, Type: "ledger"}}
	first := portalLedgerRead(t, a, q, 200)
	if first.Summary == nil || first.Summary.Income != 215 || len(first.Items) != 1 || first.Items[0].Note != "owner-note" {
		t.Fatal("missing owner adjustment")
	}
	q.Cursor, q.Session, q.Export = first.First, first.Session, true
	if exported := portalLedgerRead(t, a, q, 200); len(exported.Items) != 1 || exported.Items[0].Cents != 215 || exported.Items[0].Note != "" {
		t.Fatal("unexpected ledger export")
	}
	withKey, _ := permissionKey(t, f, "write")
	withKey.cookie = a.cookie
	for _, c := range []webClient{b, separate, withKey} {
		portalLedgerRead(t, c, q, 401)
	}
	for _, enabled := range []bool{false, true} {
		f.admin.call(t, "POST /commerce/action", fmt.Sprintf(`{"action":"account","account":%q,"enabled":%t}`, owner.ID, enabled), 200)
		for _, c := range []webClient{a, b} {
			c.call(t, "GET /portal/state", "", 401)
			c.call(t, "GET /portal/metered", "", 401)
			portalLedgerRead(t, c, q, 401)
		}
		raw, _ := separate.call(t, "GET /portal/state", "", 200)
		if bytes.Contains(raw, []byte(owner.ID)) || bytes.Contains(raw, []byte("owner-note")) {
			t.Fatal("unrelated account saw protected ledger data")
		}
	}
	fresh := login()
	portalLedgerRead(t, fresh, q, 401)
	reopened := portalLedgerRead(t, fresh, portalLedgerRequest{portalLedgerFilter: q.portalLedgerFilter}, 200)
	if reopened.Session == first.Session || len(reopened.Items) != 1 || reopened.Items[0].Cents != 215 {
		t.Fatal("a fresh login should preserve ledger history with a new session")
	}
}
