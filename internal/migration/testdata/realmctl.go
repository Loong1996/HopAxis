// Invoked by TestMigrationAgainstRealmctl from a scratch module. No service
// is started. Both the state document and expected per-port ACLs are produced
// by the last released realmctl model, policy and firewall code.
package main

import (
	"encoding/json"
	"os"

	"realmctl/internal/firewall"
	"realmctl/internal/model"
	"realmctl/internal/ops"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func main() {
	st := model.NewState()
	st.Settings.Token = "private-token"
	st.Settings.PanelKey = "private-key"
	st.Settings.EntryHost = "entry.example.net"
	st.Settings.Metering = true
	st.Traffic = &model.TrafficPolicy{Backend: "auto", Interfaces: []string{"eth0"}}
	st.LocalName = "广州入口"
	st.History = []model.VersionRecord{{Summary: "private-history"}}
	st.Events = []model.Event{{Msg: "private-event"}}
	yes, no := true, false
	must(ops.AddAllow(&st, ops.AllowIn{Kind: "cidr", Value: "198.51.100.0/26", Remark: "private-allow"}))
	scoped := must(ops.AddAllow(&st, ops.AllowIn{Kind: "ip", Value: "203.0.113.9", Scoped: &yes}))
	disabled := must(ops.AddAllow(&st, ops.AllowIn{Kind: "ip", Value: "203.0.113.66", Enabled: &no}))
	r := ops.RuleIn{Name: "香港", ListenAddr: "0.0.0.0", ListenPort: 12001, RemoteHost: "hk.example.org", RemotePort: 443, Remark: "private-note"}
	must(ops.AddRule(&st, r))
	r.ListenPort = 12002
	r.Enabled = &no
	must(ops.AddRule(&st, r))
	r.Enabled = &yes
	r.Policy = "selected"
	r.SourceIDs = []string{disabled.ID, scoped.ID}
	r.ListenPort = 12003
	r.RemoteHost = "2001:db8::10"
	r.TCP = &no
	must(ops.AddRule(&st, r))

	plan := firewall.Build(st)
	want := map[int][]string{}
	for _, r := range st.Rules {
		if r.Enabled {
			want[r.ListenPort] = plan.SourcesFor(r.ListenPort).V4
		}
	}
	if err := json.NewEncoder(os.Stdout).Encode(struct {
		State model.State
		Allow map[int][]string
	}{st, want}); err != nil {
		panic(err)
	}
}
