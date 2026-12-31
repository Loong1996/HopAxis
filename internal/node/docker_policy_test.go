package node

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

func TestDockerDeliveryRestrictions(t *testing.T) {
	const generation = "fixture_generation"
	for _, tc := range []struct {
		name, source, mirror, dir, protocol string
		restricted, deny, wire              bool
	}{
		{"legacy panel restriction", "github", "", "", "", true, true, false},
		{"legacy offline restriction", "offline", "", "", "", true, false, false},
		{"legacy permitted origin", "github", "", "", "", false, false, false},
		{"legacy local mirror restriction", "github", "1", "", "", false, true, false},
		{"legacy strict host", "mirrors-only", "1", "", "", false, false, false},
		{"legacy different generation", "github", "", "", "stale_generation", true, true, false},
		{"current panel restriction", "github", "", "", generation, true, false, true},
		{"current no implicit mirrors", "mirrors", "1", "", generation, false, false, true},
		{"invalid local mode", "github", "bad", "", generation, false, true, false},
		{"offline needs host directory", "github", "", "/data/offline", generation, false, true, false},
		{"offline needs offline host", "mirrors-only", "", "/data/offline", generation, false, true, false},
		{"offline both", "offline", "", "/data/offline", generation, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOPAXIS_MIRROR_ONLY", tc.mirror)
			n := &Node{}
			n.o.Version, n.o.PackageDir, n.o.UpdateBridge = "v2.8.0", tc.dir, t.TempDir()
			task := spec.Maintenance{ID: "docker_fixture", Action: "upgrade", Version: "v2.9.0", NoOrigin: tc.restricted}
			state := updatecenter.Status{Role: updatecenter.Node, Mode: updatecenter.Docker, Source: tc.source, Version: n.o.Version, Phase: updatecenter.Idle, Generation: generation, Updated: time.Now()}
			write := func(name string, x any) {
				b, err := json.Marshal(x)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(filepath.Join(n.o.UpdateBridge, name), b, 0600); err != nil {
					t.Fatal(err)
				}
			}
			write("status.json", state)
			if tc.protocol != "" {
				write("package-protocol.json", tc.protocol)
			}
			var progress spec.Report
			n.downloadReport(&progress)
			if !slices.Contains(progress.Status.Drivers, spec.DeliveryFeature) {
				t.Fatal("cannot receive panel policy")
			}
			legacy := slices.Contains(progress.Status.Drivers, "delivery-host-legacy")
			if legacy != (tc.protocol != generation && tc.source != "offline" && tc.source != "mirrors-only") {
				t.Errorf("legacy host hint: %v", progress.Status.Drivers)
			}
			var result spec.MaintenanceReceipt
			done := n.dockerUpdate(&task, &result)
			req, err := os.ReadFile(filepath.Join(n.o.UpdateBridge, "request.json"))
			if tc.deny {
				if !done || result.Error == "" || !os.IsNotExist(err) {
					t.Fatalf("expected refusal before staging: done=%t, error=%q, request=%q", done, result.Error, req)
				}
				return
			}
			if done || result.Error != "" || err != nil || !strings.Contains(string(req), task.ID) {
				t.Fatalf("legitimate request refused: %t %q %v", done, result.Error, err)
			}
			if strings.Contains(string(req), `"no_origin":true`) != tc.wire {
				t.Errorf("delivery restriction missing or unexpected: %s", req)
			}
		})
	}
}
