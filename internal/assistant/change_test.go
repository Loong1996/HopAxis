package assistant

import (
	"reflect"
	"strings"
	"testing"
)

func TestAssistantParseChange(t *testing.T) {
	val := func(v int) *int { return &v }
	for text, want := range map[string]Change{
		"请启用线路 #edge":                      {Action: "start", Service: "#edge"},
		"请把线路「香港 01」停用。":                   {Action: "stop", Service: "香港 01"},
		"重启线路专线-A":                         {Action: "restart", Service: "专线-A"},
		"线路 edge 上行限速改为 45 Mbps":           {Action: "rate", Service: "edge", UpMbps: val(45)},
		"线路 #a 的下行限速设为20mbps":              {Action: "rate", Service: "#a", DownMbps: val(20)},
		"将线路香港的限速调整为100兆":                  {Action: "rate", Service: "香港", UpMbps: val(100), DownMbps: val(100)},
		"线路 #edge 上行 10 Mbps，下行 30 Mbit/s": {Action: "rate", Service: "#edge", UpMbps: val(10), DownMbps: val(30)},
		"线路 #a 取消上行限速":                     {Action: "rate", Service: "#a", UpMbps: val(0)},
		"线路 #a 取消限速":                       {Action: "rate", Service: "#a", UpMbps: val(0), DownMbps: val(0)},
		"请帮我取消线路 #a 的下载限速":                 {Action: "rate", Service: "#a", DownMbps: val(0)},
		"给线路 #a 上传 10 Mbps，下载 25 Mbps":     {Action: "rate", Service: "#a", UpMbps: val(10), DownMbps: val(25)},
		"把线路 #a 的入口端口改成 23456":             {Action: "port", Service: "#a", Port: 23456},
		"修改线路 #a 入口端口为自动":                  {Action: "port", Service: "#a"},
		"把线路 专线 的落地换成「上海 2」":               {Action: "destination", Service: "专线", Destination: "上海 2"},
		"新建线路 香港 使用模板 #t 落地 #d 入口端口 8080":  {Action: "create", Service: "香港", Template: "#t", Destination: "#d", Port: 8080},
	} {
		got, err := ParseChange(text)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q => %+v, %v, expected %+v", text, got, err, want)
		}
	}
}

func TestAssistantParseReject(t *testing.T) {
	for _, text := range []string{
		"", "启用线路", "线路 #a", "删除线路 #a", "关闭全部线路", "停用线路 所有", "禁用线路 *", "不要停用线路 #a", "停用线路 #a 吗",
		"停用线路 #a 并启用线路 #b", "重启线路 #a; reboot", "停用线路 #a\n", "启用线路 $PWD", "停用线路 #a\u202e", "重启线路 #a，#b",
		"线路 #edge 端口 222", "线路 #a 入口端口 65536", "线路 #a 入口端口 0", "线路 #a 限速为 50", "线路 #a 限速 10 MB/s",
		"线路 #a 限速 1000001 Mbps", "线路 #a 限速 -1 Mbps", "线路 #a 落地换成 127.0.0.1:443", "新建线路 #id 模板 #t 落地 #d 入口端口 自动",
		"新建线路 X 模板 t 落地 d", "重启线路 " + strings.Repeat("a", 1025),
	} {
		if got, err := ParseChange(text); err == nil {
			t.Errorf("accepted %q: %+v", text, got)
		}
	}
}
