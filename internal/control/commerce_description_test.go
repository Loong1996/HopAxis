package control

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func TestCommerceDescription(t *testing.T) {
	f := newInventorySite(t)
	unsafe := planDescription{Format: "html", Source: `<h1 id="bogus" class="danger">线路服务</h1><p onclick='steal()'>安全内容<img src="//host.test"><a href="java&#x73;cript:evil()">隐藏动作</a><a href="https://docs.example/guide?x=1&amp;y=2" target="_self" style="display:none">指南</a><script>script-token</script><iframe srcdoc="stuff">iframe-token</iframe><svg><foreignObject><style>style-token</style></foreignObject></svg></p><table><tr><th>Tier</th><td>Small</td></tr></table>`}
	preview := inventoryPost(t, f.admin, "/commerce/descriptions/preview", unsafe, 200)
	for _, hidden := range []string{"onclick", "script-token", "iframe-token", "style-token", "host.test", "display:none", "evil()", "_self", "danger"} {
		if bytes.Contains(preview, []byte(hidden)) {
			t.Fatal("unsafe markup persisted", hidden)
		}
	}
	for _, kept := range []string{"线路服务", "指南", "docs.example", "table", "Small", "隐藏动作"} {
		if !bytes.Contains(preview, []byte(kept)) {
			t.Fatal("allowed content stripped", kept)
		}
	}
	for _, url := range []string{"https:javascript:bad", "/redirect", "https:\\\\host", "//example.test", "data:text/html,abc", "file:///tmp/example", "http://example.test", "https://user:pass@valid.test", "https://example.test:21000", "https://safe.test\u202e/spoof", "https://example.com\n@test.com"} {
		if descriptionLink(url) != "" {
			t.Fatal("accepted unsafe link")
		}
	}
	md := planDescription{Format: "markdown", Source: "# Example\n- 苹果\n- **Apple**\n[Read](https://docs.example/)\n\n| Name | Type |\n| --- | --- |\n| S | *basic* |\n\n<script>inert</script>"}
	tree, e := md.render()
	settlementCheck(t, e)
	raw := accessJSON(tree)
	for _, item := range []string{"h1", "ul", "strong", "table", "em", "https://docs.example/", "苹果"} {
		if !strings.Contains(raw, item) {
			t.Fatal("missing", item)
		}
	}
	if strings.Contains(raw, `"tag":"script"`) {
		t.Fatal("raw HTML accepted in Markdown")
	}
	for _, bad := range []planDescription{{Format: "js"}, {Format: "text", Source: strings.Repeat("x", maxDescriptionBytes+1)}, {Format: "html", Source: strings.Repeat("<div>", 20) + "deep"}, {Format: "html", Source: strings.Repeat("<br>", 1300)}} {
		inventoryPost(t, f.admin, "/commerce/descriptions/preview", bad, 422)
	}
	rawData := inventoryPost(t, f.admin, "/commerce/descriptions", map[string]any{"revision": 1, "item": descriptionTemplate{Name: "Guide", Body: unsafe}}, 200)
	holder := accessRead[descriptionTemplates](t, rawData)
	if len(holder.Items) != 1 || holder.Revision != 2 || !commerceKey.MatchString(holder.Items[0].ID) {
		t.Fatal("missing template")
	}
	inventoryPost(t, f.admin, "/commerce/descriptions", map[string]any{"revision": 1, "delete": true, "item": holder.Items[0]}, 409)
	inventoryPost(t, f.admin, "/commerce/descriptions", map[string]any{"revision": 2, "delete": true, "item": holder.Items[0]}, 200)
	cur, e := current(f.db)
	settlementCheck(t, e)
	issued := inventoryPost(t, f.admin, "/commerce/action", commerceCommand{Action: "offer", Revision: &cur.Revision, Key: identity.Random(), Plan: commercePlan{Name: "Guide", Description: &unsafe, Template: "tpl", Destination: "dest", Public: true, Price: 1234, Days: 7}}, 200)
	p := accessRead[commercePlan](t, issued)
	if p.Description.Source != unsafe.Source {
		t.Fatal("editing source not retained")
	}
	portal, _ := f.alice.call(t, "GET /portal/state", "", 200)
	if bytes.Contains(portal, []byte("script-token")) || !bytes.Contains(portal, bytes.TrimSpace(preview)) || !bytes.Contains(portal, []byte(`"price":1234`)) {
		t.Fatal("preview and public render diverge")
	}
}
