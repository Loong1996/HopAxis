package control

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/pquerna/otp/totp"
)

func customerInfo(t *testing.T, h *accessSite, id string) customerReview {
	t.Helper()
	raw, _ := h.admin.call(t, "GET /commerce/customer?account="+id, "", 200)
	return accessRead[customerReview](t, raw)
}
func customerRequest(t *testing.T, h *accessSite, id, action string) customerCommand {
	t.Helper()
	v := customerInfo(t, h, id)
	return customerCommand{Account: id, Revision: v.Revision, Email: v.Email, Action: action, Reason: "synthetic review", botCredentialsCheck: botCredentialsCheck{Password: "testing-credential-2026", Confirm: true}}
}
func TestCustomerProfileDirectory(t *testing.T) {
	h := accessFixture(t)
	email := "profile@example.test"
	id := h.customer(t, email)
	other := h.customer(t, "other@example.test")
	c := h.loginCustomer(t, email)
	c.call(t, "GET /portal/profile?account="+other, "", 409)
	c.call(t, "POST /commerce/directory", "{}", 401)
	h.admin.call(t, "POST /commerce/directory", `{"size":101}`, 422)
	body := profileEdit{Account: id, Version: new(int64(0)), Name: "Alice 晴", Note: "专区_100%!", Avatar: "random"}
	post := func(in profileEdit, want int) profileView {
		t.Helper()
		raw, _ := c.call(t, "POST /portal/profile", accessJSON(in), want)
		if want != 200 {
			return profileView{}
		}
		return accessRead[profileView](t, raw)
	}
	v := post(body, 200)
	if v.Name != body.Name || v.Preset < 2 || v.Version != 1 || v.Limit != 3 {
		t.Fatal("profile did not persist")
	}
	post(body, 409)
	body.Version = &v.Version
	body.Limit = new(1)
	post(body, 403)
	body.Avatar = "preset"
	body.Preset = 4
	raw, _ := h.admin.call(t, "POST /commerce/profile", accessJSON(body), 200)
	v = accessRead[profileView](t, raw)
	if v.Preset != 4 || v.Limit != 1 {
		t.Fatal("admin quota")
	}
	body.Limit = nil
	body.Avatar = "upload"
	body.Image = []byte("<svg/>")
	post(body, 422)
	var imageFile bytes.Buffer
	settlementCheck(t, png.Encode(&imageFile, image.NewRGBA(image.Rect(0, 0, 257, 1))))
	body.Image = imageFile.Bytes()
	post(body, 422)
	imageFile.Reset()
	settlementCheck(t, png.Encode(&imageFile, image.NewRGBA(image.Rect(0, 0, 4, 4))))
	body.Image = append(imageFile.Bytes(), []byte("discard-me")...)
	v = post(body, 200)
	if v.Preset != 0 || v.Used != 1 || len(v.Image) == 0 || bytes.Contains(v.Image, []byte("discard-me")) {
		t.Fatal("upload was not sanitized")
	}
	post(body, 429)
	body.Avatar = "preset"
	body.Image = nil
	v = post(body, 200)
	if len(v.Image) != 0 || v.Used != 1 {
		t.Fatal("preset restored quota")
	}
	if e := persist.Load(h.db, customerAvatarKey+id, &body.Image); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("old avatar retained")
	}
	page := func(payload any) customerPage {
		t.Helper()
		raw, _ := h.admin.call(t, "POST /commerce/directory", accessJSON(payload), 200)
		if bytes.Contains(raw, []byte("password")) || bytes.Contains(raw, []byte("invite")) {
			t.Fatal("private field exposed")
		}
		return accessRead[customerPage](t, raw)
	}
	for _, query := range []string{"aLIce", "专区", "_100%!", "PROFILE@", id} {
		p := page(map[string]any{"query": query})
		if p.Total != 1 || len(p.Items) != 1 || p.Items[0].ID != id || p.Items[0].Note != body.Note {
			t.Fatal("wrong directory match", query, p)
		}
	}
	if a, b := page(map[string]int{"size": 1}), page(map[string]int{"size": 1, "page": 1}); a.Total != 2 || a.Enabled != 2 || a.Items[0].ID != other || b.Items[0].ID != id {
		t.Fatal("page overlap")
	}
	if p := page(map[string]any{"ids": []string{id, other}}); len(p.Items) != 2 || p.Items[0].ID != id {
		t.Fatal("wrong selected IDs")
	}
	if p := page(map[string]string{"scope": "funded"}); p.Total != 0 {
		t.Fatal("unfunded account included")
	}
}

func TestCustomerManagement(t *testing.T) {
	h := accessFixture(t)
	email := "review@example.test"
	id := h.customer(t, email)
	c := h.loginCustomer(t, email)
	cmd := customerRequest(t, h, id, "promote")
	cmd.Username = "synthetic"
	cmd.Role = "admin"
	h.admin.call(t, "POST /commerce/customer", accessJSON(cmd), 422)
	cmd.Role = "observer"
	c.call(t, "POST /commerce/customer", accessJSON(cmd), 401)
	cmd.Password = "incorrect"
	h.admin.call(t, "POST /commerce/customer", accessJSON(cmd), 403)
	cmd.Password = "testing-credential-2026"
	raw, _ := h.admin.call(t, "POST /commerce/customer", accessJSON(cmd), 200)
	credentials := accessRead[customerResult](t, raw)
	if credentials.Password == "" || credentials.Secret == "" || credentials.Password == accessPassword {
		t.Fatal("staff credentials missing")
	}
	h.admin.call(t, "POST /commerce/customer", accessJSON(cmd), 409)
	code, e := totp.GenerateCode(credentials.Secret, time.Now())
	settlementCheck(t, e)
	login := map[string]string{"username": cmd.Username, "password": credentials.Password, "otp": code}
	staff := loginStaff(t, h.guest, accessJSON(login))
	staff.call(t, "POST /commerce/directory", "{}", 403)
	staff.call(t, "POST /commerce/customer", accessJSON(cmd), 403)
	staff.call(t, "GET /portal/state", "", 401)
	current := customerInfo(t, h, id)
	if pre24Rollback(h.db) == nil {
		t.Fatal("downgrade would lose linked staff restrictions")
	}
	if current.Staff == nil || current.Staff.Role != "observer" {
		t.Fatal("role")
	}
	h.admin.call(t, "POST /staff/synthetic/mfa", accessJSON(map[string]any{"version": current.Staff.Version, "mfa": false}), 403)
	cmd = customerRequest(t, h, id, "demote")
	h.admin.call(t, "POST /commerce/customer", accessJSON(cmd), 200)
	staff.call(t, "GET /state", "", 401)
	c.call(t, "GET /portal/state", "", 200)
	raw, _ = h.admin.call(t, "GET /audit", "", 200)
	if bytes.Contains(raw, []byte(credentials.Secret)) || bytes.Contains(raw, []byte(credentials.Password)) || !bytes.Contains(raw, []byte("customer_demote")) || !bytes.Contains(raw, []byte("customer_promote")) {
		t.Fatal("incorrect management audit")
	}
}

func TestCustomerRecoveryAndClosure(t *testing.T) {
	h := accessFixture(t)
	email := "restore@example.test"
	id := h.customer(t, email)
	c := h.loginCustomer(t, email)
	other := h.customer(t, "untouched@example.test")
	keep := h.loginCustomer(t, "untouched@example.test")
	secret := "JBSWY3DPEHPK3PXP"
	for _, user := range []string{id, other} {
		_, e := h.db.Exec("INSERT INTO portal_totp(account,secret,recovery,last_step) VALUES(?,?,?,?) ON CONFLICT DO NOTHING", user, secret, "", 0)
		settlementCheck(t, e)
	}
	cmd := customerRequest(t, h, id, "password")
	cmd.NewPassword = "only-a-test-password"
	h.admin.call(t, "POST /commerce/action", accessJSON(commerceCommand{Account: id, Action: "password", Password: cmd.NewPassword}), 403)
	h.admin.call(t, "POST /commerce/customer", accessJSON(cmd), 200)
	c.call(t, "GET /portal/state", "", 401)
	h.guest.call(t, "POST /portal/login", accessJSON(commerceLogin{Email: email, Password: cmd.NewPassword}), 403)
	stale := cmd
	stale.Action = "remove_mfa"
	h.admin.call(t, "POST /commerce/customer", accessJSON(stale), 409)
	h.admin.call(t, "POST /commerce/customer", accessJSON(customerRequest(t, h, id, "remove_mfa")), 200)
	if !customerInfo(t, h, other).MFA {
		t.Fatal("wrong account changed")
	}
	keep.call(t, "GET /portal/state", "", 200)
	_, res := h.guest.call(t, "POST /portal/login", accessJSON(commerceLogin{Email: email, Password: cmd.NewPassword}), 200)
	c.cookie = res.Cookies()[0]
	h.admin.call(t, "POST /commerce/customer", accessJSON(customerRequest(t, h, id, "delete")), 409)
	h.admin.call(t, "POST /commerce/customer", accessJSON(customerRequest(t, h, id, "offboard")), 200)
	c.call(t, "GET /portal/state", "", 401)
	h.admin.call(t, "POST /commerce/customer", accessJSON(customerRequest(t, h, id, "delete")), 200)
	h.admin.call(t, "GET /commerce/customer?account="+id, "", 404)
	keep.call(t, "GET /portal/state", "", 200)
}

func TestCustomerClosureDependencies(t *testing.T) {
	h := accessFixture(t)
	id := h.customer(t, "books@example.test")
	settlementCheck(t, h.db.Update(func(tx *sql.Tx) error {
		if e := commerceMove(tx, id, "test-first", "adjust", "synthetic", 100); e != nil {
			return e
		}
		return commerceMove(tx, id, "test-second", "adjust", "synthetic", -100)
	}))
	h.admin.call(t, "POST /commerce/customer", accessJSON(customerRequest(t, h, id, "offboard")), 200)
	v := customerInfo(t, h, id)
	if v.Cents != 0 || len(v.Blockers) == 0 {
		t.Fatal("history overlooked")
	}
	h.admin.call(t, "POST /commerce/customer", accessJSON(customerRequest(t, h, id, "delete")), 409)
	id = h.customer(t, "dependency@example.test")
	h.admin.call(t, "POST /commerce/customer", accessJSON(customerRequest(t, h, id, "offboard")), 200)
	stale := customerRequest(t, h, id, "delete")
	settlementCheck(t, persist.Save(h.db, "synthetic/entitlements", []string{id}))
	h.admin.call(t, "POST /commerce/customer", accessJSON(stale), 409)
	if len(customerInfo(t, h, id).Blockers) == 0 {
		t.Fatal("KV dependency overlooked")
	}
}

func TestCustomerStaffFreezeAndAdminFactor(t *testing.T) {
	h := accessFixture(t)
	id := h.customer(t, "frozen@example.test")
	factor := adminFactor{Mode: "enabled", Secret: "JBSWY3DPEHPK3PXP", LastStep: 1}
	settlementCheck(t, persist.Save(h.db, adminFactorKey, factor))
	cmd := customerRequest(t, h, id, "promote")
	cmd.Role = "auditor"
	cmd.Username = "frozen"
	h.admin.call(t, "POST /commerce/customer", accessJSON(cmd), 403)
	cmd.OTP, _ = totp.GenerateCode(factor.Secret, time.Now())
	raw, _ := h.admin.call(t, "POST /commerce/customer", accessJSON(cmd), 200)
	result := accessRead[customerResult](t, raw)
	code, _ := totp.GenerateCode(result.Secret, time.Now())
	staff := loginStaff(t, h.guest, accessJSON(map[string]string{"username": "frozen", "password": result.Password, "otp": code}))
	staff.call(t, "GET /audit", "", 200)
	for _, enabled := range []bool{false, true} {
		h.admin.call(t, "POST /commerce/action", accessJSON(commerceCommand{Action: "account", Account: id, Enabled: enabled}), 200)
		staff.call(t, "GET /state", "", 401)
	}
	reset := customerRequest(t, h, id, "password")
	reset.NewPassword = "synthetic-new-password"
	reset.OTP = cmd.OTP
	h.admin.call(t, "POST /commerce/customer", accessJSON(reset), 403)
}

func TestCustomerMail(t *testing.T) {
	h := accessFixture(t)
	email := "mail@example.test"
	id := h.customer(t, email)
	cmd := customerMailCommand{Account: id, Key: identity.Random(), Revision: customerInfo(t, h, id).Revision, Title: "测试标题", Text: "仅测试收件箱", Confirm: true}
	h.admin.call(t, "POST /commerce/customer/mail", accessJSON(cmd), 409)
	settlementCheck(t, persist.Save(h.db, verifiedEmailKey(id), identity.Hash(email)))
	cmd.Revision = customerInfo(t, h, id).Revision
	var calls atomic.Int32
	h.portalAuth.send = func(_ context.Context, kind, to, msg string) error {
		calls.Add(1)
		if kind != "email" || to != email || !strings.HasPrefix(msg, "测试标题\n\n") {
			return errors.New("wrong target")
		}
		if strings.Contains(msg, "失败") {
			return errors.New("private SMTP detail")
		}
		return nil
	}
	h.admin.call(t, "POST /commerce/customer/mail", accessJSON(cmd), 200)
	h.admin.call(t, "POST /commerce/customer/mail", accessJSON(cmd), 409)
	cmd.Key = identity.Random()
	h.admin.call(t, "POST /commerce/customer/mail", accessJSON(cmd), 409)
	cmd.Text = "模拟失败"
	raw, _ := h.admin.call(t, "POST /commerce/customer/mail", accessJSON(cmd), 502)
	if bytes.Contains(raw, []byte("private SMTP detail")) {
		t.Fatal("SMTP error exposed")
	}
	h.admin.call(t, "POST /commerce/customer/mail", accessJSON(cmd), 409)
	if calls.Load() != 2 {
		t.Fatal("duplicate delivery")
	}
	audit, _ := h.admin.call(t, "GET /audit", "", 200)
	for _, s := range []string{"customer_mail_pending", "customer_mail_sent", "customer_mail_uncertain"} {
		if !bytes.Contains(audit, []byte(s)) {
			t.Fatal("missing audit", s)
		}
	}
	if bytes.Contains(audit, []byte(cmd.Text)) || bytes.Contains(audit, []byte(cmd.Title)) {
		t.Fatal("mail content in audit")
	}
}

func TestCustomerSupportIsolation(t *testing.T) {
	h := accessFixture(t)
	id := h.customer(t, "support@example.test")
	h.config.Support = true
	h.save(t)
	raw, _ := h.admin.call(t, "POST /commerce/support", accessJSON(map[string]any{"account": id, "revision": h.config.Revision, "reason": "synthetic read-only session"}), 200)
	entry := accessRead[struct{ Entry string }](t, raw)
	raw, res := h.admin.call(t, "POST /portal/support/enter", accessJSON(entry), 200)
	tab := accessRead[struct{ Tab string }](t, raw)
	with := func(r *http.Request) { r.AddCookie(res.Cookies()[0]); r.Header.Set(supportHeader, tab.Tab) }
	for _, endpoint := range []string{"POST /portal/profile", "GET /portal/profile", "POST /portal/federation/finish", "POST /portal/security/reset", "POST /commerce/customer", "POST /commerce/customer/mail", "POST /commerce/directory", "POST /portal/action", "POST /pay"} {
		h.admin.call(t, endpoint, "{}", 403, with)
	}
	ctx := context.WithValue(context.Background(), supportContextKey{}, &portalProof{Account: id, Actions: []string{"purchase"}, Expires: time.Now().Unix() + 30})
	if e := supportSelfAction(nil, (&http.Request{}).WithContext(ctx), "purchase", ""); e == nil {
		t.Fatal("unexpected payment authorization")
	}
}

func seedCustomerBrowser(t *testing.T, h *accessSite) string {
	t.Helper()
	for i := 0; i < 27; i++ {
		h.customer(t, fmt.Sprintf("page%02d@example.test", i))
	}
	id := h.customer(t, "primary@example.test")
	settlementCheck(t, persist.Save(h.db, verifiedEmailKey(id), identity.Hash("primary@example.test")))
	return id
}
