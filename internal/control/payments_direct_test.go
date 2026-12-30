package control

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/payments"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type directSite struct {
	*inventorySite
	signer  *rsa.PrivateKey
	p       *paymentServer
	gateway payments.Gateway
}

func newDirectSite(t *testing.T, live bool) *directSite {
	t.Helper()
	for _, v := range os.Environ() {
		if name, _, _ := strings.Cut(v, "="); strings.HasPrefix(name, "HOPAXIS_") && !integrationDBKey(t, name) {
			t.Setenv(name, "")
		}
	}
	merchant, err := rsa.GenerateKey(rand.Reader, 2048)
	settlementCheck(t, err)
	platform, err := rsa.GenerateKey(rand.Reader, 2048)
	settlementCheck(t, err)
	public, err := x509.MarshalPKIXPublicKey(platform.Public())
	settlementCheck(t, err)
	cfg := payments.Config{Origin: "https://panel.test", Channels: map[string]payments.Channel{
		"alipay": {Merchant: "208871", App: "test-app", Live: live,
			Private: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(merchant)})),
			Public:  string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public}))},
	}}
	file := filepath.Join(t.TempDir(), "merchants.json")
	settlementCheck(t, os.WriteFile(file, []byte(accessJSON(cfg)), 0600))
	t.Setenv("HOPAXIS_PAYMENT_FILE", file)
	s := newInventorySite(t)
	h := &directSite{inventorySite: s, signer: platform, p: s.payRuntime.server}
	h.gateway = h.p.gateways["alipay"]
	h.configure(t, true, paymentTariff{})
	return h
}
func (f *directSite) configure(t *testing.T, enabled bool, terms paymentTariff) {
	t.Helper()
	providers := []string{}
	if enabled {
		providers = []string{"alipay"}
	}
	inventoryPost(t, f.admin, "/payments/settings", map[string]any{"enabled": providers, "min_cents": 1, "max_cents": 100000, "direct": true, "terms": map[string]paymentTariff{"alipay": terms}}, 200)
}
func (f *directSite) offerSelf(t *testing.T, stock, reserve int) {
	t.Helper()
	for id, peer := range f.peers {
		_, err := f.exchange(peer, spec.Report{Status: spec.NodeStatus{ID: id, Drivers: []string{"native", "limits-v1", spec.SelfTargetFeature, spec.SharedFeature}}})
		settlementCheck(t, err)
	}
	cur, e := current(f.db)
	settlementCheck(t, e)
	p := commercePlan{Name: "Custom access", Price: 120, Days: 30, Public: true, Stock: stock, Self: &selfProduct{Grant: selfGrant{
		Limit: 2, First: 21000, Last: 21002, Templates: []selfOption{{ID: "tpl", Label: "Approved route"}}, DestinationMode: "custom",
		Protocols: []string{"tcp"}, Auto: true, Manual: true, AddressMode: "public", TargetPorts: "443,8443",
	}, Reserve: reserve}}
	raw := inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "offer", Plan: p, Revision: &cur.Revision}, 200)
	f.plan = accessRead[commercePlan](t, raw).ID
}
func (f *directSite) quote(t *testing.T, c webClient, user, version, coupon string) checkoutRequest {
	t.Helper()
	in := checkoutRequest{Account: user, Kind: "alipay", Plan: f.plan, Version: version, Coupon: coupon, Request: identity.Random()}
	body := inventoryPost(t, c, "/pay/preview", in, 200)
	preview := accessRead[checkoutPreview](t, body)
	if preview.Quote == "" || preview.Price.Minor <= 0 || preview.Term == nil {
		t.Fatal("incomplete quote")
	}
	in.Quote = preview.Quote
	return in
}
func (f *directSite) order(t *testing.T, c webClient, in checkoutRequest) string {
	t.Helper()
	raw := inventoryPost(t, c, "/pay", in, 200)
	id := accessRead[map[string]string](t, raw)["id"]
	if id == "" {
		t.Fatal("missing payment ID")
	}
	return id
}
func (f *directSite) metadata(t *testing.T, id string) paymentDetail {
	t.Helper()
	var d paymentDetail
	settlementCheck(t, persist.Load(f.db, payDetailKey(id), &d))
	return d
}
func (f *directSite) approve(t *testing.T, id, transaction string, cents int64) {
	t.Helper()
	params := url.Values{"app_id": {f.gateway.App}, "seller_id": {f.gateway.Merchant}, "out_trade_no": {id},
		"trade_no": {transaction}, "trade_status": {"TRADE_SUCCESS"}, "total_amount": {fmt.Sprintf("%d.%02d", cents/100, cents%100)}, "notify_type": {"trade_status_sync"}}
	parts := make([]string, 0, len(params))
	for k, v := range params {
		parts = append(parts, k+"="+v[0])
	}
	slices.Sort(parts)
	digest := sha256.Sum256([]byte(strings.Join(parts, "&")))
	signature, e := rsa.SignPKCS1v15(rand.Reader, f.signer, crypto.SHA256, digest[:])
	settlementCheck(t, e)
	params.Set("sign_type", "RSA2")
	params.Set("sign", base64.StdEncoding.EncodeToString(signature))
	res, e := f.admin.http.Post(f.admin.base+"/pay/hook/alipay", "application/x-www-form-urlencoded", strings.NewReader(params.Encode()))
	settlementCheck(t, e)
	defer res.Body.Close()
	result, e := io.ReadAll(res.Body)
	if e != nil || res.StatusCode != 200 || string(result) != "success" {
		t.Fatal("failed signed receipt", res.StatusCode, e)
	}
}
func (f *directSite) finish(t *testing.T) {
	t.Helper()
	for range 10 {
		job, err := active(f.db)
		settlementCheck(t, err)
		if job.Job.ID == "" {
			settlementCheck(t, f.commerceReconcile())
			return
		}
		f.ack(t, job.Job.Nodes[job.Job.Completed])
	}
	t.Fatal("unexpected deployment loop")
}
func (f *directSite) sub(t *testing.T) (string, int64, string) {
	t.Helper()
	var sid, stamp string
	var until int64
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		var e error
		sid, until, stamp, e = readSubscription(tx, f.user, f.plan)
		return e
	}))
	return sid, until, stamp
}

func TestDirectFixedReceiptAndRenewal(t *testing.T) {
	f := newDirectSite(t, true)
	f.offer(t, "active", 1)
	terms := paymentTariff{Fee: true, BPS: 250, Fixed: 7}
	f.configure(t, true, terms)
	raw := inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "issue", Code: commerceCode{Kind: "discount", Amount: 1000, Remaining: 1, Expires: time.Now().Unix() + 3600}}, 200)
	coupon := accessRead[map[string]string](t, raw)["code"]
	in := f.quote(t, f.alice, f.user, "0", coupon)
	different := in
	different.Coupon = ""
	inventoryPost(t, f.alice, "/pay", different, 409)
	inventoryPost(t, f.bob, "/pay", in, 401)
	id := f.order(t, f.alice, in)
	if f.order(t, f.alice, in) != id {
		t.Fatal("payment retried twice")
	}
	d := f.metadata(t, id)
	if d.Price.Cents != 90 || d.Price.Fee != 9 || d.Price.Minor != 99 || d.Delivery != "awaiting" {
		t.Fatalf("wrong price %+v", d.Price)
	}
	f.expectPlan(t, 0, 1, 0)
	f.expect(t, 0, "SELECT count(*) FROM commerce_subscriptions")
	f.expect(t, 0, "SELECT remaining FROM commerce_codes WHERE digest=?", identity.Hash(coupon))
	cur, err := current(f.db)
	settlementCheck(t, err)
	hold := cur.Plan.SelfHolds["direct-"+d.Business.Order]
	if hold.First < 21000 || len(cur.Plan.Listeners) > 0 {
		t.Fatal("incorrect reservation")
	}
	f.configure(t, false, paymentTariff{Fee: true, BPS: 300})
	f.approve(t, id, "first", 99)
	f.approve(t, id, "first", 99)
	f.expect(t, 0, "SELECT count(*) FROM commerce_subscriptions")
	if f.metadata(t, id).Delivery != "deploying" {
		t.Fatal("receipt pretended to be active")
	}
	f.finish(t)
	f.expectPlan(t, 1, 0, 0)
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions")
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE ref LIKE 'order/%' OR ref LIKE 'payment/alipay/%'")
	if f.metadata(t, id).Delivery != "completed" {
		t.Fatal("missing completion")
	}
	sid, until, stamp := f.sub(t)
	cur, err = current(f.db)
	settlementCheck(t, err)
	if len(cur.Plan.Routes) != 1 || cur.Plan.Routes[0].Port != hold.First {
		t.Fatal("lost reserved port")
	}
	f.configure(t, true, paymentTariff{})
	renew := f.quote(t, f.alice, f.user, stamp, "")
	next := f.order(t, f.alice, renew)
	f.approve(t, next, "second", 100)
	f.finish(t)
	service, extended, _ := f.sub(t)
	if sid != service || extended != until+86400 {
		t.Fatal("renewal replaced subscription or duration")
	}
	cur, err = current(f.db)
	if err != nil || cur.Plan.Routes[0].Port != hold.First {
		t.Fatal("renewal changed endpoint")
	}
	settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
		totals, e := commerceReceiptAmounts(tx, 0, time.Now().Unix()+1)
		if e == nil && totals["CNY"] != "1.99" {
			t.Fatal("report counted balance twice", totals)
		}
		return e
	}))
}

func TestDirectSelfGrantAndLastSeat(t *testing.T) {
	f := newDirectSite(t, true)
	f.offerSelf(t, 1, 2)
	a, b := f.quote(t, f.alice, f.user, "0", ""), f.quote(t, f.bob, f.sponsor, "0", "")
	clients := [2]webClient{f.alice, f.bob}
	index := inventoryRace(t, "/pay", clients, [2]any{a, b})
	winner := []checkoutRequest{a, b}[index]
	id := f.order(t, clients[index], winner)
	f.expectPlan(t, 0, 1, 0)
	f.approve(t, id, "paid", 120)
	f.approve(t, id, "paid", 120)
	f.expectPlan(t, 1, 0, 0)
	f.expect(t, 1, "SELECT count(*) FROM commerce_subscriptions")
	cur, err := current(f.db)
	settlementCheck(t, err)
	rec, err := selfLoad(f.db, winner.Account)
	settlementCheck(t, err)
	if len(rec.Sources) != 1 || len(cur.Plan.Listeners) != 0 || len(cur.Catalog.Services) != 0 {
		t.Fatal("issued a fake service")
	}
	for sid, src := range rec.Sources {
		if !strings.HasPrefix(sid, "sg-") || src.ReservedLast-src.ReservedFirst != 1 {
			t.Fatal("missing entitlement")
		}
	}
	if f.metadata(t, id).Delivery != "completed" {
		t.Fatal("unnecessary waiting")
	}
	body, _ := clients[index].call(t, "GET /portal/state", "", 200)
	if bytes.Contains(body, []byte(`"id":"tpl"`)) || !bytes.Contains(body, []byte("Approved route")) {
		t.Fatal("publication leaked internals or lacks aliases")
	}
}
