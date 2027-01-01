package assistant

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"os"
	"slices"
	"strings"
)

// MCP serves stateless JSON responses over HTTP. Authentication is deliberately
// separate from the console. An MCP client never needs a controller API key.
type MCP struct {
	tokenHash [32]byte
	enabled   bool
	query     func(context.Context, Query) (Report, error)
	slots     chan struct{}
	// Read authorization on every list/call, so removing a tool also blocks
	// clients that have cached an earlier listing.
	Selection func() ([]string, error)
	// Permit gates the service and the legacy deployment credential separately.
	Permit func() (bool, bool)
	// Authorize accepts only independently issued credentials. The legacy
	// deployment token cannot opt into per-object details.
	Authorize func(context.Context, string) (Access, bool, bool)
	Details   func(context.Context, string, Detail) (any, error)
}

func NewMCP(query func(context.Context, Query) (Report, error)) MCP {
	key := os.Getenv("HOPAXIS_MCP_TOKEN")
	return MCP{
		enabled:   len(key) >= 32 && len(key) <= 512 && strings.IndexFunc(key, func(r rune) bool { return r < 33 || r > 126 }) < 0 && key != os.Getenv("HOPAXIS_AI_API_KEY") && !strings.HasPrefix(key, ClientPrefix) && !sharedProfileKey(key),
		tokenHash: sha256.Sum256([]byte(key)),
		query:     query,
		slots:     make(chan struct{}, 2),
	}
}

func (m MCP) Enabled() bool { return m.enabled }

type object = map[string]any
type rpcRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

var topics = []struct {
	topic       Topic
	description string
}{
	{Overview, "控制器概览，含本月 UTC 入口流量"},
	{Nodes, "节点在线、离线、待接入、异常与动态限速数量"},
	{Routes, "已配置及停用线路、计划路径和监听数量"},
	{Jobs, "最近 50 次变更的状态计数"},
	{Traffic, "UTC 入口接收和发送字节数、记录数与缺失标志，默认本月"},
	{Health, "按计划监听去重统计关联异常节点的线路、无监听线路和节点风险，含备用节点，非主动探测"},
	{Quota, "预览启用调度额度的节点、退出、达到退出阈值八成但未退出、无记录和计量异常数量"},
}

func DefaultTools() []string {
	return []string{"hopaxis_overview", "hopaxis_nodes", "hopaxis_routes", "hopaxis_jobs", "hopaxis_traffic"}
}

// ToolSelection validates persisted settings as well as administrator input.
// Never let the overview disclose a disabled component.
func ToolSelection(names []string) ([]string, bool) {
	selected := make([]string, 0, len(topics))
	for _, v := range topics {
		name := "hopaxis_" + string(v.topic)
		if slices.Contains(names, name) {
			selected = append(selected, name)
		}
	}
	for _, v := range details {
		if slices.Contains(names, v.name) {
			selected = append(selected, v.name)
		}
	}
	if len(selected) != len(names) {
		return nil, false
	}
	if slices.Contains(selected, "hopaxis_overview") {
		for _, name := range DefaultTools() {
			if !slices.Contains(selected, name) {
				return nil, false
			}
		}
	}
	return selected, true
}

func Catalog() map[string]string {
	out := map[string]string{}
	for _, v := range topics {
		out["hopaxis_"+string(v.topic)] = v.description
	}
	for _, v := range details {
		out[v.name] = v.description
	}
	return out
}

func tools(selection []string) []object {
	result := []object{}
	for _, v := range topics {
		if !slices.Contains(selection, "hopaxis_"+string(v.topic)) {
			continue
		}
		properties := object{}
		if v.topic == Traffic {
			properties["period"] = object{"type": "string", "enum": []string{"today", "week", "month", "recent"}, "description": "今天、近 7 天、本月或近 30 天"}
		}
		result = append(result, object{
			"name": "hopaxis_" + string(v.topic), "description": v.description,
			"inputSchema": object{"type": "object", "properties": properties, "additionalProperties": false},
			"annotations": object{"readOnlyHint": true, "openWorldHint": false, "destructiveHint": false, "idempotentHint": true},
		})
	}
	for _, v := range details {
		if slices.Contains(selection, v.name) {
			result = append(result, object{"name": v.name, "description": v.description, "inputSchema": object{"type": "object", "properties": detailSchema(v.fields), "additionalProperties": false}, "annotations": object{"readOnlyHint": true, "openWorldHint": false, "destructiveHint": false, "idempotentHint": true}})
		}
	}
	return result
}

func toolQuery(params json.RawMessage) (Query, bool) {
	var call struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Meta      object          `json:"_meta"`
	}
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.DisallowUnknownFields()
	if dec.Decode(&call) != nil {
		return Query{}, false
	}
	var args map[string]json.RawMessage
	if call.Arguments != nil && (json.Unmarshal(call.Arguments, &args) != nil || args == nil) {
		return Query{}, false
	}
	for _, v := range topics {
		if call.Name != "hopaxis_"+string(v.topic) {
			continue
		}
		q := Query{Topic: v.topic}
		if q.Topic == Traffic || q.Topic == Overview {
			q.Period = "month"
		}
		for k, raw := range args {
			if q.Topic != Traffic || k != "period" || string(raw) == "null" || json.Unmarshal(raw, &q.Period) != nil {
				return Query{}, false
			}
		}
		return q, q.Valid()
	}
	return Query{}, false
}

const protocolVersion = "2025-11-25"

func supports(version string) bool {
	return version == protocolVersion || version == "2025-06-18" || version == "2025-03-26"
}

func validID(id json.RawMessage) bool {
	if len(id) == 0 { // Notification.
		return true
	}
	if len(id) > 512 {
		return false
	}
	if id[0] == '"' {
		return true
	}
	var n int64
	return string(id) != "null" && json.Unmarshal(id, &n) == nil
}

func (m MCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	send := func(status int, data any) {
		w.WriteHeader(status)
		if data != nil {
			_ = json.NewEncoder(w).Encode(data)
		}
	}
	if len(r.Header.Values("Origin")) != 0 {
		send(403, object{"error": "MCP 仅允许非浏览器客户端"})
		return
	}
	if m.Permit != nil {
		service, legacy := m.Permit()
		if !service {
			send(404, object{"error": "MCP 未启用"})
			return
		}
		m.enabled = m.enabled && legacy
	}
	key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	hash := sha256.Sum256([]byte(key))
	legacy := m.enabled && subtle.ConstantTimeCompare(m.tokenHash[:], hash[:]) == 1
	var access Access
	var valid, configured bool
	if !legacy && m.Authorize != nil {
		access, valid, configured = m.Authorize(r.Context(), key)
	}
	if !m.enabled && !configured {
		send(404, object{"error": "MCP 未启用"})
		return
	}
	if !ok || len(r.Header.Values("Authorization")) != 1 || !legacy && !valid {
		w.Header().Set("WWW-Authenticate", `Bearer realm="HopAxis MCP"`)
		send(401, object{"error": "需要 MCP 专用令牌"})
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		send(405, object{"error": "仅支持 POST"})
		return
	}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		send(415, object{"error": "需要 JSON"})
		return
	}
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !supports(v) {
		send(400, object{"error": "不支持的 MCP 版本"})
		return
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		send(413, object{"error": "请求过大或读取失败"})
		return
	}
	var req rpcRequest
	reply := object{"jsonrpc": "2.0", "id": nil}
	fail := func(code int, msg string) {
		reply["error"] = object{"code": code, "message": msg}
		send(200, reply)
	}
	if !json.Valid(b) {
		fail(-32700, "Parse error")
		return
	}
	if json.Unmarshal(b, &req) != nil || req.Version != "2.0" || req.Method == "" || !validID(req.ID) {
		fail(-32600, "Invalid Request")
		return
	}
	if req.ID == nil {
		// Never execute a notification, including a tools/call without an ID.
		send(http.StatusAccepted, nil)
		return
	}
	reply["id"] = req.ID
	if len(req.Params) > 0 && req.Params[0] != '{' {
		fail(-32602, "Invalid params")
		return
	}
	switch req.Method {
	case "initialize":
		var p struct {
			Version string `json:"protocolVersion"`
		}
		if json.Unmarshal(req.Params, &p) != nil || p.Version == "" {
			fail(-32602, "Invalid params")
			return
		}
		if !supports(p.Version) {
			p.Version = protocolVersion
		}
		reply["result"] = object{"protocolVersion": p.Version, "capabilities": object{"tools": object{}}, "serverInfo": object{"name": "hopaxis", "version": "2"}}
	case "ping":
		reply["result"] = object{}
	case "tools/list", "tools/call":
		// Do not let a client queue unbounded work on the controller's
		// single SQLite connection.
		select {
		case m.slots <- struct{}{}:
			defer func() { <-m.slots }()
		default:
			fail(-32000, "Operational queries busy")
			return
		}
		selection := DefaultTools()
		if m.Selection != nil {
			selection, err = m.Selection()
			if err != nil {
				fail(-32603, "Tool settings unavailable")
				return
			}
		}
		selection = slices.DeleteFunc(slices.Clone(selection), func(name string) bool {
			if legacy {
				return DetailTool(name)
			}
			return !slices.Contains(access.Tools, name)
		})
		if req.Method == "tools/list" {
			reply["result"] = object{"tools": tools(selection)}
			break
		}
		var facts any
		if q, ok := toolQuery(req.Params); ok && slices.Contains(selection, "hopaxis_"+string(q.Topic)) {
			facts, err = m.query(r.Context(), q)
		} else if detail, ok := detailQuery(req.Params); ok && m.Details != nil && slices.Contains(selection, detail.Name) {
			facts, err = m.Details(r.Context(), access.Owner, detail)
		} else {
			fail(-32602, "Unknown tool or invalid arguments")
			return
		}
		if err != nil {
			fail(-32603, "Operational data unavailable")
			return
		}
		data, _ := json.Marshal(facts)
		reply["result"] = object{"content": []object{{"type": "text", "text": string(data)}}, "structuredContent": facts, "isError": false}
	default:
		fail(-32601, "Method not found")
		return
	}
	if !legacy {
		// Recheck after reading the request and data. Revoked credentials
		// must not finish a call held open across a role or policy change.
		live, ok, _ := m.Authorize(r.Context(), key)
		if !ok || live.Owner != access.Owner || !slices.Equal(live.Tools, access.Tools) {
			send(401, object{"error": "MCP 授权已变化"})
			return
		}
	}
	send(200, reply)
}
