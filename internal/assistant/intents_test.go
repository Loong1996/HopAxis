package assistant

import (
	"strings"
	"testing"
)

func TestIntentParsing(t *testing.T) {
	v, e := ParseIntents("为测试账号调账并续期", true)
	if e != nil || len(v) != 2 || v[0].Values[0] != "" || v[1].Values[0] != "$last-account" {
		t.Fatal(v, e)
	}
	v, e = ParseIntents("给 alice@example.org 调账 +100 分，原因 测试补偿 并续期 #test", true)
	if e != nil || len(v) != 2 || v[0].Values[1] != "+100" || v[0].Values[2] != "测试补偿" || v[1].Values[1] != "#test" {
		t.Fatal(v, e)
	}
	v, e = ParseIntents("请帮我创建一条自己的转发规则", false)
	if e != nil || len(v) != 1 || v[0].Kind != "create" {
		t.Fatal(v, e)
	}
	v, e = ParseIntents("重启线路 #svc1；查账 #user；下架套餐 #old", true)
	if e != nil || len(v) != 3 || v[0].Route.Action != "restart" {
		t.Fatal(v, e)
	}
	for _, s := range []string{"停用线路 #id；更新节点 #a", "关机", "付款", "调整公网IP", strings.Repeat("查账\n", 13), "执行脚本", "SQL", "/ops update foo", "create"} {
		if _, e = ParseIntents(s, true); e == nil {
			t.Fatalf("accepted %q", s)
		}
	}
	if _, e = ParseIntents("新建自助规则；调账 victim 10", false); e == nil {
		t.Fatal("mixed authorization")
	}
}
