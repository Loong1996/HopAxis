package control

import (
	"database/sql"
	"errors"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	groupBookKey    = "forward-groups/v1"
	groupAutoKey    = "forward-groups/automatic"
	groupPreviewKey = "forward-groups/preview"
	groupJobKey     = "forward-groups/pending"
	groupActor      = "forward-group/"
	groupReserved   = "ha-fg-"
)

var groupSlug = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$")

// A route group has a stable front door. Members are independent chains,
// not alternate addresses on a customer's listener. Only the front target
// moves on a selection change. Intermediate listeners have exact peer ACLs.
type forwardingGroup struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Front          string          `json:"front"`
	Protocol       string          `json:"protocol"`
	Members        []forwardMember `json:"members"`
	Rules          []forwardRule   `json:"rules"`
	Selected       string          `json:"selected"`
	Paused         bool            `json:"paused,omitempty"`
	Automatic      bool            `json:"automatic,omitempty"`
	Failback       bool            `json:"failback,omitempty"`
	FailSeconds    int             `json:"fail_seconds,omitempty"`
	RecoverSeconds int             `json:"recover_seconds,omitempty"`
	Probe          string          `json:"probe,omitempty"`
}
type forwardMember struct {
	ID     string         `json:"id"`
	Name   string         `json:"name"`
	Stages []forwardStage `json:"stages"`
}
type forwardStage struct {
	Node     string `json:"node"`
	Template string `json:"template,omitempty"`
}
type forwardRule struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Target   string `json:"target"`
	Port     int    `json:"port"`
	Up       int    `json:"up_mbps,omitempty"`
	Down     int    `json:"down_mbps,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
}
type groupTrace struct {
	Member    string   `json:"member"`
	Rule      string   `json:"rule"`
	Services  []string `json:"services"`
	Endpoints []string `json:"endpoints"`
	Drivers   []string `json:"drivers"`
}
type groupEvent struct {
	Time    int64  `json:"time"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Action  string `json:"action"`
	Member  string `json:"member"`
	Job     string `json:"job"`
	Success bool   `json:"success"`
}
type groupSignal struct {
	Member string `json:"member"`
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
	Since  int64  `json:"since"`
}
type groupPublic struct {
	Rule      string   `json:"rule"`
	Endpoints []string `json:"endpoints"`
}
type forwardState struct {
	Public    []groupPublic   `json:"public,omitempty"`
	Group     forwardingGroup `json:"group"`
	Samples   []groupSignal   `json:"samples,omitempty"`
	Updated   int64           `json:"updated"`
	Signature string          `json:"signature"`
	Traces    []groupTrace    `json:"traces"`
	Warning   string          `json:"warning,omitempty"`
	Next      int64           `json:"next,omitempty"`
	Checked   int64           `json:"checked,omitempty"`
}
type forwardPending struct {
	Job    string
	Action string
	State  forwardState
}
type forwardBook struct {
	Version int64                   `json:"version"`
	Groups  map[string]forwardState `json:"groups"`
	Events  []groupEvent            `json:"events"`
}

func readForwardBook(db persist.DB) (forwardBook, error) {
	var b forwardBook
	e := persist.Load(db, groupBookKey, &b)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	if b.Groups == nil {
		b.Groups = map[string]forwardState{}
	}
	if b.Events == nil {
		b.Events = []groupEvent{}
	}
	return b, e
}

func isForwardChild(id string) bool                  { return strings.HasPrefix(id, groupReserved) }
func (g forwardingGroup) prefix() string             { return groupReserved + memberHash(g.ID)[:16] + "-" }
func (g forwardingGroup) key(parts ...string) string { return g.prefix() + memberHash(parts)[:22] }
func (g forwardingGroup) service(rule, branch string, pos int) string {
	return g.key("s", rule, branch, string(rune(pos+65)))
}

func (g forwardingGroup) validate() error {
	named := func(v string) bool {
		return v != "" && v == strings.TrimSpace(v) && len([]rune(v)) <= 64 && !strings.ContainsFunc(v, unicode.IsControl)
	}
	if !groupSlug.MatchString(g.ID) || !named(g.Name) || g.Front == "" || isForwardChild(g.Front) || !slices.Contains([]string{"tcp", "udp", "both"}, g.Protocol) {
		return problem(422, "请核对组名、入口模板和业务协议")
	}
	if len(g.Members) < 1 || len(g.Members) > 8 || len(g.Rules) < 1 || len(g.Rules) > 128 {
		return problem(422, "每组需要 1–8 个成员和 1–128 条业务规则")
	}
	if !slices.Contains([]string{"", "tcp", "ping"}, g.Probe) || g.FailSeconds < 0 || g.FailSeconds > 86400 || g.RecoverSeconds < 0 || g.RecoverSeconds > 86400 || g.Automatic && (len(g.Members) < 2 || g.FailSeconds < 10 || g.RecoverSeconds < 10) {
		return problem(422, "自动切换需要至少两个成员，故障和恢复窗口为 10–86400 秒")
	}
	seen := map[string]bool{}
	stages := 1
	for _, m := range g.Members {
		if !groupSlug.MatchString(m.ID) || !named(m.Name) || seen[m.ID] || len(m.Stages) == 0 || len(m.Stages) > 8 {
			return problem(422, "成员编号重复、名称无效或路径超过 8 段")
		}
		seen[m.ID] = true
		stages += len(m.Stages)
		for _, v := range m.Stages {
			if v.Node == "" || isForwardChild(v.Template) {
				return problem(422, "请为每段选择主机，内部子模板不能嵌套引用")
			}
		}
	}
	if !seen[g.Selected] {
		return problem(422, "请选择当前成员")
	}
	if stages*len(g.Rules) > 512 {
		return problem(422, "每组最多展开 512 条子规则，请减少成员、段数或规则数量")
	}
	seen = map[string]bool{}
	for _, v := range g.Rules {
		if !groupSlug.MatchString(v.ID) || !named(v.Name) || seen[v.ID] || v.Port < 0 || v.Port > 65535 || v.Up < 0 || v.Down < 0 || v.Up > 1000000 || v.Down > 1000000 {
			return problem(422, "业务规则名称、端口、速率或编号无效")
		}
		seen[v.ID] = true
	}
	return nil
}

func exactGroupSources(c spec.Catalog, prev spec.Template) ([]string, []string, error) {
	var out []string
	if prev.Policy != nil {
		out = slices.Clone(prev.Policy.Exits)
	} else {
		for _, p := range prev.Paths {
			id := p.Entry
			if len(p.Hops) > 0 {
				id = p.Hops[len(p.Hops)-1]
			}
			out = append(out, id)
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	var sources []string
	for _, id := range out {
		n, ok := getNode(c, id)
		raw := n.EgressIP
		if raw == "" {
			raw = n.Address
		}
		ip, err := netip.ParseAddr(raw)
		if !ok || err != nil || ip.IsUnspecified() || ip.IsMulticast() || ip.Is4In6() || ip.Zone() != "" {
			return nil, nil, problem(422, "请先为上游节点 "+id+" 填写实际出口 IP")
		}
		sources = append(sources, netip.PrefixFrom(ip, ip.BitLen()).String())
	}
	slices.Sort(sources)
	return out, slices.Compact(sources), nil
}

// All mutation paths, including direct API use and history restoration,
// must preserve the generated children until a group operation replaces
// them. The global deny list can always stop a child in an emergency.
func guardForwardChildren(actor string, old, next spec.Catalog) error {
	if strings.HasPrefix(actor, groupActor) {
		return nil
	}
	deny := problem(409, "该线路或模板由转发链与主备组管理，请在组内变更")
	templates := map[string]spec.Template{}
	services := map[string]spec.Service{}
	for _, t := range old.Templates {
		if isForwardChild(t.ID) {
			templates[t.ID] = t
		}
	}
	for _, v := range old.Services {
		if isForwardChild(v.ID) {
			services[v.ID] = v
		}
	}
	for _, t := range next.Templates {
		if !isForwardChild(t.ID) {
			continue
		}
		if !reflect.DeepEqual(t, templates[t.ID]) {
			return deny
		}
		delete(templates, t.ID)
	}
	for _, v := range next.Services {
		if !isForwardChild(v.ID) {
			if v.NextStage != "" || isForwardChild(v.TemplateID) || strings.HasPrefix(v.Owner, groupActor) {
				return deny
			}
			continue
		}
		prev := services[v.ID]
		if v.Disabled {
			prev.Disabled = true
		}
		if !reflect.DeepEqual(prev, v) {
			return deny
		}
		delete(services, v.ID)
	}
	if len(templates)+len(services) > 0 {
		return deny
	}
	return nil
}

func (g forwardingGroup) owner() string { return groupActor + g.ID }
func completeForwardJob(tx *sql.Tx, job spec.Job, ok bool) error {
	if !strings.HasPrefix(job.Actor, groupActor) {
		return nil
	}
	var p forwardPending
	if e := persist.Load(tx, groupJobKey, &p); e != nil {
		return e
	}
	if p.Job != job.ID || job.Actor != p.State.Group.owner() {
		return errors.New("转发组作业与回执不匹配")
	}
	b, e := readForwardBook(tx)
	if e != nil {
		return e
	}
	now := time.Now().Unix()
	g := p.State.Group
	if ok {
		if p.Action == "delete" {
			delete(b.Groups, g.ID)
		} else {
			p.State.Updated = now
			b.Groups[g.ID] = p.State
		}
	} else if old, found := b.Groups[g.ID]; found {
		old.Warning = "切换未生效，节点已回退"
		old.Next = now + 60
		b.Groups[g.ID] = old
	}
	b.Version++
	b.Events = append([]groupEvent{{Time: now, ID: g.ID, Name: g.Name, Action: p.Action, Member: g.Selected, Job: p.Job, Success: ok}}, b.Events...)
	b.Events = b.Events[:min(200, len(b.Events))]
	if e = persist.Save(tx, groupBookKey, b); e != nil {
		return e
	}
	enabled := false
	for _, state := range b.Groups {
		if state.Group.Automatic && !state.Group.Paused {
			enabled = true
			break
		}
	}
	if e = persist.Save(tx, groupAutoKey, enabled); e != nil {
		return e
	}
	return persist.Save(tx, groupJobKey, forwardPending{})
}
