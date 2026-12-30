package control

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSelfFamilyEligibility(t *testing.T) {
	direct := spec.Template{Driver: "native", Paths: []spec.Path{{Entry: "a"}}}
	for _, driver := range []string{"native", "gost", "socat", "realm", "nginx", "external", "iptables", "nftables", "fxp-v3"} {
		tpl := direct
		tpl.Driver = driver
		if selfFamilyAvailable(tpl) != slices.Contains([]string{"native", "gost", "socat", "realm", "nginx"}, driver) {
			t.Fatal(driver)
		}
	}
	for _, mutate := range []func(*spec.Template){
		func(t *spec.Template) { t.Policy = &spec.ExitPolicy{} },
		func(t *spec.Template) { t.StreamProfile = "stream" },
		func(t *spec.Template) { t.WireGuard = "private" },
		func(t *spec.Template) { t.Paths = []spec.Path{{Entry: "a", Hops: []string{"b"}}} },
		func(t *spec.Template) { t.Paths = []spec.Path{{Entry: "a", Mapping: "vendor"}} },
	} {
		tpl := direct
		mutate(&tpl)
		if selfFamilyAvailable(tpl) {
			t.Fatal("ineligible line offered family overrides")
		}
	}
}

func TestSelfFamilyPreviewAndCompatibility(t *testing.T) {
	f, _ := productSite(t)
	cur, _ := selfCurrent(t, f)
	direct := spec.Template{ID: "direct", Name: "直连", Protocol: "tcp", Driver: "native", Allow: []string{"10.1.0.1"}, Paths: []spec.Path{{Entry: "a"}}}
	locked := direct
	locked.ID, locked.Name = "locked", "固定族"
	locked.ListenFamily = "ipv4"
	cur.Catalog.Templates = append(cur.Catalog.Templates, direct, locked)
	submit(t, f.Server, cur.Catalog, cur.Revision)
	announce := func() {
		_, err := f.exchange(f.peers["a"], spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: []string{"native", spec.SelfTargetFeature, spec.AddressFamilyFeature}}})
		settlementCheck(t, err)
	}
	announce()
	g := testCustomerGrant()
	g.AddressMode, g.Addresses = "public", nil
	g.Templates = append(g.Templates, selfOption{direct.ID, "本地入口"}, selfOption{locked.ID, "锁定监听"})
	grant := selfCommandAt(t, f, "grant")
	grant.Grant = &g
	inventoryPost(t, f.admin, "/selfservice", grant, 200)
	raw, _ := f.alice.call(t, "GET /portal/selfservice", "", 200)
	var state struct {
		Sources []struct {
			Templates []struct {
				Supported bool   `json:"family_supported"`
				Listen    string `json:"listen_family"`
			}
		}
	}
	settlementCheck(t, json.Unmarshal(raw, &state))
	options := state.Sources[0].Templates
	if len(options) != 3 || options[0].Supported || !options[1].Supported || options[2].Listen != "ipv4" {
		t.Fatal("wrong template capabilities", options)
	}
	send := func(q selfCommand, code int) map[string]any {
		t.Helper()
		var out map[string]any
		settlementCheck(t, json.Unmarshal(inventoryPost(t, f.alice, "/portal/selfservice", q, code), &out))
		return out
	}
	ipv4, ipv6, automatic, invalid := "ipv4", "ipv6", "", "IPv7"
	cmd := selfChoice(t, f, "create", "", manualSelfSource)
	cmd.ListenFamily = &ipv4
	cmd.Preview = true
	send(cmd, 403) // relay
	cmd.Template = selfHandle(f.user, "t", "locked")
	cmd.ListenFamily = &ipv6
	send(cmd, 403)
	cmd.ListenFamily = nil
	cmd.TargetFamily = &invalid
	send(cmd, 422)
	cmd.TargetFamily = &ipv4
	preview := send(cmd, 200)
	if preview["listen_family"] != "ipv4" || preview["target_family"] != "ipv4" {
		t.Fatal("template lock missing in preview", preview)
	}
	cmd.Template = selfHandle(f.user, "t", "direct")
	cmd.ListenFamily, cmd.TargetFamily = &ipv4, &ipv6
	send(cmd, 409) // IPv4 literal conflicts with IPv6-only target.
	cmd.TargetHost = "2606:4700:4700::1111"
	preview = send(cmd, 200)
	if preview["listen_family"] != "ipv4" || preview["target_family"] != "ipv6" {
		t.Fatal("families were coupled", preview)
	}
	cmd.Ticket, cmd.Preview = preview["ticket"].(string), false
	altered := cmd
	altered.TargetFamily = &automatic
	send(altered, 409)
	out := send(cmd, 200)
	productAck(t, f)
	replay := send(cmd, 200)
	if out["listen_family"] != "ipv4" || replay["target_family"] != "ipv6" || replay["id"] != out["id"] {
		t.Fatal("missing family receipt", out, replay)
	}
	id := out["id"].(string)
	cur, _ = selfCurrent(t, f)
	if len(cur.Plan.Listeners) != 1 || cur.Plan.Listeners[0].ListenFamily != "ipv4" || cur.Plan.Listeners[0].TargetFamily != "ipv6" {
		t.Fatal("listener lost address families")
	}
	announce()
	edit := selfChoice(t, f, "update", id, manualSelfSource)
	edit.Template = cmd.Template
	edit.TargetHost = cmd.TargetHost
	edit.TargetPort = 8443
	send(edit, 200)
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	if cur.Catalog.Services[0].ListenFamily != "ipv4" || cur.Catalog.Services[0].TargetFamily != "ipv6" {
		t.Fatal("legacy edit cleared settings")
	}
	announce()
	clear := selfChoice(t, f, "update", id, manualSelfSource)
	clear.Template = cmd.Template
	clear.TargetHost = cmd.TargetHost
	clear.TargetFamily = &automatic
	send(clear, 200)
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	if cur.Catalog.Services[0].ListenFamily != "ipv4" || cur.Catalog.Services[0].TargetFamily != "" {
		t.Fatal("independent clearing failed")
	}
	announce()
	relay := selfChoice(t, f, "update", id, manualSelfSource)
	result := send(relay, 200)
	productAck(t, f)
	cur, _ = selfCurrent(t, f)
	if result["listen_family"] != "" || cur.Catalog.Services[0].ListenFamily != "" || cur.Catalog.Services[0].TargetFamily != "" {
		t.Fatal("direct filters persisted across switch", result)
	}
}
