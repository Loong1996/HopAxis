package node

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestCapabilityNegotiationRollsBack(t *testing.T) {
	n := meterNode(t, t.TempDir())
	var all []string
	for i := range 75 {
		all = append(all, fmt.Sprintf("addon-%d", i))
	}
	all = append(all, spec.StageFeature, spec.AccessFeature, spec.AccountPolicyFeature, spec.GOSTWireGuardFeature, "updates-v1", spec.CommunicationFeature, "native")
	saved := slices.Clone(all)
	var attempts atomic.Int64
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/node/pulse" {
			http.Error(w, "old controller", 400)
			return
		}
		var req spec.Report
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("decode")
			return
		}
		drivers := req.Status.Drivers
		switch attempts.Add(1) {
		case 1, 3:
			if len(drivers) != 64 {
				t.Error("legacy length", len(drivers))
			}
			for _, feature := range []string{spec.AccessFeature, spec.AccountPolicyFeature, spec.GOSTWireGuardFeature, "updates-v1", spec.CommunicationFeature, "native"} {
				if !slices.Contains(drivers, feature) {
					t.Error("omitted required feature", feature)
				}
			}
		case 2:
			if !slices.Equal(drivers, all) {
				t.Error("new peer has incomplete inventory")
			}
		default:
			t.Error("unexpected retry")
		}
		_ = json.NewEncoder(w).Encode(spec.Reply{Features: []string{spec.ExtendedCapabilities}})
	}))
	defer server.Close()
	n.client = server.Client()
	n.o.Controller = server.URL
	report := spec.Report{Status: spec.NodeStatus{ID: "a", Drivers: all}}
	for i := range 3 {
		if i == 2 {
			adaptive(t, n, time.Now())
			n.features = append(n.features, spec.ExtendedCapabilities)
		}
		var reply spec.Reply
		if e := n.sendReport(context.Background(), report, &reply); e != nil {
			t.Fatal(e)
		}
		n.features = reply.Features
	}
	if attempts.Load() != 3 || !slices.Equal(saved, all) {
		t.Fatal("lost negotiation or modified inventory")
	}
}
