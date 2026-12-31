package control

import (
	"fmt"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var flowIssues = map[string]string{
	"acl":      "持续拒绝来源，请核对上游出口和白名单",
	"limit":    "连接或限额持续受限",
	"capacity": "连接槽位持续不足",
	"protocol": "持续拒绝协议",
	"dial":     "持续无法连接下一跳",
	"setup":    "传输协商持续失败",
	"queue":    "UDP 队列持续丢包",
	"oneway":   "持续有上行但无回传",
}

func flowNoticeKey(l spec.Listener, proto string) string {
	return "flow/" + identity.Hash(l.NodeID+"/"+l.ID+"/"+proto)
}

// Derive notices from controller-owned listener IDs only. Keep an open
// incident on an idle or disconnected listener. Require a new reply for
// recovery instead of treating unavailable telemetry as a healthy sample.
func (s *Server) flowAlertsFor(st spec.State, next map[string]string, states map[string]noticeState, only string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := map[string]string{}
	for _, ch := range states {
		for key, value := range ch.Open {
			if strings.HasPrefix(key, "flow/") {
				previous[key] = value
			}
		}
	}
	names := map[string]string{}
	for _, n := range st.Catalog.Nodes {
		names[n.ID] = n.Name
	}
	for _, l := range st.Plan.Listeners {
		for _, proto := range []string{"tcp", "udp"} {
			if only != "" && only != "both" && only != proto {
				continue
			}
			n := s.flows.nodes[l.NodeID]
			var w *flowWatch
			if n != nil {
				w = n.rows[flowKeyFor(l.ID, proto)]
			}
			if w == nil && len(previous) == 0 || w != nil && w.Issue == "" && len(previous) == 0 {
				continue
			}
			key := flowNoticeKey(l, proto)
			if w == nil || w.Issue == "" && w.LastReply == 0 {
				if prev := previous[key]; prev != "" {
					next[key] = prev
				}
				continue
			}
			if msg := flowIssues[w.Issue]; msg != "" {
				name := strings.ReplaceAll(strings.ReplaceAll(names[l.NodeID], "\n", " "), "\r", " ")
				if name == "" {
					name = l.NodeID
				}
				kind := "入口"
				if l.Role == "transit" {
					kind = "中转"
				}
				next[key] = fmt.Sprintf("%s %s %s/%d · %s", name, kind, strings.ToUpper(proto), l.Port, msg)
			}
		}
	}
}
