package node

import (
	"crypto/tls"
	"net/http"
	"slices"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The one-paste bootstrap stores a transport preference. Only a local
// operator override may lock it across upgrades.
func TestChannelUpgradePreference(t *testing.T) {
	for _, tc := range []struct {
		name, saved, flag, proxy string
		want                     bool
	}{
		{"direct", "direct", "", "", true},
		{"wss", "wss", "", "", true},
		{"system-without-proxy", "auto", "", "system", true},
		{"saved-and-system", "direct", "", "system", true},
		{"active-proxy", "auto", "", "http://127.0.0.1:33001", false},
		{"pinned-direct", "auto", "direct", "direct", false},
		{"pinned-wss", "auto", "wss", "direct", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := persist.Open(t.TempDir(), "node", "")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := persist.Save(db, channelKey, map[string]string{"Mode": tc.saved}); err != nil {
				t.Fatal(err)
			}
			n := &Node{db: db, proxy: tc.proxy, o: Options{ID: "a", Controller: "https://127.0.0.1:9800", ManagementMode: tc.flag},
				auth: enrollment{Pin: identity.Hash("test"), Pair: identity.Pair{Cert: "enrolled"}}}
			if err := n.loadChannel(); err != nil {
				t.Fatal(err)
			}
			if n.remoteChannelAllowed() != tc.want {
				t.Fatalf("available=%t, want %t", n.remoteChannelAllowed(), tc.want)
			}
			client := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13}}
			err = n.configureTransport(client, n.o.Controller, "tcp://127.0.0.1:9801", n.proxy, n.channel, false)
			if (err == nil) != tc.want {
				t.Fatalf("candidate client: %v", err)
			}
			if tc.flag == "" && n.channel.Mode != tc.saved {
				t.Fatal("original preference was changed")
			}
			if tc.want {
				var r spec.Report
				n.managementRelayReport(&r)
				if !slices.Contains(r.Status.Drivers, spec.ManagementRelayTCPFeature) {
					t.Fatal("upgraded node no TCP relay support")
				}
			}
			n.managementRelay.client.Paths = []spec.ManagementEndpoint{{ID: "relay", Endpoint: "https://127.0.0.1:9803"}}
			if n.remoteChannelAllowed() {
				t.Fatal("active relay silently replaced")
			}
			n.managementRelay.client.Paths = nil
			n.secureLocked = true
			if n.remoteChannelAllowed() {
				t.Fatal("host endpoint silently replaced")
			}
		})
	}
}
