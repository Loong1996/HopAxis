package planner

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func TestFXPV3Plan(t *testing.T) {
	c := south()
	tpl := &c.Templates[0]
	tpl.Driver = "fxp-v3"
	legacy := must(t, c)
	raw, err := json.Marshal(legacy)
	if err != nil || strings.Contains(string(raw), "v3_transport") {
		t.Fatal("legacy plan must omit new fields", err)
	}
	tpl.FXPV3Transport = "tls"
	if !reflect.DeepEqual(legacy, must(t, c)) {
		t.Fatal("explicit TLS changed legacy assignments")
	}
	previous := legacy
	for _, mode := range []string{"http", "ws", ""} {
		tpl.FXPV3Transport = mode
		plan := must(t, c, previous)
		if len(plan.Listeners) != 5 || len(plan.Routes) != 3 {
			t.Fatal("invalid FXP topology")
		}
		if !slices.ContainsFunc(plan.Changes, func(change string) bool {
			return strings.Contains(change, "FXP 连接类型调整") && strings.Contains(change, "外层明文")
		}) {
			t.Fatal("preview did not identify cleartext handshake or mode change", plan.Changes)
		}
		for i, l := range plan.Listeners {
			old := previous.Listeners[i]
			if l.FXP == nil || l.FXP.V3Transport != mode || l.FXP.Protocol != "both" || l.FXP.Key != "" {
				t.Fatal("unexpected V3 assignment")
			}
			if l.FXP.LinkID == old.FXP.LinkID || (l.Role == "entry") != (l.ID == old.ID) ||
				l.Role == "entry" && old.Port != l.Port || !slices.Equal(l.Allow, old.Allow) || l.Target != old.Target {
				t.Fatal("mode change must rotate exit ID and preserve entry and grants")
			}
		}
		requireOrder(t, plan, "x", "A")
		requireOrder(t, plan, "x", "B")
		if repeat := must(t, c, plan); len(repeat.Changes) != 0 || len(repeat.Order) != 0 {
			t.Fatal("unchanged FXP V3 link triggered a reload")
		}
		previous = plan
	}
	tpl.Protocol = "udp"
	if changes := strings.Join(must(t, c).Changes, " "); strings.Contains(changes, "TLS") || !strings.Contains(changes, "UDP 数据报") {
		t.Fatal("UDP-only preview misleadingly claims TLS")
	}
}

func TestFXPV3ExitIsolation(t *testing.T) {
	c := south()
	c.Nodes[3].Pool = "23007-23009"
	c.Templates[0].Paths = c.Templates[0].Paths[:1]
	c.Templates[0].Driver, c.Templates[0].Protocol = "fxp-v3", "tcp"
	for i, mode := range []string{"http", "ws", "ws", "tls"} {
		tpl, service := c.Templates[0], c.Services[0]
		tpl.ID = "tpl-" + string(rune('a'+i))
		tpl.FXPV3Transport = mode
		service.TemplateID, service.ID, service.Port = tpl.ID, tpl.ID, 10002+i
		c.Templates = append(c.Templates, tpl)
		c.Services = append(c.Services, service)
	}
	plan := must(t, c)
	exits := map[string]spec.Listener{}
	for _, l := range plan.Listeners {
		if l.Role == "transit" {
			if _, ok := exits[l.FXP.V3Transport]; ok {
				t.Fatal("compatible exits did not share")
			}
			exits[l.FXP.V3Transport] = l
		}
	}
	if len(exits) != 3 {
		t.Fatal("incompatible exits were shared")
	}
	for _, l := range plan.Listeners {
		if l.Role == "entry" && l.FXP.LinkID != exits[l.FXP.V3Transport].ID {
			t.Fatal("entry linked to exit with another transport")
		}
	}
	c.Nodes[3].Pool = "23007-23008"
	reject(t, c, "无可用")
}

func TestFXPV3InvalidTemplates(t *testing.T) {
	c := south()
	tpl := &c.Templates[0]
	tpl.Driver = "fxp-v3"
	for _, mode := range []string{"ws ", "HTTP", "tcp", "wss", "http\n", "tls://example.com"} {
		tpl.FXPV3Transport = mode
		reject(t, c, "FXP V3 连接类型")
	}
	for _, mode := range []string{"tls", "http", "ws"} {
		tpl.Driver, tpl.Protocol, tpl.FXPV3Transport = "fxp-v3", "udp", mode
		reject(t, c, "FXP V3 连接类型")
		tpl.Protocol = "tcp"
		for _, driver := range []string{"fxp-v1", "fxp-v2udp", "gost", "native"} {
			tpl.Driver = driver
			reject(t, c, "FXP V3 连接类型")
		}
	}
	tpl.Driver, tpl.FXPV3Transport, tpl.Carrier = "fxp-v3", "ws", "tls"
	reject(t, c, "正向 GOST")
	tpl.Carrier = ""
	tpl.Paths[0].Hops = nil
	reject(t, c, "FXP 需要自管固定路径")
	tpl.Paths[0].Hops = []string{"x", "x"}
	reject(t, c, "重复")
}
