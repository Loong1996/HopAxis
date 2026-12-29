package assistant

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Change is one requested edit, never a catalog, program or model tool call.
// A nil rate preserves that direction. An explicit zero removes its fixed cap.
type Change struct {
	Action, Service, Template, Destination string
	UpMbps, DownMbps                       *int
	Port                                   int
}

const (
	selection  = `(#[A-Za-z0-9][A-Za-z0-9._-]{0,63}|「[\p{Han}A-Za-z0-9._ -]{1,128}」|[\p{Han}A-Za-z0-9._-]{1,128}?)`
	stateVerb  = `(启用|启动|开启|打开|停用|停止|暂停|关闭|禁用|重启)`
	subject    = `(?:把|将|给)? *线路 *` + selection + ` *(?:的 *)?`
	assignment = ` *(?:改为|改成|修改为|调整为|调为|调到|设置为|设为|为|到|至)? *`
	portValue  = `(自动|[1-9][0-9]{0,4})`
	rate       = `(0|[1-9][0-9]{0,6}) *(?:[Mm]bps|[Mm]bit/s|兆)`
	direction  = `(上行|下行|上传|下载|双向|上下行)? *`
)

var (
	changeState = regexp.MustCompile(`^` + stateVerb + ` *线路 *` + selection + `$`)
	lineState   = regexp.MustCompile(`^` + subject + stateVerb + `$`)
	lineRate    = regexp.MustCompile(`^` + subject + direction + `限速` + assignment + rate + `$`)
	lineRates   = regexp.MustCompile(`^` + subject + `(?:上行|上传) *(?:限速)?` + assignment + rate + ` *[，,、]? *(?:下行|下载) *(?:限速)?` + assignment + rate + `$`)
	clearRate   = regexp.MustCompile(`^` + subject + `取消 *` + direction + `限速$`)
	removeRate  = regexp.MustCompile(`^取消 *` + subject + direction + `限速$`)
	linePort    = regexp.MustCompile(`^(?:修改 *)?` + subject + `入口端口` + assignment + portValue + `$`)
	lineDest    = regexp.MustCompile(`^(?:更换 *)?` + subject + `落地(?:资源)? *(?:改为|改成|换成|换为|切换到|更换为|设为|为) *` + selection + `$`)
	newLine     = regexp.MustCompile(`^(?:新建|创建) *线路 *` + selection + ` +(?:使用 *)?模板 *` + selection + ` +落地 *` + selection + ` +入口端口 *` + portValue + `$`)
)

// Require the whole sentence to match. Do not search for a command inside a
// question or fall back to the last topic, a partial name or a whole group.
func ParseChange(text string) (Change, error) {
	var c Change
	if len(text) > 1024 || !utf8.ValidString(text) || strings.IndexFunc(text, unicode.IsControl) >= 0 {
		return c, errors.New("请用一行描述单条线路的变更，最多 1024 字节")
	}
	text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), "。"))
	text = strings.TrimSpace(strings.TrimPrefix(text, "请"))
	text = strings.TrimSpace(strings.TrimPrefix(text, "帮我"))
	var verb, port, dir, value, down string
	if m := changeState.FindStringSubmatch(text); m != nil {
		verb, c.Service = m[1], m[2]
	} else if m := lineState.FindStringSubmatch(text); m != nil {
		c.Service, verb = m[1], m[2]
	} else if m := lineRates.FindStringSubmatch(text); m != nil {
		c.Service, value, down = m[1], m[2], m[3]
	} else if m := lineRate.FindStringSubmatch(text); m != nil {
		c.Service, dir, value = m[1], m[2], m[3]
	} else if m := clearRate.FindStringSubmatch(text); m != nil {
		c.Service, dir, value = m[1], m[2], "0"
	} else if m := removeRate.FindStringSubmatch(text); m != nil {
		c.Service, dir, value = m[1], m[2], "0"
	} else if m := linePort.FindStringSubmatch(text); m != nil {
		c.Action, c.Service, port = "port", m[1], m[2]
	} else if m := lineDest.FindStringSubmatch(text); m != nil {
		c.Action, c.Service, c.Destination = "destination", m[1], m[2]
	} else if m := newLine.FindStringSubmatch(text); m != nil {
		c.Action, c.Service, c.Template, c.Destination, port = "create", m[1], m[2], m[3], m[4]
		if strings.HasPrefix(c.Service, "#") {
			return Change{}, errors.New("新线路请指定名称，ID 由控制器分配")
		}
	} else {
		return c, errors.New("请按示例指定一条线路和一个操作，限速请注明 Mbps，名称有空格请加「」")
	}
	for _, ref := range []*string{&c.Service, &c.Template, &c.Destination} {
		*ref = strings.Trim(*ref, "「」")
		switch strings.ToLower(*ref) {
		case "所有", "全部", "全部线路", "所有线路", "这条", "上一条", "它", "all":
			return Change{}, errors.New("不支持批量或指代，请用 #ID 指定单个对象")
		}
	}
	switch verb {
	case "启用", "启动", "开启", "打开":
		c.Action = "start"
	case "停用", "停止", "暂停", "关闭", "禁用":
		c.Action = "stop"
	case "重启":
		c.Action = "restart"
	}
	if port != "" && port != "自动" {
		c.Port, _ = strconv.Atoi(port)
		if c.Port > 65535 {
			return Change{}, errors.New("入口端口应为 1 至 65535 或自动")
		}
	}
	if value != "" {
		c.Action = "rate"
		if down == "" {
			down = value
		}
		u, _ := strconv.Atoi(value)
		d, _ := strconv.Atoi(down)
		if max(u, d) > 1_000_000 {
			return Change{}, errors.New("限速应为 0 至 1000000 Mbps，0 表示取消固定限速")
		}
		if dir != "下行" && dir != "下载" {
			c.UpMbps = &u
		}
		if dir != "上行" && dir != "上传" {
			c.DownMbps = &d
		}
	}
	return c, nil
}
