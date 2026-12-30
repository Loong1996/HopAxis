package planner

import "testing"

func TestFamilyOverrides(t *testing.T) {
	c := direct()
	c.Nodes[0].Address = "dual.example.test"
	c.Templates[0].Allow = []string{"0.0.0.0/0", "::/0"}
	c.Services[0].ListenFamily = "ipv6"
	c.Templates[0].TargetFamily = "ipv4"
	p := must(t, c)
	if l := p.Listeners[0]; l.Bind != "::" || l.TargetFamily != "ipv4" || !l.Requires24() {
		t.Fatal(l)
	}
	if c.Services[0].TargetFamily != "" {
		t.Fatal("mutated source")
	}
	c.Services[0].TargetFamily = "ipv6"
	reject(t, c, "冲突")
	c.Services[0].TargetFamily = ""
	c.Services[0].Target = "[2001:db8::2]:443"
	reject(t, c, "地址族")
	c.Services[0].Target = "192.0.2.2:443"
	c.Nodes[0].Bind = "127.0.0.1"
	reject(t, c, "不能覆盖")
	c.Nodes[0].Bind = ""
	c.Nodes[0].Address = "203.0.113.2"
	reject(t, c, "对外 IP")
	b := south()
	b.Templates[0].TargetFamily = "ipv6"
	reject(t, b, "直连")
}
