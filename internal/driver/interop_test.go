package driver

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Verify that a real, unmodified GOST client can speak to a HopAxis exit.
// Process arguments carry a filename only, never a password or private key.
func TestGOSTInteroperability(t *testing.T) {
	bin := os.Getenv("HOPAXIS_TEST_BIN")
	if bin == "" {
		t.Skip("requires verified GOST binary")
	}
	entry, exit := tunnelPair(t, "both")
	node := manager(t, Options{})
	apply(t, node, exit)
	dir := t.TempDir()
	certFile := filepath.Join(dir, "relay-ca.pem")
	if err := os.WriteFile(certFile, []byte(entry.Tunnel.CA), 0600); err != nil {
		t.Fatal(err)
	}
	type object = map[string]any
	services := []object{}
	for _, p := range []string{"tcp", "udp"} {
		services = append(services, object{
			"name": p, "addr": endpoint(entry),
			"handler":   object{"type": p, "chain": "remote"},
			"listener":  object{"type": p},
			"forwarder": object{"nodes": []object{{"name": "echo", "addr": entry.Target}}},
		})
	}
	peer := object{
		"name": "gost-exit", "addr": endpoint(exit),
		"connector": object{
			"type": "relay", "metadata": object{"nodelay": true},
			"auth": object{"username": entry.Tunnel.Username, "password": entry.Tunnel.Password},
		},
		"dialer": object{
			"type": "tls",
			"tls":  object{"secure": true, "caFile": certFile, "serverName": entry.Tunnel.ServerName},
		},
	}
	data, err := json.Marshal(object{
		"services": services,
		"chains":   []object{{"name": "remote", "hops": []object{{"name": "fixed", "nodes": []object{peer}}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "interop.json")
	if err := os.WriteFile(cfg, data, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), filepath.Join(bin, "gost"), "-C", cfg)
	sandbox(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	waitFor(t, func() bool { return ownsSockets(cmd.Process.Pid, entry.Port, true, true) }, 5*time.Second)
	ping(t, endpoint(entry), 1024)
	waitFor(t, func() bool {
		stats := node.Stats()
		return len(stats) == 1 && stats[0].RX > 2048 && stats[0].TX > 2048
	}, time.Second)
}
