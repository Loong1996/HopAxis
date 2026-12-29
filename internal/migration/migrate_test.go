package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func file(t *testing.T, name string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(name, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func backup(t *testing.T, state []byte) string {
	t.Helper()
	dir := t.TempDir()
	file(t, filepath.Join(dir, "state.json"), state)
	return dir
}

func invoke(t *testing.T, dir string, args ...string) (string, string, error) {
	t.Helper()
	var out, diagnostics bytes.Buffer
	args = append([]string{"--data", dir, "--node", "entry-a"}, args...)
	err := Run(args, &out, &diagnostics)
	if strings.Contains(out.String()+diagnostics.String()+fmt.Sprint(err), "private-") {
		t.Fatal("private metadata escaped")
	}
	return out.String(), diagnostics.String(), err
}

func TestMigrationAgainstRealmctl(t *testing.T) {
	work := t.TempDir()
	src, err := filepath.Abs("../../legacy/realmctl")
	if err != nil {
		t.Fatal(err)
	}
	helper, err := os.ReadFile("testdata/realmctl.go")
	if err != nil {
		t.Fatal(err)
	}
	file(t, filepath.Join(work, "main.go"), helper)
	manifest := fmt.Sprintf("module realmctl/migrationtest\n\ngo 1.26.0\n\nrequire realmctl v0.0.0\nreplace realmctl => %q\n", src)
	file(t, filepath.Join(work, "go.mod"), []byte(manifest))
	cmd := exec.Command("go", "run", "-mod=readonly", ".")
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local")
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("legacy test harness: %v: %s", err, raw)
	}
	var expected struct {
		State json.RawMessage
		Allow map[int][]string
	}
	if err = json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	dir := backup(t, expected.State)
	out, report, err := invoke(t, dir)
	if err != nil || !strings.Contains(report, "不会切换服务") {
		t.Fatalf("%v %s", err, report)
	}
	original, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil || !bytes.Equal(original, expected.State) {
		t.Fatal("legacy state was modified")
	}
	var c spec.Catalog
	if err = json.Unmarshal([]byte(out), &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Nodes) != 1 || c.Nodes[0].Address != "entry.example.net" || !slices.Equal(c.Nodes[0].Interfaces, []string{"eth0"}) ||
		len(c.Templates) != 2 || len(c.Services) != 3 || !c.Services[1].Disabled || c.Services[0].TemplateID != c.Services[1].TemplateID {
		t.Fatalf("incorrect conversion: %s", out)
	}
	plan, err := planner.Build(c, spec.Plan{})
	if err != nil || len(plan.Listeners) != len(expected.Allow) {
		t.Fatalf("%+v %v", plan, err)
	}
	for _, l := range plan.Listeners {
		if l.Driver != "realm" || !l.Meter {
			t.Fatal(l)
		}
		want := expected.Allow[l.Port]
		for i, s := range want {
			if ip, err := netip.ParseAddr(s); err == nil {
				want[i] = netip.PrefixFrom(ip, ip.BitLen()).String()
			}
		}
		if !slices.Equal(want, l.Allow) {
			t.Fatalf("ACL changed on %d: %v != %v", l.Port, want, l.Allow)
		}
		if l.Port == 12003 && (l.Protocol != "udp" || l.Target != "[2001:db8::10]:443") {
			t.Fatal(l)
		}
	}
	again, _, err := invoke(t, dir)
	if err != nil || out != again {
		t.Fatal("non-deterministic migration")
	}
}

const fixture = `{
 "version":1,
 "settings":{"entry_host":"192.0.2.10","firewall":"nft","api_listen":"127.0.0.1:8686","token":"private-token"},
 "rules":[{"id":"abc","enabled":true,"listen_addr":"0.0.0.0","listen_port":9001,"remote_host":"example.net","remote_port":443,"tcp":true,"udp":false}],
 "allows":[{"id":"x","kind":"ip","value":"198.51.100.12","enabled":true}]
}`

func TestStagesMergingAndPrivateOutput(t *testing.T) {
	dir := backup(t, []byte(fixture))
	out, _, err := invoke(t, dir, "--check")
	if out != "" || err != nil {
		t.Fatal(out, err)
	}
	tmp := t.TempDir()
	existing := filepath.Join(tmp, "base.json")
	file(t, existing, []byte(`{"nodes":[{"id":"prior","address":"192.0.2.33"}],"services":[],"templates":[],"mappings":[]}`))
	dest := filepath.Join(tmp, "new.json")
	out, _, err = invoke(t, dir, "--base", existing, "--output", dest, "--nodes-only", "--address", "override.example.net")
	if err != nil || out != "" {
		t.Fatal(err, out)
	}
	st, err := os.Stat(dest)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	body, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	var c spec.Catalog
	if err = json.Unmarshal(body, &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Nodes) != 2 || c.Nodes[0].ID != "prior" || c.Nodes[1].Address != "override.example.net" || len(c.Services) != 0 || len(c.Templates) != 0 {
		t.Fatal(c)
	}
	if _, _, err = invoke(t, dir, "--output", dest); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing file: %v", err)
	}
	same, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(body, same) {
		t.Fatal("existing output changed")
	}
	if _, _, err = invoke(t, dir, "--base", dest); err == nil {
		t.Fatal("duplicate Node ID accepted")
	}
	for _, dst := range []string{dir, filepath.Join(tmp, "alias")} {
		if dst != dir {
			if err = os.Symlink(dir, dst); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err = invoke(t, dir, "--output", filepath.Join(dst, "unsafe.json")); err == nil {
			t.Fatal("wrote to source backup")
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("files created in data directory")
	}
}

func TestSensitiveOrUnsupportedPoliciesAreBlocking(t *testing.T) {
	for _, tc := range []struct{ from, to, why string }{
		{`"version":1`, `"version":2`, "版本"},
		{`"version":1`, `"version":1,"unknown":"private-future"`, "未知字段"},
		{`"firewall":"nft"`, `"firewall":"off"`, "防火墙"},
		{`"id":"abc"`, `"id":"abc","policy":"selected","source_ids":["missing"]`, "来源缺失"},
		{`"id":"abc"`, `"id":"abc","policy":"selected","source_ids":[]`, "没有有效"},
		{`"id":"abc"`, `"id":"abc","policy":"unknown"`, "策略无效"},
		{`"id":"x"`, `"id":"x","scoped":true`, "没有有效"},
		{`"kind":"ip"`, `"kind":"domain","resolved":["192.0.2.5"]`, "域名白名单"},
		{`"kind":"ip"`, `"kind":"other"`, "来源类型"},
		{`"listen_addr":"0.0.0.0"`, `"listen_addr":"::"`, "双栈"},
		{`"version":1`, `"version":1,"traffic_policy":{"quotas":[{"action":"pause"}]}`, "配额"},
		{`"version":1`, `"version":1,"traffic_policy":{"exclude_virtual":true}`, "虚拟网卡"},
		{`"version":1`, `"version":1,"controllers":[{"role":"manage"}]`, "配对"},
		{`"version":1`, `"version":1,"operators":[{"hash":"private-hash"}]`, "操作员"},
		{`"entry_host":"192.0.2.10"`, `"entry_host":""`, "缺少对外地址"},
		{`"listen_port":9001`, `"listen_port":8686`, "管理端口冲突"},
		{`"tcp":true`, `"tcp":false`, "未选择协议"},
		{`"rules":[`, `"rules":[{"id":"def","listen_addr":"192.0.2.10","listen_port":9002,"remote_host":"example.net","remote_port":443,"udp":true},`, "多个监听地址"},
	} {
		t.Run(tc.why, func(t *testing.T) {
			dir := backup(t, []byte(strings.Replace(fixture, tc.from, tc.to, 1)))
			out, _, err := invoke(t, dir)
			if err == nil || !strings.Contains(err.Error(), tc.why) || out != "" {
				t.Fatalf("%v %s", err, out)
			}
		})
	}
}
func TestSidecarFilesAndUnsafeInput(t *testing.T) {
	dir := backup(t, []byte(fixture))
	data := filepath.Join(dir, "state.json")
	alias := t.TempDir()
	if err := os.Symlink(data, filepath.Join(alias, "state.json")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := invoke(t, alias); err == nil {
		t.Fatal("accepted a symlink")
	}
	file(t, filepath.Join(dir, "integrations.json"), []byte(`{"Version":1,"Apps":{"a":{"key":"private-api"}}}`))
	if _, _, err := invoke(t, dir); err == nil || !strings.Contains(err.Error(), "应用授权") {
		t.Fatal(err)
	}
	file(t, filepath.Join(dir, "integrations.json"), []byte(`{"Version":1,"Apps":{}}`))
	workflow := filepath.Join(dir, "workflows")
	if err := os.Mkdir(workflow, 0700); err != nil {
		t.Fatal(err)
	}
	file(t, filepath.Join(workflow, "catalog.json"), []byte(`{"version":1,"paths":{"x":{"node":"a"}}}`))
	if _, _, err := invoke(t, dir); err == nil || !strings.Contains(err.Error(), "跨机线路") {
		t.Fatal(err)
	}
	file(t, filepath.Join(workflow, "catalog.json"), []byte(`{"version":1,"paths":{}}`))
	file(t, filepath.Join(workflow, "change.json"), []byte(`{}`))
	if _, _, err := invoke(t, dir); err == nil || !strings.Contains(err.Error(), "跨机变更") {
		t.Fatal(err)
	}
}
