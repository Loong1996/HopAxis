package control

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestSelfServiceDomainPolicy(t *testing.T) {
	f, _ := productSite(t)
	g := testCustomerGrant()
	g.Domains = []string{"customer.test"}
	cmd := selfCommandAt(t, f, "grant")
	cmd.Grant = &g
	inventoryPost(t, f.admin, "/selfservice", cmd, 200)
	cmd = selfCommandAt(t, f, "create")
	cmd.Name = "客户服务器"
	cmd.Template = selfHandle(f.user, "t", "tpl")
	cmd.TargetHost = "first.customer.test"
	cmd.TargetPort = 443
	cmd.Port = 21000
	cmd.DestinationMode = "custom"
	data := inventoryPost(t, f.alice, "/portal/selfservice", cmd, 200)
	var out struct{ ID string }
	settlementCheck(t, json.Unmarshal(data, &out))
	productAck(t, f)
	preview := targetEdit(t, f.admin, true, "45.244.172.4:443", "45.244.171.3:8443")
	if len(preview.Services) != 0 {
		t.Fatal("unrelated addresses matched")
	}
	targetConfirm(t, f.admin, preview)
	preview = targetEdit(t, f.admin, true, "45.244.171.3:443")
	targetCheckStep(t, preview, out.ID, "stop", "")
	if len(preview.Services[0].Hits) != 1 || preview.Services[0].Hits[0].Kind != "resolution" {
		t.Fatal(preview.Services[0].Hits)
	}
	targetConfirm(t, f.admin, preview)
	productAck(t, f)
	cmd = selfCommandAt(t, f, "start")
	cmd.ID = out.ID
	inventoryPost(t, f.alice, "/portal/selfservice", cmd, 409)
	preview = targetEdit(t, f.admin, true)
	targetCheckStep(t, preview, out.ID, "restore", "")
	targetConfirm(t, f.admin, preview)
	productAck(t, f)
	cur, _ := selfCurrent(t, f)
	if !slices.ContainsFunc(cur.Catalog.Services, func(v spec.Service) bool { return v.ID == out.ID && !v.Disabled }) {
		t.Fatal("automatic recovery missing")
	}
	no := false
	state := targetCheck(t, f.admin, "")
	payload, _ := json.Marshal(targetCommand{Action: "set", Revision: &state.Revision, Version: &state.Version, Automatic: &no, Targets: []string{"45.244.171.3:443"}})
	targetConfirm(t, f.admin, targetCheck(t, f.admin, string(payload)))
	for _, action := range []string{"stop", "start"} {
		cmd = selfCommandAt(t, f, action)
		cmd.ID = out.ID
		inventoryPost(t, f.alice, "/portal/selfservice", cmd, 200)
		productAck(t, f)
	}
	cur, _ = selfCurrent(t, f)
	for _, v := range cur.Catalog.Services {
		if v.ID == out.ID && (v.Disabled || v.Self.Policy.CheckAddress("45.244.171.3:443") == nil) {
			t.Fatal("stale DNS policy after restart")
		}
	}
	if report := targetCheck(t, f.admin, ""); len(report.Services) != 0 {
		t.Fatal("protected egress remains marked as conflict")
	}
}
