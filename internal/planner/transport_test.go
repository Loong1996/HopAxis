package planner

import (
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"testing"
)

func TestTransportEntryOnly(t *testing.T) {
	c := south()
	c.Templates[0].Driver = "nginx"
	c.Templates[0].Protocol = "tcp"
	c.Templates[0].Transport = &spec.Transport{ProxyReceive: true, ProxyTrusted: []string{"10.0.0.2"}, ProxySend: "v2", FastOpen: true}
	p := must(t, c)
	for _, l := range p.Listeners {
		if (l.Transport != nil) != (l.Role == "entry") {
			t.Fatal(l)
		}
	}
	c.Templates[0].Driver = "socat"
	_ = must(t, c)
	c.Templates[0].Protocol = "both"
	reject(t, c, "TCP")
	old := c.Templates[0].Transport
	c.Templates[0].Transport = nil
	_ = must(t, c)
	c.Templates[0].Transport = old
	c.Templates[0].Driver = "native"
	reject(t, c, "TCP")
	c.Templates[0].Protocol = "tcp"
	c.Templates[0].Transport.ProxyTrusted = nil
	reject(t, c, "可信")
	c.Templates[0].Transport = &spec.Transport{WebSocketPath: "/wss"}
	reject(t, c, "WSS")
}
