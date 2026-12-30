package control

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// IDs are case sensitive. A bare reference must be unambiguous even across
// the name and ID namespaces, including objects that are not editable.
func assistantFind[T any](items []T, ref, kind string, fields func(T) (string, string)) (T, error) {
	var found T
	matched := false
	key, byID := strings.CutPrefix(ref, "#")
	for _, item := range items {
		id, name := fields(item)
		if key != id && (byID || key != name) {
			continue
		}
		if matched {
			return found, problem(422, kind+"名称或 ID 有歧义，请用 #ID 指定")
		}
		found, matched = item, true
	}
	if !matched {
		return found, problem(422, "未找到指定"+kind+"，请核对完整名称或 #ID")
	}
	return found, nil
}

type assistantSummary struct {
	ID        string    `json:"id"`
	Revision  int64     `json:"revision"`
	Created   time.Time `json:"created_at"`
	Action    string    `json:"action"`
	ServiceID string    `json:"service_id"`
	Name      string    `json:"name"`
	Before    string    `json:"before"`
	After     string    `json:"after"`
	JobID     string    `json:"job_id,omitempty"`
	Status    string    `json:"status"`
	Source    string    `json:"source,omitempty"`
}

// Only the summary leaves the history endpoint. The typed request contains
// canonical IDs, never the original sentence, a catalog or raw ticket.
type assistantDraft struct {
	Summary                               assistantSummary
	Edit                                  assistant.Change
	RestartToken, Session, Digest, Review string
	AppRevision                           int64
	Expires                               time.Time
}

func assistantResolve(cur snapshot, edit assistant.Change) (assistantDraft, error) {
	var d assistantDraft
	c := cur.Catalog
	if edit.Action == "create" {
		for _, v := range c.Services {
			if v.Name == edit.Service || v.ID == edit.Service {
				return d, problem(409, "新线路名称与现有线路名称或 ID 重复")
			}
		}
		t, err := assistantFind(c.Templates, edit.Template, "模板", func(t spec.Template) (string, string) { return t.ID, t.Name })
		if err != nil {
			return d, err
		}
		d.Summary.Name = edit.Service
		edit.Service, edit.Template = "s"+identity.Random(), t.ID
	} else {
		v, err := assistantFind(c.Services, edit.Service, "线路", func(v spec.Service) (string, string) { return v.ID, v.Name })
		if err != nil {
			return d, err
		}
		d.Summary.Name, edit.Service = v.Name, v.ID
	}
	if edit.Destination != "" {
		dst, err := assistantFind(c.Destinations, edit.Destination, "落地资源", func(v spec.Destination) (string, string) { return v.ID, v.Name })
		if err != nil {
			return d, err
		}
		edit.Destination = dst.ID
	}
	if edit.Action == "restart" {
		d.RestartToken = identity.Random()
	}
	d.Edit = edit
	d.Summary.ID, d.Summary.Revision, d.Summary.Created = identity.Random(), cur.Revision, time.Now().UTC()
	d.Summary.Action, d.Summary.ServiceID, d.Summary.Status = edit.Action, edit.Service, "draft"
	return d, nil
}

func assistantPort(port int) string {
	if port == 0 {
		return "自动分配"
	}
	return strconv.Itoa(port)
}

func assistantRates(v spec.Service) string {
	rate := func(n int) string {
		if n == 0 {
			return "不限"
		}
		return strconv.Itoa(n) + " Mbps"
	}
	return "上行 " + rate(v.UpMbps) + "，下行 " + rate(v.DownMbps)
}

// Project exactly one change onto a fresh server-side copy, preserving precise
// quota counters, policy references and the untouched direction of a rate.
func (d *assistantDraft) candidate(cur snapshot) (spec.Catalog, error) {
	c, edit := cur.Catalog, d.Edit
	if cur.Revision != d.Summary.Revision {
		return c, problem(409, "配置版本已变化，请刷新后重新生成计划")
	}
	c.Services = slices.Clone(c.Services)
	i := slices.IndexFunc(c.Services, func(v spec.Service) bool { return v.ID == edit.Service })
	if edit.Action == "create" {
		if i >= 0 {
			return c, problem(409, "新线路 ID 已存在")
		}
		i = len(c.Services)
		c.Services = append(c.Services, spec.Service{ID: edit.Service, Name: d.Summary.Name, TemplateID: edit.Template, Port: edit.Port})
	} else if i < 0 {
		return c, problem(409, "线路已不存在")
	}
	v := &c.Services[i]
	old := *v
	switch edit.Action {
	case "start", "stop":
		v.Disabled = edit.Action == "stop"
		d.Summary.Before, d.Summary.After = "已停用", "启用"
		if v.Disabled {
			d.Summary.Before, d.Summary.After = "已启用", "停用"
		}
	case "restart":
		if v.Disabled || d.RestartToken == "" {
			return c, problem(409, "只能重启已启用的线路")
		}
		v.RestartToken = d.RestartToken
		d.Summary.Before, d.Summary.After = "已启用", "重新启动入口监听"
	case "rate":
		if edit.UpMbps != nil {
			v.UpMbps = *edit.UpMbps
		}
		if edit.DownMbps != nil {
			v.DownMbps = *edit.DownMbps
		}
		d.Summary.Before, d.Summary.After = assistantRates(old), assistantRates(*v)
	case "port":
		v.Port = edit.Port
		d.Summary.Before, d.Summary.After = assistantPort(old.Port), assistantPort(v.Port)
	case "destination", "create":
		if v.Targets != nil {
			return c, problem(409, "多落地线路请在转发线路页核对整个目标组")
		}
		j := slices.IndexFunc(c.Destinations, func(item spec.Destination) bool { return item.ID == edit.Destination })
		if j < 0 {
			return c, problem(409, "落地资源已不存在")
		}
		v.DestinationID, v.Target = edit.Destination, c.Destinations[j].Target
		d.Summary.Before, d.Summary.After = "手填目标", "#"+v.DestinationID
		if old.DestinationID != "" {
			d.Summary.Before = "#" + old.DestinationID
		}
		if edit.Action == "create" {
			d.Summary.Before = "未创建"
			d.Summary.After = fmt.Sprintf("立即启用 · 模板 #%s · 落地 #%s · 入口 %s", v.TemplateID, v.DestinationID, assistantPort(v.Port))
		}
	default:
		return c, problem(422, "不支持的助手操作")
	}
	if reflect.DeepEqual(old, *v) {
		return c, problem(409, "线路已是所选配置，无需变更")
	}
	return c, nil
}

// Only the affected line and planner messages are needed for human review.
// Never expose internal preview IDs, restart tokens or listener credentials.
type assistantReview struct {
	assistantSummary
	Ticket         string    `json:"ticket"`
	Expires        time.Time `json:"expires_at"`
	Nodes          []string  `json:"nodes"`
	Changes        []string  `json:"changes"`
	Template       string    `json:"template"`
	TemplateID     string    `json:"template_id"`
	DestinationID  string    `json:"destination_id,omitempty"`
	Port           int       `json:"port"`
	UpMbps         int       `json:"up_mbps"`
	DownMbps       int       `json:"down_mbps"`
	AccessGroup    string    `json:"access_group,omitempty"`
	Allow          []string  `json:"allow"`
	Targets        []string  `json:"targets"`
	PreviousTarget string    `json:"previous_target,omitempty"`
	Disabled       bool      `json:"disabled"`
	Entries        []string  `json:"entries"`
}

func (d assistantDraft) impact(ticket string, cur, next snapshot, nodes []string) assistantReview {
	v, _ := meteredService(next.Catalog, d.Edit.Service)
	out := assistantReview{
		assistantSummary: d.Summary, Ticket: ticket, Expires: d.Expires, Nodes: nodes, Changes: next.Plan.Changes,
		TemplateID: v.TemplateID, DestinationID: v.DestinationID, Targets: []string{v.Target},
		Port: v.Port, UpMbps: v.UpMbps, DownMbps: v.DownMbps, Disabled: v.Disabled,
	}
	if v.Targets != nil {
		out.Targets = v.Targets.Addresses
	}
	if d.Edit.Action == "destination" {
		old, _ := meteredService(cur.Catalog, v.ID)
		out.PreviousTarget = old.Target
	}
	for _, t := range next.Catalog.Templates {
		if t.ID == v.TemplateID {
			out.Template = fmt.Sprintf("%s #%s · %s / %s", t.Name, t.ID, t.Driver, t.Protocol)
			out.AccessGroup = t.AccessGroup
			out.Allow = t.Allow
			break
		}
	}
	routes := next.Plan.Routes
	if d.Edit.Action == "stop" {
		routes = cur.Plan.Routes
	}
	for _, r := range routes {
		if r.ServiceID == v.ID {
			out.Entries = append(out.Entries, fmt.Sprintf("%s · %d → %s", r.Entry, r.Port, r.Endpoint))
		}
	}
	return out
}
