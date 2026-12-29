package market

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Record struct {
	ID      int64             `json:"id"`
	State   string            `json:"state"`
	Values  map[string]string `json:"values"`
	Updated time.Time         `json:"updated"`
}

type Records struct {
	Revision int64    `json:"revision"`
	NextID   int64    `json:"next_id"`
	Rows     []Record `json:"rows"`
}

type Edit struct {
	Action string            `json:"action"`
	ID     int64             `json:"id,omitempty"`
	Values map[string]string `json:"values,omitempty"`
	State  string            `json:"state,omitempty"`
}

func validValue(f Field, v string) bool {
	if v == "" {
		return !f.Required
	}
	if strings.TrimSpace(v) == "" || strings.ContainsFunc(v, func(r rune) bool {
		return unicode.In(r, unicode.Cf) || unicode.IsControl(r) && !(f.Type == "note" && r == '\n')
	}) {
		return false
	}
	switch f.Type {
	case "text":
		return utf8.RuneCountInString(v) <= 120
	case "note":
		return utf8.RuneCountInString(v) <= 1024
	case "date":
		_, err := time.Parse(time.DateOnly, v)
		return err == nil && len(v) == 10 && v[:4] != "0000"
	case "integer":
		n, err := strconv.ParseInt(v, 10, 32)
		return err == nil && n >= 0 && strconv.FormatInt(n, 10) == v
	case "select":
		return slices.Contains(f.Options, v)
	}
	return false
}

func (m Manifest) validateValues(values map[string]string) error {
	if len(values) == 0 {
		return errors.New("请填写表单")
	}
	n := 0
	for _, f := range m.Fields {
		v, ok := values[f.ID]
		if !validValue(f, v) {
			return fmt.Errorf("请核对字段「%s」", f.Label)
		}
		if ok {
			n++
		}
	}
	if n != len(values) {
		return errors.New("包含未声明的业务字段")
	}
	for _, v := range values {
		if v != "" {
			return nil
		}
	}
	return errors.New("至少填写一个字段")
}

func (m Manifest) state(id string) State {
	for _, s := range m.States {
		if s.ID == id {
			return s
		}
	}
	return State{}
}

// Never discard fields or silently reinterpret data during an upgrade.
func (m Manifest) Accepts(previous Manifest, rows []Record) bool {
	if len(rows) == 0 {
		return true
	}
	types := map[string]string{}
	for _, f := range m.Fields {
		types[f.ID] = f.Type
	}
	for _, f := range previous.Fields {
		if types[f.ID] != f.Type {
			return false
		}
	}
	for _, r := range rows {
		if m.state(r.State).ID == "" || m.validateValues(r.Values) != nil {
			return false
		}
	}
	return true
}

func (r *Records) Apply(m Manifest, cmd Edit) (int64, error) {
	if !slices.Contains(m.Permissions, "records."+cmd.Action) {
		return 0, errors.New("模块未授权此操作")
	}
	if (cmd.Action == "transition") != (cmd.State != "") || (cmd.Action == "create" || cmd.Action == "update") != (cmd.Values != nil) {
		return 0, errors.New("表单与操作不符")
	}
	if cmd.Values != nil {
		if err := m.validateValues(cmd.Values); err != nil {
			return 0, err
		}
	}
	now := time.Now().UTC()
	if cmd.Action == "create" {
		if cmd.ID != 0 || len(r.Rows) >= 500 {
			return 0, errors.New("请勿指定记录号，每个模块最多 500 条记录")
		}
		r.NextID++
		r.Rows = append(r.Rows, Record{r.NextID, m.States[0].ID, cmd.Values, now})
		return r.NextID, nil
	}
	i := slices.IndexFunc(r.Rows, func(v Record) bool { return v.ID == cmd.ID })
	if i < 0 {
		return 0, errors.New("记录已不存在")
	}
	row := &r.Rows[i]
	switch cmd.Action {
	case "update":
		if len(m.States) > 1 && len(m.state(row.State).Next) == 0 {
			return 0, errors.New("已结束的记录不可编辑")
		}
		row.Values = cmd.Values
		row.Updated = now
	case "transition":
		if !slices.Contains(m.state(row.State).Next, cmd.State) {
			return 0, errors.New("不可跳过流程或回退到该状态")
		}
		row.State = cmd.State
		row.Updated = now
	case "delete":
		r.Rows = slices.Delete(r.Rows, i, i+1)
	default:
		return 0, errors.New("未知的记录操作")
	}
	return cmd.ID, nil
}

func (r Records) Totals(m Manifest) []int64 {
	totals := make([]int64, len(m.Cards))
	for i, c := range m.Cards {
		for _, row := range r.Rows {
			if c.State != "" && c.State != row.State {
				continue
			}
			if c.Sum == "" {
				totals[i]++
				continue
			}
			value, _ := strconv.ParseInt(row.Values[c.Sum], 10, 32)
			totals[i] += value
		}
	}
	return totals
}
