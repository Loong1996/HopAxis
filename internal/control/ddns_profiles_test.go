package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/dnsupdate"
)

func TestDNSProfileAdminAndStandalone(t *testing.T) {
	t.Setenv("HOPAXIS_DNS_FILE", "")
	s, c := fixture(t)
	submit(t, s, c, 1)
	guest := testConsole(t, s)
	admin := guest.login(t)
	v := dnsProfileInput{Name: "线路1", Confirm: true, Credential: dnsupdate.Credential{Provider: "dnspod", Key: "mock-id", Secret: "never-show"}}
	invoke := func(client webClient, cmd any, endpoint string, expect int) {
		data, e := json.Marshal(cmd)
		if e != nil {
			t.Fatal(e)
		}
		out, _ := client.call(t, endpoint, string(data), expect)
		if strings.Contains(string(out), "never-show") {
			t.Fatal("credential echoed")
		}
	}
	invoke(guest, v, "POST /dns/profiles", 401)
	invoke(admin, v, "POST /dns/profiles", 200)
	invoke(admin, v, "POST /dns/profiles", 409)
	v.Version++
	v.Credential = dnsupdate.Credential{Provider: "webhook", Secret: "https://unapproved.invalid"}
	invoke(admin, v, "POST /dns/profiles", 422)
	m, vault, e := s.dnsProfiles(s.db)
	if e != nil || len(m) != 1 || m["panel/线路1"].Secret != "never-show" || strings.Contains(vault.Secrets["panel/线路1"], "never-show") {
		t.Fatal("sealed record", e)
	}
	task := dnsupdate.Rule{Profile: "panel/线路1", Name: "demo", Zone: "example.org", Family: "A+AAAA", Nodes: []string{"a", "ix"}, MaxAnswers: 3, TTL: 600, Line: "默认", LineID: "0", AddressOnly: true}
	invoke(admin, task, "POST /dns", 200)
	data, _ := admin.call(t, "GET /dns", "", 200)
	var result struct{ Rules []dnsState }
	if json.Unmarshal(data, &result) != nil || len(result.Rules) != 1 || !result.Rules[0].Rule.AddressOnly || strings.Contains(string(data), "mock-id") || strings.Contains(string(data), "never-show") {
		t.Fatal("unusable profile")
	}
	v.Delete = true
	invoke(admin, v, "POST /dns/profiles", 409)
	admin.call(t, "DELETE /dns/"+result.Rules[0].Rule.ID, "", 200)
	invoke(admin, v, "POST /dns/profiles", 200)
}
