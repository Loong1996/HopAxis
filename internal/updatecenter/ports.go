package updatecenter

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Port changes use the existing backup/switch/recovery transaction. Only two
// same-number TCP bindings can cross the mailbox. Compose inputs stay private.
const PublishPorts = "ports"
const portFile = "ports.json"

type PortPlan struct {
	TCP  uint16 `json:"tcp_port,omitempty"`
	HTTP uint16 `json:"http_port,omitempty"`
}
type PortState struct {
	SyncHost bool `json:"sync_host,omitempty"`
	PortPlan
	Generation string `json:"generation"`
	Supervisor string `json:"supervisor"`
	Panel      uint16 `json:"panel"`
}

func (p PortPlan) Valid(panel uint16) bool {
	for _, x := range []uint16{p.TCP, p.HTTP} {
		if x != 0 && (x < 1024 || x == panel || x == 9800 || x == 9810) {
			return false
		}
	}
	return p.TCP == 0 || p.TCP != p.HTTP
}
func (p PortPlan) Bindings() []string {
	var ports []string
	for _, x := range []uint16{p.TCP, p.HTTP} {
		if x != 0 {
			ports = append(ports, fmt.Sprintf("0.0.0.0:%d:%d", x, x))
		}
	}
	return ports
}
func (p PortPlan) Overlay(service, tag string) map[string]any {
	cfg := map[string]any{"image": tag, "pull_policy": "never"}
	if ports := p.Bindings(); len(ports) > 0 {
		cfg["ports"] = ports
	}
	return map[string]any{"services": map[string]any{service: cfg}}
}
func ReadPorts(dir string, s Status) (PortState, error) {
	var p PortState
	if s.Mode != Docker || s.Role != Controller || !s.Fresh(time.Now()) || readJSON(dir, portFile, &p) != nil || p.Generation != s.Generation || p.Panel == 0 || !p.Valid(p.Panel) {
		return PortState{}, ErrUnavailable
	}
	return p, nil
}
func SubmitPorts(dir, version, id, generation string, ports PortPlan) error {
	return submit(dir, Controller, version, PublishPorts, version, id, generation, false, false, ports, false)
}

type binding struct{ HostIP, HostPort string }
type portMap map[string][]binding
type panelBase struct {
	marker, ip      string
	host, container uint16
}

// Authorize the standard installer only. Never infer ownership from a
// project name alone or edit the installer's original configuration.
func (d *composePlatform) panelBase() panelBase {
	if d.Role != Controller || d.Service != Controller || d.Project != "hopaxis-panel" || d.CheckSetup || len(d.Files) != 2 || filepath.Base(d.Files[0]) != "compose.yaml" || d.Files[1] != filepath.Join(filepath.Dir(d.StateDir), "bridge.json") {
		return panelBase{}
	}
	dir := filepath.Dir(d.Files[0])
	row, err := os.ReadFile(filepath.Join(dir, ".install"))
	fields := strings.Fields(string(row))
	if err != nil || len(fields) != 10 || len(fields[0]) != 32 {
		return panelBase{}
	}
	base, err := os.ReadFile(d.Files[0])
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(base)) != fields[9] || !strings.Contains(string(base), `io.hopaxis.install: "`+fields[0]+`"`) {
		return panelBase{}
	}
	ip, e := netip.ParseAddr(fields[3])
	host, err := strconv.ParseUint(fields[4], 10, 16)
	if err != nil || host == 0 || e != nil || !ip.Is4() {
		return panelBase{}
	}
	for _, port := range []uint16{9800, 9810} {
		if strings.Contains(string(base), fmt.Sprintf(`ports: ["%s:%d:%d"]`, ip, host, port)) {
			return panelBase{fields[0], ip.String(), uint16(host), port}
		}
	}
	return panelBase{}
}
func (b panelBase) matches(m portMap, p PortPlan) bool {
	if b.host == 0 || !p.Valid(b.host) || len(m) != 1+len(p.Bindings()) {
		return false
	}
	match := func(port uint16, ip string, host uint16) bool {
		v := m[fmt.Sprint(port)+"/tcp"]
		return len(v) == 1 && v[0] == (binding{ip, fmt.Sprint(host)})
	}
	if !match(b.container, b.ip, b.host) {
		return false
	}
	for _, x := range []uint16{p.TCP, p.HTTP} {
		if x != 0 && !match(x, "0.0.0.0", x) {
			return false
		}
	}
	return true
}
func (d *composePlatform) checkPorts(plan PortPlan) error {
	if d.base.host == 0 || d.base != d.panelBase() || !plan.Valid(d.base.host) {
		return ErrUnavailable
	}
	for _, port := range []uint16{plan.TCP, plan.HTTP} {
		if port == 0 || port == d.ports.TCP || port == d.ports.HTTP {
			continue
		}
		ln, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", port))
		if err != nil {
			return errors.New("宿主机端口不可用，请检查端口占用")
		}
		ln.Close()
	}
	return nil
}
func (d *composePlatform) overlay(tag string) map[string]any {
	return d.ports.Overlay(d.Service, tag)
}
