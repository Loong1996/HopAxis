package control

import (
	"crypto"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/pquerna/otp/totp"
)

func TestSetupFirstSessionPairing(t *testing.T) {
	h, _ := panelFixture(t)
	p := servePanel(t, h)
	admin := p.guest.login(t)
	body := databaseJSON(map[string]any{"first_setup": true})
	raw, _ := admin.call(t, "POST /admin/factor/setup", body, 200)
	var offer struct {
		Secret, Ticket string
		Matrix         [][]bool
	}
	if json.Unmarshal(raw, &offer) != nil || offer.Secret == "" || len(offer.Matrix) < 20 {
		t.Fatal("missing enrollment QR")
	}
	otp, err := totp.GenerateCode(offer.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = admin.call(t, "POST /admin/factor/enable", databaseJSON(map[string]any{"ticket": offer.Ticket, "otp": otp}), 200)
	var codes struct{ Recovery []string }
	if json.Unmarshal(raw, &codes) != nil || len(codes.Recovery) != 8 {
		t.Fatal("missing recovery codes")
	}
	var db struct {
		Driver, Profile string
		Revision        int64
	}
	raw, _ = admin.call(t, "GET /database/health", "", 200)
	if json.Unmarshal(raw, &db) != nil {
		t.Fatal("db")
	}
	q := map[string]any{"first_setup": true, "new_password": adminTestPass, "pending": true, "apps_revision": 1, "driver": db.Driver, "profile": db.Profile, "revision": db.Revision, "selection": setupSelection{Name: "HopAxis", Layout: "classic", Enabled: []string{}}}
	admin.call(t, "POST /setup/finish", databaseJSON(q), 422)
	q["new_password"] = "new-password-during-setup"
	admin.call(t, "POST /setup/finish", databaseJSON(q), 200)
	p = p.reopen(t)
	_, response := p.guest.call(t, "POST /login", databaseJSON(map[string]string{"password": "new-password-during-setup", "otp": codes.Recovery[0]}), 200)
	admin = p.guest
	admin.cookie = response.Cookies()[0]
	admin.call(t, "POST /admin/factor/setup", body, 403)
	admin.call(t, "POST /setup/finish", databaseJSON(q), 403)
	admin.call(t, "POST /security/listeners", `{}`, 403)
}
func postRejoin(s *Server, addr string, v any) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", spec.RejoinPath, strings.NewReader(databaseJSON(v)))
	r.RemoteAddr = addr + ":45000"
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	w := httptest.NewRecorder()
	s.receiveRejoin(w, r)
	return w
}
func TestRejoinWindowBoundsAndNoReplay(t *testing.T) {
	s, guest := testFactorServer(t)
	admin := guest.login(t)
	other := guest.login(t)
	if postRejoin(s, "127.0.0.1", spec.Rejoin{}).Code != 404 {
		t.Fatal("default open")
	}
	guest.call(t, "POST /recovery/open", "{}", 401)
	admin.call(t, "POST /recovery/open", `{"minutes":15,"confirm":true,"password":"incorrect"}`, 403)
	admin.call(t, "POST /recovery/open", `{"minutes":500}`, 422)
	start := func() string {
		admin.call(t, "POST /recovery/open", databaseJSON(map[string]any{"confirm": true, "minutes": 5, "password": adminTestPass, "allow": []string{"127.0.0.0/8"}}), 200)
		challenge := postRejoin(s, "127.0.0.1", spec.Rejoin{})
		var header spec.RejoinReply
		if challenge.Code != 200 || json.Unmarshal(challenge.Body.Bytes(), &header) != nil || header.Window == "" {
			t.Fatal("no public challenge")
		}
		return header.Window
	}
	id := start()
	if postRejoin(s, "192.0.2.1", spec.Rejoin{}).Code != 404 {
		t.Fatal("untrusted source")
	}
	raw, _ := other.call(t, "GET /recovery/status", "", 200)
	if strings.Contains(string(raw), "pending") {
		t.Fatal("session leak")
	}
	startAt := time.Now()
	for i := 0; i < 2500; i++ {
		test := spec.Rejoin{Window: id, Salt: identity.Random(), Ticket: "enc1." + strings.Repeat("s", 72) + fmt.Sprint(i), Proof: "enc1." + strings.Repeat("b", 80)}
		postRejoin(s, fmt.Sprintf("127.0.%d.%d", i/254, i%254+1), test)
	}
	s.rejoin.mu.Lock()
	n, blocked := len(s.rejoin.w.pending), s.rejoin.w.blocked
	s.rejoin.w.expires = time.Now().Add(-time.Second)
	s.rejoin.mu.Unlock()
	t.Logf("2500 synthetic offers in %v, retained %d, blocked %d", time.Since(startAt), n, blocked)
	if n > 256 || blocked < 2244 {
		t.Fatal("unbounded offers")
	}
	admin.call(t, "POST /recovery/claim", `{"handles":["expired"]}`, 409)
	if postRejoin(s, "127.0.0.1", spec.Rejoin{}).Code != 404 {
		t.Fatal("expired")
	}
	if id == start() {
		t.Fatal("window reused")
	}
	if postRejoin(s, "127.0.0.1", spec.Rejoin{Window: id}).Code != 404 {
		t.Fatal("old session")
	}
	admin.call(t, "POST /logout", "{}", 200)
	if postRejoin(s, "127.0.0.1", spec.Rejoin{}).Code != 404 {
		t.Fatal("after logout")
	}
}

func TestRejoinAuthenticatedDeliveryRetry(t *testing.T) {
	s, guest := testFactorServer(t)
	admin := guest.login(t)
	master, base, a, e := s.recoveryKeys(s.db)
	if e != nil {
		t.Fatal(e)
	}
	n := spec.Node{ID: "old", Name: "recovered-front", Address: "192.0.2.20"}
	csr, priv, e := identity.CSR(n.ID, "")
	if e != nil {
		t.Fatal(e)
	}
	crt, e := s.auth.Root.Client(n.ID, csr)
	if e != nil {
		t.Fatal(e)
	}
	pair, e := (identity.Pair{Cert: crt, Key: priv}).TLS()
	if e != nil {
		t.Fatal(e)
	}
	mem := recoveryIdentity{Node: n, Pin: identity.Fingerprint(pair.Leaf), Key: identity.Random() + identity.Random()}
	ticket, e := identity.SealMaterial(memberKey(base, a), envelopeScope, databaseJSON(mem))
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 2; i++ {
		admin.call(t, "POST /recovery/open", databaseJSON(map[string]any{"minutes": 5, "password": adminTestPass, "confirm": true}), 200)
		var c spec.RejoinReply
		if e = json.Unmarshal(postRejoin(s, "127.0.0.1", spec.Rejoin{}).Body.Bytes(), &c); e != nil {
			t.Fatal(e)
		}
		scope := spec.RejoinScope(c.Window, c.Pin)
		p := spec.RejoinProof{Challenge: identity.Random(), CSR: csr}
		_, p.Signature, e = identity.SignProof(pair.PrivateKey.(crypto.Signer), []byte(scope+"/"+p.Challenge))
		if e != nil {
			t.Fatal(e)
		}
		proof, e := identity.SealMaterial(mem.Key, scope+"/offer", databaseJSON(p))
		if e != nil {
			t.Fatal(e)
		}
		q := spec.Rejoin{Window: c.Window, Salt: master.Salt, Ticket: ticket, Proof: proof}
		if postRejoin(s, "127.0.0.1", q).Code != 200 {
			t.Fatal("offer")
		}
		raw, _ := admin.call(t, "GET /recovery/status", "", 200)
		if strings.Contains(string(raw), n.Name) || strings.Contains(string(raw), mem.Key) {
			t.Fatal("pre-verification leak")
		}
		admin.call(t, "POST /recovery/verify", databaseJSON(recoveryInput{Password: adminTestPass}), 200)
		raw, _ = admin.call(t, "GET /recovery/status", "", 200)
		var rows struct{ Nodes []rejoinOffer }
		if json.Unmarshal(raw, &rows) != nil || len(rows.Nodes) != 1 || rows.Nodes[0].ID != n.ID || rows.Nodes[0].Conflict != "" || strings.Contains(string(raw), mem.Key) {
			t.Fatal("invalid selection")
		}
		selected := databaseJSON(map[string][]string{"handles": {rows.Nodes[0].Handle}})
		admin.call(t, "POST /recovery/claim", selected, 200)
		admin.call(t, "POST /recovery/claim", selected, 409)
		if i == 1 {
			var approved spec.RejoinReply
			if json.Unmarshal(postRejoin(s, "127.0.0.1", q).Body.Bytes(), &approved) != nil || approved.Grant == "" {
				t.Fatal("missing grant")
			}
			if _, e = identity.OpenMaterial(mem.Key, scope+"/grant", approved.Grant); e != nil {
				t.Fatal(e)
			}
			if _, e = identity.OpenMaterial(mem.Key, scope+"/another-panel/grant", approved.Grant); e == nil {
				t.Fatal("unbound grant")
			}
		}
		admin.call(t, "POST /recovery/stop", "{}", 200)
		if postRejoin(s, "127.0.0.1", q).Code != http.StatusNotFound {
			t.Fatal("stop")
		}
	}
}
