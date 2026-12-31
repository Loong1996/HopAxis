package nodegrant

import (
	"os"
	"testing"
)

func TestNodeGrantDefaultsAndOverrides(t *testing.T) {
	for _, key := range []string{Support, Stream, Kernels, Updates, Relays, ManagedWG, ForwardxWG, Mimic, Ingress, NFT, IPTables, BBR, BBRPersist} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "0")
			if e := os.Unsetenv(key); e != nil {
				t.Fatal(e)
			}
			if !Enabled(key) {
				t.Fatal("default disabled")
			}
			for _, v := range []string{"0", "", "false", "yes", "TRUE", " 1", "1", "1\n"} {
				t.Setenv(key, v)
				if Enabled(key) != (v == "1") {
					t.Fatalf("%s=%q", key, v)
				}
			}
		})
	}
	for _, key := range []string{"HOPAXIS_ALLOW_POWER_OFF", "HOPAXIS_FXP_V3_PLAINTEXT", "HOPAXIS_ALLOW_OFFICIAL_PACKAGES", "HOPAXIS_UNKNOWN"} {
		t.Setenv(key, "1")
		if Enabled(key) {
			t.Fatal("unrelated grant", key)
		}
	}
}
