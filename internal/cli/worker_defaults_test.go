//go:build !hopaxis_lite

package cli

import (
	"flag"
	"os"
	"runtime"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
)

func TestNodeDefaultUpdateSelection(t *testing.T) {
	for _, tc := range []struct {
		name, version, env, bridge string
		program, host, reject      bool
	}{
		{"release", "v2.5.0", "unset", "", runtime.GOOS == "linux", false, false},
		{"local", "dev", "unset", "", false, false, false},
		{"managed", "v2.5.0", "unset", "/run/hopaxis-update", false, true, false},
		{"optout", "v2.5.0", "0", "/run/hopaxis-update", false, false, false},
		{"invalid", "v2.5.0", "", "", false, false, false},
		{"contradictory", "v2.5.0", "1", "/run/hopaxis-update", false, false, true},
		{"relative", "v2.5.0", "unset", "relative", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(nodegrant.Updates, tc.env)
			if tc.env == "unset" {
				if err := os.Unsetenv(nodegrant.Updates); err != nil {
					t.Fatal(err)
				}
			}
			o := node.Options{Version: tc.version, Updates: nodegrant.Enabled(nodegrant.Updates), UpdateBridge: tc.bridge}
			err := nodeUpdates(flag.NewFlagSet("node", flag.ContinueOnError), &o)
			if (err != nil) != tc.reject || err == nil && (o.Updates != tc.program || (o.UpdateBridge != "") != tc.host) {
				t.Fatal(err, o.Updates, o.UpdateBridge)
			}
		})
	}
}
