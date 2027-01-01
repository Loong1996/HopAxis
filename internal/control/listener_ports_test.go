package control

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

func TestListenerMappingTransaction(t *testing.T) {
	s, _, admin, host := updateFixture(t)
	dir := s.options.UpdateBridge
	ports := updatecenter.PortState{Generation: host.Generation, Panel: 9800}
	if e := os.WriteFile(filepath.Join(dir, "ports.json"), []byte(requestJSON(t, ports)), 0600); e != nil {
		t.Fatal(e)
	}
	stop, e := s.StartNodeListeners()
	if e != nil {
		t.Fatal(e)
	}
	defer func() { stop() }()
	socket, e := net.Listen("tcp4", "0.0.0.0:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := socket.Addr().String()
	port := uint16(socket.Addr().(*net.TCPAddr).Port)
	socket.Close()
	cmd := map[string]any{"password": "testing-credential-2026", "confirm": true, "version": 0, "tcp": nodeBinding{Enabled: true, Address: addr, Allow: []string{"127.0.0.1"}}, "ports": updatecenter.PortPlan{TCP: port}}
	post := func(want int) { t.Helper(); admin.call(t, "POST /security/listeners", requestJSON(t, cmd), want) }
	post(409)
	cmd["rebuild"] = true
	cmd["ports"] = updatecenter.PortPlan{TCP: 22}
	post(422)
	cmd["ports"] = updatecenter.PortPlan{TCP: port}
	post(200)
	if !s.listenerView().Docker.Busy || s.nodeTCPPort() != 0 {
		t.Fatal("applied before recreation")
	}
	if _, err := os.Stat(s.listenerFile()); !os.IsNotExist(err) {
		t.Fatal("old configuration replaced before readiness")
	}
	raw, e := os.ReadFile(filepath.Join(dir, "request.json"))
	if e != nil || json.Unmarshal(raw, &host.Task) != nil || host.Task.TCP != port || host.Task.Action != updatecenter.PublishPorts {
		t.Fatal("unexpected request")
	}
	host.Phase = updatecenter.Switch
	setTestHost(t, s, host, time.Now())
	if ready, _ := s.listenerProof(host); ready {
		t.Fatal("old process acknowledged switch")
	}
	stop()
	stop, e = s.StartNodeListeners()
	if e != nil {
		t.Fatal(e)
	}
	if ok, e := s.listenerProof(host); !ok || e != nil || s.nodeTCPPort() != port {
		t.Fatal("candidate probe", e)
	}
	stop()
	host.Phase = updatecenter.Recover
	setTestHost(t, s, host, time.Now())
	stop, e = s.StartNodeListeners()
	if e != nil {
		t.Fatal(e)
	}
	if ok, e := s.listenerProof(host); !ok || e != nil || s.nodeTCPPort() != 0 {
		t.Fatal("original listener not restored", e)
	}
	host.History = []updatecenter.Record{{ID: host.Task.ID, Action: host.Task.Action, Status: "reverted"}}
	host.Phase = updatecenter.Idle
	host.Task = nil
	if e = s.reconcileListeners(host); e != nil {
		t.Fatal(e)
	}
	if _, e = os.Stat(s.stageFile()); !os.IsNotExist(e) {
		t.Fatal("abandoned candidate retained")
	}
}
