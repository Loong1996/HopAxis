package control

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type runningPanel struct {
	*PanelSession
	guest webClient
	stop  func()
}

func panelFixture(t *testing.T) (*PanelHost, int) {
	t.Helper()
	selectFixtureStore(t)
	t.Setenv("HOPAXIS_PANEL_CA_FILE", "")
	t.Setenv("HOPAXIS_MANAGEMENT_ORIGINS", "https://localhost:443")
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := l.Addr().(*net.TCPAddr).Port
	t.Setenv("HOPAXIS_PANEL_PORTS", strconv.Itoa(port))
	h, e := NewPanelHost(Options{DataDir: t.TempDir(), Password: adminTestPass, Profile: "light"}, "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(h.Close)
	l.Close()
	return h, port
}
func servePanel(t *testing.T, h *PanelHost) runningPanel {
	t.Helper()
	s, l, p, e := h.Open()
	if e != nil {
		t.Fatal(e)
	}
	roots, e := s.auth.Root.Root()
	if e != nil {
		t.Fatal(e)
	}
	s.DatabaseRestart()
	cancel := p.WatchExpiry()
	server := &http.Server{Handler: p.Handler(), TLSConfig: p.TLSConfig(), ReadHeaderTimeout: 5 * time.Second}
	served := make(chan error, 1)
	go func() { served <- server.ServeTLS(l, "", "") }()
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}, DisableKeepAlives: true}
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		ctx, end := context.WithTimeout(context.Background(), 5*time.Second)
		defer end()
		if e := server.Shutdown(ctx); e != nil {
			t.Error(e)
		}
		if e := <-served; !errors.Is(e, http.ErrServerClosed) {
			t.Error(e)
		}
		if e := s.Close(); e != nil {
			t.Error(e)
		}
	}
	t.Cleanup(stop)
	return runningPanel{p, webClient{base: "https://" + l.Addr().String() + "/api/v2", http: &http.Client{Transport: tr, Timeout: 15 * time.Second}}, stop}
}
func (p runningPanel) reopen(t *testing.T) runningPanel {
	t.Helper()
	select {
	case <-p.s.DatabaseRestart():
	case <-time.After(5 * time.Second):
		t.Fatal("missing panel restart")
	}
	p.stop()
	return servePanel(t, p.host)
}

func TestSetupCapabilityRequiresPanelHost(t *testing.T) {
	_, _, standalone := appTestConsole(t, lightTestOptions(t))
	if _, res := standalone.call(t, "GET /state", "", 200); res.Header.Get("X-HopAxis-Setup") != "" {
		t.Fatal("a standalone HTTP handler advertised an unavailable setup wizard")
	}
	standalone.call(t, "GET /setup/status", "", 409)

	host, _ := panelFixture(t)
	admin := servePanel(t, host).guest.login(t)
	if _, res := admin.call(t, "GET /state", "", 200); res.Header.Get("X-HopAxis-Setup") != "v1" {
		t.Fatal("missing setup capability in the managed panel")
	}
	admin.call(t, "GET /setup/status", "", 200)
}

func TestPanelSetupAndExisting(t *testing.T) {
	h, _ := panelFixture(t)
	p := servePanel(t, h)
	p.guest.call(t, "GET /setup/status", "", 401)
	p.guest.call(t, "POST /setup/finish", "{}", 401)
	p.guest.call(t, "GET /panel/status", "", 401)
	admin := p.guest.login(t)
	other := p.guest.login(t)
	info, _ := admin.call(t, "GET /setup/status", "", 200)
	if !strings.Contains(string(info), `"pending":true`) {
		t.Fatal("missing fresh marker")
	}
	admin.call(t, "POST /apps", `{"id":"themes","action":"enable","revision":1}`, 200)
	health, _ := admin.call(t, "GET /database/health", "", 200)
	var db struct {
		Driver, Profile string
		Revision        int64
	}
	if json.Unmarshal(health, &db) != nil || db.Driver != "sqlite" {
		t.Fatal("expected sqlite")
	}
	q := map[string]any{"password": adminTestPass, "new_password": "new-panel-password-temporary", "confirm": true, "pending": true, "apps_revision": 1, "driver": db.Driver, "profile": db.Profile, "revision": db.Revision}
	admin.call(t, "POST /setup/finish", databaseJSON(q), 409)
	q["apps_revision"] = 2
	q["password"] = "wrong"
	admin.call(t, "POST /setup/finish", databaseJSON(q), 403)
	q["password"] = adminTestPass
	admin.call(t, "POST /setup/finish", databaseJSON(q), 200)
	p = p.reopen(t)
	admin.call(t, "GET /state", "", 401)
	other.call(t, "GET /state", "", 401)
	p.guest.call(t, "POST /login", factorCredentials(""), 401)
	_, res := p.guest.call(t, "POST /login", `{"password":"new-panel-password-temporary"}`, 200)
	admin = p.guest
	admin.cookie = res.Cookies()[0]
	info, _ = admin.call(t, "GET /setup/status", "", 200)
	if !strings.Contains(string(info), `"pending":false`) || !p.s.appEnabled("themes") {
		t.Fatal("saved settings not restored")
	}
	// A pre-wizard database lacks the key, even at revision zero.
	empty, e := persist.Open(t.TempDir(), "test", "")
	if e != nil {
		t.Fatal(e)
	}
	defer empty.Close()
	if pending, e := setupPending(empty); e != nil || pending {
		t.Fatal("legacy database opted into setup")
	}
}

type panelTicket struct {
	Ticket      string
	Certificate panelCertificate
}

func previewPanel(t *testing.T, admin webClient, q panelChange) panelTicket {
	t.Helper()
	raw, _ := admin.call(t, "POST /panel/preview", databaseJSON(q), 200)
	var v panelTicket
	if json.Unmarshal(raw, &v) != nil || v.Ticket == "" || strings.Contains(string(raw), "PRIVATE KEY") {
		t.Fatal("invalid preview")
	}
	return v
}
func stagePanel(t *testing.T, admin webClient, v panelTicket) {
	t.Helper()
	admin.call(t, "POST /panel/apply", databaseJSON(map[string]any{"password": adminTestPass, "confirm": true, "ticket": v.Ticket, "new_pin": v.Certificate.Pin}), 200)
}
func decidePanel(t *testing.T, p runningPanel, keep bool) {
	t.Helper()
	admin := p.guest.login(t)
	raw, _ := admin.call(t, "GET /panel/status", "", 200)
	var st struct {
		Trial   string
		Matched bool
	}
	if json.Unmarshal(raw, &st) != nil || st.Trial == "" || !st.Matched {
		t.Fatal("expected pending trial")
	}
	q := databaseJSON(map[string]any{"trial": st.Trial, "confirm": true, "keep": keep, "password": adminTestPass})
	if keep {
		admin.call(t, "POST /panel/decision", q, 409, func(r *http.Request) { r.Host = "unapproved.invalid" })
	}
	admin.call(t, "POST /panel/decision", q, 200)
}

func TestPanelTLSReopenAndLegacyNode(t *testing.T) {
	h, port := panelFixture(t)
	p := servePanel(t, h)
	s := p.s
	submit(t, s, spec.Catalog{Nodes: []spec.Node{{ID: "old", Address: "127.0.0.1"}}}, 0)
	reg, e := s.registration("old", false)
	if e != nil {
		t.Fatal(e)
	}
	csr, key, e := identity.CSR("old", "")
	if e != nil {
		t.Fatal(e)
	}
	leaf, e := s.enroll(spec.Enrollment{ID: "old", CSR: csr, Token: reg["token"].(string)})
	if e != nil {
		t.Fatal(e)
	}
	node, e := (identity.Pair{Cert: leaf, Key: key}).TLS()
	if e != nil {
		t.Fatal(e)
	}
	pin, e := identity.Pin(s.Fingerprint())
	if e != nil {
		t.Fatal(e)
	}
	pin.Certificates = []tls.Certificate{node}
	nodeHTTP := &http.Client{Transport: &http.Transport{TLSClientConfig: pin, DisableKeepAlives: true}, Timeout: 15 * time.Second}
	exchange := func(p runningPanel) string {
		client := webClient{base: p.guest.base, http: nodeHTTP}
		_, resp := client.call(t, "POST /node/exchange", `{"status":{"id":"old"}}`, 200)
		return identity.Hash(string(resp.TLS.PeerCertificates[0].Raw))
	}
	before := exchange(p)
	admin := p.guest.login(t)
	other := p.guest.login(t)
	origin := "https://127.0.0.1:" + strconv.Itoa(port)
	q := panelChange{Mode: "self", Origin: origin, Port: port}
	v := previewPanel(t, admin, q)
	if v.Certificate.Pin != s.Fingerprint() || v.Certificate.Digest == before {
		t.Fatal("reissue changed pin or reused leaf")
	}
	other.call(t, "POST /panel/apply", databaseJSON(map[string]any{"ticket": v.Ticket, "confirm": true, "password": adminTestPass}), 409)
	stagePanel(t, admin, v)
	p = p.reopen(t)
	admin.base = p.guest.base
	admin.call(t, "GET /state", "", 401)
	if p.port != port || exchange(p) != v.Certificate.Digest {
		t.Fatal("trial not live")
	}
	decidePanel(t, p, true)
	p = p.reopen(t)
	if p.s.options.Advertise != origin || p.s.auth.Root != s.auth.Root || exchange(p) != v.Certificate.Digest {
		t.Fatal("confirmed endpoint identity")
	}
	p.stop()
	next, e := NewPanelHost(h.base, h.addr)
	if e != nil {
		t.Fatal(e)
	}
	defer next.Close()
	p = servePanel(t, next)
	if p.port != port || exchange(p) != v.Certificate.Digest {
		t.Fatal("cold restart lost binding")
	}
	admin = p.guest.login(t)
	wrong, e := s.auth.Root.PanelServer("other", "127.0.0.1")
	if e != nil {
		t.Fatal(e)
	}
	q.Mode, q.Certificate, q.Key = "upload", wrong.Cert, wrong.Key
	admin.call(t, "POST /panel/preview", databaseJSON(q), 409)
	q.Certificate, q.Key = s.auth.Server.Cert, s.auth.Server.Key
	stagePanel(t, admin, previewPanel(t, admin, q))
	p = p.reopen(t)
	if exchange(p) != before {
		t.Fatal("PEM replacement not served")
	}
	decidePanel(t, p, true)
	p = p.reopen(t)
	if exchange(p) != before || !panelPrivate(p.s.options.KeyFile, false) {
		t.Fatal("uploaded key lost or insecure")
	}
}

func TestPanelTLSUndoTimeoutAndAuthorization(t *testing.T) {
	h, port := panelFixture(t)
	p := servePanel(t, h)
	old := p.port
	admin := p.guest.login(t)
	origin := "https://127.0.0.1:" + strconv.Itoa(port)
	q := panelChange{Origin: origin, Port: port, Mode: "self"}
	for _, bad := range []panelChange{
		{Origin: "https://evil.invalid", Port: port, Mode: "self"},
		{Origin: origin, Port: 1, Mode: "self"},
		{Origin: origin, Port: port, Mode: "upload", Key: "invalid"},
		{Origin: origin, Port: port, Mode: "upload", Certificate: p.s.auth.Root.Cert, Key: p.s.auth.Root.Key},
	} {
		admin.call(t, "POST /panel/preview", databaseJSON(bad), 422)
	}
	stagePanel(t, admin, previewPanel(t, admin, q))
	p = p.reopen(t)
	p.guest.login(t).call(t, "POST /database/test", `{"action":"copy","target":"sqlite"}`, 503)
	decidePanel(t, p, false)
	p = p.reopen(t)
	if p.port != old || p.trial != nil {
		t.Fatal("explicit undo failed")
	}
	admin = p.guest.login(t)
	stagePanel(t, admin, previewPanel(t, admin, q))
	p.stop()
	h.trial.deadline = time.Now().Add(time.Second)
	p = servePanel(t, h)
	if p.port != port {
		t.Fatal("expected candidate")
	}
	p = p.reopen(t)
	if p.port != old || p.trial != nil {
		t.Fatal("timeout rollback failed")
	}
	if _, err := os.Stat(filepath.Join(h.base.DataDir, "panel-https.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unconfirmed binding persisted")
	}
}

func TestPanelPublicPortAndFactor(t *testing.T) {
	h, _ := panelFixture(t)
	// This case needs a completed installation before creating an API key.
	h.base.UnattendedSetup = true
	const public = "https://panel.test.invalid:8443"
	t.Setenv("HOPAXIS_MANAGEMENT_ORIGINS", public)
	p := servePanel(t, h)
	admin := p.guest.login(t)
	oldPin := p.s.Fingerprint()
	raw, _ := admin.call(t, "POST /keys", `{"name":"panel-test","scope":"write"}`, 200)
	var key struct{ Token string }
	if json.Unmarshal(raw, &key) != nil || key.Token == "" {
		t.Fatal("missing API key")
	}
	api := admin
	api.token = key.Token
	api.call(t, "GET /setup/status", "", 403)
	api.call(t, "POST /panel/preview", "{}", 403)
	api.call(t, "POST /setup/finish", "{}", 403)
	q := panelChange{Mode: "self", Origin: public, Port: p.port}
	admin.call(t, "POST /panel/preview", databaseJSON(q), 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") })
	// Keep the listener unchanged while independently changing
	// the name presented on a TLS passthrough. No real DNS or proxy involved.
	f := adminFactor{Mode: "enabled", Secret: identity.Random(), LastStep: time.Now().Unix() / 30}
	codes := f.issueCodes()
	if e := persist.Save(p.s.db, adminFactorKey, f); e != nil {
		t.Fatal(e)
	}
	v := previewPanel(t, admin, q)
	req := map[string]any{"ticket": v.Ticket, "confirm": true, "password": adminTestPass}
	admin.call(t, "POST /panel/apply", databaseJSON(req), 403)
	req["otp"] = codes[0]
	admin.call(t, "POST /panel/apply", databaseJSON(req), 200)
	p = p.reopen(t)
	if p.port != q.Port || p.s.options.Advertise != public || p.s.Fingerprint() != oldPin {
		t.Fatal("unexpected listener, public address or pin")
	}
	web := p.guest
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(p.port))
	tr := web.http.Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp4", addr)
	}
	web.base = public + "/api/v2"
	web.http = &http.Client{Transport: tr, Timeout: 15 * time.Second}
	web.call(t, "POST /login", factorCredentials(codes[0]), 403)
	_, r := web.call(t, "POST /login", factorCredentials(codes[1]), 200)
	web.cookie = r.Cookies()[0]
	web.call(t, "POST /panel/decision", databaseJSON(map[string]any{"trial": p.trial.id, "keep": true, "confirm": true, "password": adminTestPass, "otp": codes[2]}), 200)
	p = p.reopen(t)
	if p.s.installationCA("")["origin"] != public || p.s.Fingerprint() != oldPin {
		t.Fatal("confirmed SAN missing from installation CA validation")
	}
}

func TestPanelBusyPortKeepsOriginal(t *testing.T) {
	h, _ := panelFixture(t)
	p := servePanel(t, h)
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	t.Setenv("HOPAXIS_PANEL_PORTS", strconv.Itoa(port))
	admin := p.guest.login(t)
	v := previewPanel(t, admin, panelChange{Origin: "https://" + l.Addr().String(), Port: port, Mode: "keep"})
	req := databaseJSON(map[string]any{"ticket": v.Ticket, "password": adminTestPass, "confirm": true})
	admin.call(t, "POST /panel/apply", req, 409)
	admin.call(t, "GET /state", "", 200)
	if p.stopped.Load() || h.trial != nil || h.reserved != nil {
		t.Fatal("busy port interrupted the active controller")
	}
}
