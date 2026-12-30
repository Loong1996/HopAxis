package control

import (
	"bytes"
	"database/sql"
	"image"
	"image/png"
	"math"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func TestV24PreciseRate(t *testing.T) {
	r := meteredRate{PriceMilli: 1, Unit: "GB", Multiplier: 1500}
	if cost, ok := r.price(500_000_000_000, 500_000_000_000); !ok || cost != 1 {
		t.Fatal("milli-fen or decimal GB rounded early")
	}
	rate := meteredRate{PriceMilli: 1001, Multiplier: 1000}
	if cost, ok := rate.price(999<<30, 1<<30); !ok || cost != 1001 {
		t.Fatal("GiB charge wrong")
	}
	if _, ok := (meteredRate{PriceMilli: 1_000_000_000, Multiplier: 100000}).price(math.MaxUint64, math.MaxUint64); ok {
		t.Fatal("overflow")
	}
	for _, invalid := range []meteredRate{{PriceMilli: 10, Price: 1, Multiplier: 1000}, {PriceMilli: 1, Unit: "TB", Multiplier: 1}, {PriceMilli: -1, Multiplier: 1000}, {PriceMilli: 1_000_000_001, Multiplier: 1}} {
		if invalid.valid() {
			t.Fatal("ambiguous or invalid price", invalid)
		}
	}
	f := newInventorySite(t)
	g := meteredGrant{ID: identity.Random(), Account: f.user, Name: "精确", Rate: r}
	settle := func(day string, rx, up uint64) {
		for range 2 {
			settlementCheck(t, f.db.Update(func(tx *sql.Tx) error {
				w, e := meteredBalance(tx, f.user)
				if e != nil {
					return e
				}
				return g.settleDirection(tx, map[string]meteredOrder{day: {Day: day, RX: rx, TX: up, Reported: 1}}, w, "max")
			}))
		}
	}
	settle("2026-01-01", 400_000_000_000, 200_000_000_000)
	settle("2026-01-02", 100_000_000_000, 250_000_000_000)
	f.expect(t, 0, "SELECT count(*) FROM commerce_ledger WHERE kind='metered'")
	settle("2026-01-01", 400_000_000_000, 450_000_000_000)
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='metered' AND delta=-1")
	rem, e := meteredCarry(f.db, g.ID)
	settlementCheck(t, e)
	row := map[string]any{}
	settlementCheck(t, showMeteredCarry(f.db, g.ID, r, row))
	if row["carry_numerator"] != rem || row["carry_denominator"] != r.denominator() {
		t.Fatal("hidden metering remainder")
	}
	if rem != r.denominator()/20 {
		t.Fatal("fraction lost", rem)
	}
	settle("2026-01-01", 1, 2)
	settle("2026-01-01", 2_000_000_000_000, 450_000_000_000)
	orders, e := meteredOrders(f.db, g.ID)
	settlementCheck(t, e)
	if !orders["2026-01-01"].Gap || orders["2026-01-01"].Cost != 1 {
		t.Fatal("gap changed settled totals")
	}
	f.expect(t, 1, "SELECT count(*) FROM commerce_ledger WHERE kind='metered'")
}

func setRuleMetering(t *testing.T, f *inventorySite, p selfMeterProduct) selfMeterProduct {
	t.Helper()
	p.Reserve = 0
	p.StockMode = "rules"
	p.Rate = meteredRate{PriceMilli: 125, Multiplier: 1500, Unit: "GB"}
	p.Description = &planDescription{Format: "html", Source: `<h2>本地封面</h2><script>unsafe-tag</script><a href="javascript:alert(1)">说明</a>`}
	cmd := selfCommandAt(t, f, "meter_offer")
	cmd.Metered = &selfMeterRequest{Product: &p}
	p.Cover = []byte("<svg onload=alert(1)>")
	inventoryPost(t, f.admin, "/selfservice", cmd, 422)
	var buf bytes.Buffer
	settlementCheck(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 32, 10))))
	p.Cover = buf.Bytes()
	for range 2 {
		inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	}
	p.Version++
	return p
}

func TestV24MeteredFirstRule(t *testing.T) {
	f, p := selfMeteredFixture(t)
	p = setRuleMetering(t, f, p)
	clients := [2]webClient{f.alice, f.bob}
	users := [2]string{f.user, f.sponsor}
	check := func(used, held int) {
		t.Helper()
		body, _ := f.alice.call(t, "GET /portal/selfservice", "", 200)
		var v = accessRead[struct {
			Metered []struct {
				Used, Held int
				Product    selfMeterProduct
			}
		}](t, body)
		if len(v.Metered) != 1 || v.Metered[0].Held != held || v.Metered[0].Used != used {
			t.Fatalf("stock %+v", v.Metered)
		}
		if bytes.Contains(body, []byte("unsafe-tag")) || bytes.Contains(body, []byte("javascript:")) || !bytes.Contains(body, []byte("本地封面")) || len(v.Metered[0].Product.Cover) == 0 {
			t.Fatal("unsafe or missing description")
		}
	}
	create := func(i int) selfCommand {
		uid := users[i]
		c, e := current(f.db)
		settlementCheck(t, e)
		rec, e := selfLoad(f.db, uid)
		settlementCheck(t, e)
		var source string
		for _, src := range rec.Sources {
			if src.Plan == p.ID {
				source = src.handle(uid)
			}
		}
		return selfCommand{Action: "create", Account: uid, Revision: c.Revision, Version: rec.Version, Key: identity.Random(), Name: "按量规则", Source: source, Template: selfHandle(uid, "t", "tpl"), Protocol: "tcp", Auto: true, DestinationMode: "custom", TargetHost: "45.244.171.3", TargetPort: 443}
	}
	for i, uid := range users {
		claim := selfClaimRequest(t, f, p, uid)
		inventoryPost(t, clients[i], "/portal/selfservice", claim, 200)
		inventoryPost(t, clients[i], "/portal/selfservice", claim, 200)
	}
	check(0, 0)
	a, b := create(0), create(1)
	a.Preview = true
	inventoryPost(t, clients[0], "/portal/selfservice", a, 200)
	a.Preview = false
	winner := inventoryRace(t, "/portal/selfservice", clients, [2]any{a, b})
	check(0, 1)
	productAck(t, f)
	check(1, 0)
	inventoryPost(t, clients[1-winner], "/portal/selfservice", create(1-winner), 409)
	inventoryPost(t, clients[winner], "/portal/selfservice", create(winner), 200)
	productAck(t, f)
	check(1, 0)
	// Both existing metered rules must stop and resume as one seat.
	for _, closed := range []bool{true, false} {
		req := storeAt(t, f)
		req.Store.MeteredClosed = closed
		inventoryPost(t, f.admin, "/commerce/store", req, 200)
		settlementCheck(t, f.selfMeterScan(time.Now(), true))
		productAck(t, f)
		cur, _ := selfCurrent(t, f)
		if len(cur.Catalog.Services) != 2 {
			t.Fatal("rules missing")
		}
		for _, svc := range cur.Catalog.Services {
			if svc.Disabled != closed {
				t.Fatal("metered toggle did not reach existing services")
			}
		}
	}
	for i := range 2 {
		c, _ := selfCurrent(t, f)
		req := create(winner)
		cmd := selfCommand{Action: "delete", ID: c.Catalog.Services[0].ID, Revision: req.Revision, Version: req.Version, Account: req.Account, Key: identity.Random()}
		inventoryPost(t, clients[winner], "/portal/selfservice", cmd, 200)
		productAck(t, f)
		check(1-i, 0)
	}
	inventoryPost(t, clients[1-winner], "/portal/selfservice", create(1-winner), 200)
	productAck(t, f)
	check(1, 0)
}

func TestV24StandaloneSwitch(t *testing.T) {
	f := newMeteredStockSite(t)
	cmd := grantStock(f.stock(t, 0, 0, 0, -1), f.user, "line-a")
	cmd.Rate = meteredRate{PriceMilli: 500, Multiplier: 1000, Unit: "GB"}
	f.openLine(t, cmd)
	for _, closed := range []bool{true, false} {
		req := storeAt(t, f)
		req.Store.MeteredClosed = closed
		inventoryPost(t, f.admin, "/commerce/store", req, 200)
		if closed {
			inventoryPost(t, f.admin, "/metered", grantStock(f.stock(t, 1, 0, 1, -1), f.sponsor, "line-b"), 409)
		}
		settlementCheck(t, f.meteredReconcile())
		finishMeteredChange(t, f.settlementSite)
		g, e := meteredLoad(f.db)
		settlementCheck(t, e)
		if g[0].Paused != closed || g[0].Rate != cmd.Rate {
			t.Fatal("standalone toggle lost state")
		}
	}
}
