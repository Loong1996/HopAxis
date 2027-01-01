package updatecenter

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPanelPortRequest(t *testing.T) {
	dir := t.TempDir()
	const version = "v2.14.0"
	s := Status{Mode: Docker, Role: Controller, Phase: Idle, Version: version, Generation: "generation001", Updated: time.Now()}
	put := func(name string, data any) {
		t.Helper()
		if e := writeJSON(dir, name, data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	put(stateFile, s)
	send := func(p PortPlan) error { return SubmitPorts(dir, version, "request001", s.Generation, p) }
	good := PortPlan{TCP: 9801, HTTP: 9802}
	if send(good) == nil {
		t.Fatal("old host accepted change")
	}
	put(portFile, PortState{Generation: "previous01", Panel: 9800})
	if send(good) == nil {
		t.Fatal("stale capability")
	}
	put(portFile, PortState{Generation: s.Generation, Panel: 19000})
	for _, bad := range []PortPlan{{}, {TCP: 22}, {HTTP: 9810}, {TCP: 19000}, {TCP: 9800}, {TCP: 3001, HTTP: 3001}} {
		if send(bad) == nil {
			t.Fatal("accepted", bad)
		}
	}
	if e := send(good); e != nil {
		t.Fatal(e)
	}
	var req Request
	if e := readJSON(dir, requestFile, &req); e != nil || req.PortPlan != good || req.validate(s, time.Now()) != nil {
		t.Fatal(e, req)
	}
	if send(PortPlan{TCP: 9803}) == nil {
		t.Fatal("overwrote queued request")
	}
	req.Action = "upgrade"
	req.Target = "v2.15.0"
	if req.validate(s, time.Now()) == nil {
		t.Fatal("port changes hidden in upgrade")
	}
	req.PortPlan = PortPlan{}
	req.SyncHost = true
	if req.validate(s, time.Now()) != nil {
		t.Fatal("valid sync rejected")
	}
	for _, role := range []string{Node, Controller} {
		req.Role = role
		s.Role = role
		if role == Controller {
			s.Mode = Native
		}
		if req.validate(s, time.Now()) == nil {
			t.Fatal("wrong supervisor role")
		}
	}
}

func TestPanelPortOwnership(t *testing.T) {
	root := t.TempDir()
	marker := strings.Repeat("a", 32)
	base := "    ports: [\"127.0.0.1:18990:9800\"]\n    labels:\n      io.hopaxis.install: \"" + marker + "\"\n"
	yaml := filepath.Join(root, "compose.yaml")
	d := composePlatform{DockerConfig: DockerConfig{Role: Controller, Service: Controller, Project: "hopaxis-panel", StateDir: filepath.Join(root, "private"), Files: []string{yaml, filepath.Join(root, "bridge.json")}}}
	write := func(path, data string) {
		t.Helper()
		if e := os.WriteFile(path, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(yaml, base)
	if d.panelBase().host != 0 {
		t.Fatal("manual Compose treated as owned")
	}
	write(filepath.Join(root, ".install"), fmt.Sprintf("%s v2.13.0 full 127.0.0.1 18990 - pin 0 image %x", marker, sha256.Sum256([]byte(base))))
	d.base = d.panelBase()
	actual := portMap{"9800/tcp": {{"127.0.0.1", "18990"}}, "9801/tcp": {{"0.0.0.0", "9801"}}}
	plan := PortPlan{TCP: 9801}
	if !d.base.matches(actual, plan) || d.base.matches(actual, PortPlan{}) {
		t.Fatal("host port matching")
	}
	actual["9801/tcp"] = append(actual["9801/tcp"], binding{"127.0.0.1", "3333"})
	if d.base.matches(actual, plan) {
		t.Fatal("unexpected host binding")
	}
	d.ports = plan
	raw, _ := json.Marshal(d.overlay("immutable"))
	if string(raw) != `{"services":{"controller":{"image":"immutable","ports":["0.0.0.0:9801:9801"],"pull_policy":"never"}}}` {
		t.Fatal(string(raw))
	}
	l, e := net.Listen("tcp4", "0.0.0.0:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	if d.checkPorts(PortPlan{TCP: uint16(l.Addr().(*net.TCPAddr).Port)}) == nil {
		t.Fatal("occupied port")
	}
	write(yaml, base+"# edit")
	if d.checkPorts(plan) == nil {
		t.Fatal("edited source")
	}
}
