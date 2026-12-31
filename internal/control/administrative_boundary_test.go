package control

import (
	"encoding/json"
	"testing"
)

func TestCommunicationAdministrativeBoundaries(t *testing.T) {
	s, _ := fixture(t)
	guest := testConsole(t, s)
	admin := guest.login(t)
	admin.call(t, "POST /staff", `{"username":"alice","password":"alice-login-test","role":"observer","mfa":false}`, 200)
	viewer := loginStaff(t, guest, staffCredentials)
	restricted := []webClient{viewer}
	for _, scope := range []string{"read", "write"} {
		b, _ := admin.call(t, "POST /keys", `{"name":"private-views","scope":"`+scope+`"}`, 200)
		var result struct{ Token string }
		if json.Unmarshal(b, &result) != nil || result.Token == "" {
			t.Fatal("API key setup")
		}
		api := guest
		api.token = result.Token
		restricted = append(restricted, api)
	}
	for _, endpoint := range []string{
		"GET /management-traffic", "POST /management-traffic", "POST /management-traffic/offline",
		"GET /plugins/market", "POST /plugins/permissions", "POST /plugins/permissions/change",
		"POST /plugins/operations/read", "POST /plugins/operations/preview", "POST /plugins/operations/apply",
		"POST /plugins/widgets/status", "POST /plugins/widgets/save",
		"POST /plugins/ingress/status", "POST /plugins/ingress/preview", "POST /plugins/ingress/apply",
		"GET /sources?summary=1", "POST /sources/geography", "POST /sources/geography/index",
	} {
		guest.call(t, endpoint, "", 401)
		for _, client := range restricted {
			client.call(t, endpoint, "", 403)
		}
	}
}
