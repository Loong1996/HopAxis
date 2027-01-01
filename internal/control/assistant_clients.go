package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/assistant"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const assistantClientKey = "assistant/clients/v1"

type mcpCard struct {
	ID      string   `json:"id"`
	Owner   string   `json:"owner"`
	Name    string   `json:"name"`
	Tools   []string `json:"tools"`
	Created int64    `json:"created"`
	Expires int64    `json:"expires"`
}
type mcpClient struct {
	Card          mcpCard
	Hash, Binding string
}
type mcpStore struct {
	Version int64
	Clients []mcpClient
}

func readMCP(db persist.DB) (mcpStore, error) {
	var v mcpStore
	err := persist.Load(db, assistantClientKey, &v)
	if errors.Is(err, sql.ErrNoRows) {
		return mcpStore{}, nil
	}
	if err != nil || len(v.Clients) > 256 {
		return v, problem(500, "无法读取客户端")
	}
	return v, nil
}

type mcpOwner struct {
	binding string
	Tools   []string `json:"tools"`
	Role    string   `json:"role"`
	Until   int64    `json:"until,omitempty"`
}

func (s *Server) mcpOwners(db persist.DB) (map[string]mcpOwner, error) {
	users, e := readStaff(db)
	if e != nil {
		return nil, e
	}
	// No credential inherits a new role on promotion. Exclude the changing
	// TOTP counter while binding the immutable security state and grant version.
	owners := map[string]mcpOwner{}
	root := mcpOwner{binding: memberHash([]any{"admin", s.auth.PasswordHash}), Role: "admin"}
	for name := range assistant.Catalog() {
		if !s.appEnabled("commerce") && slices.Contains([]string{"hopaxis_accounts", "hopaxis_account_stats", "hopaxis_subscriptions", "hopaxis_usage_rank"}, name) {
			continue
		}
		root.Tools = append(root.Tools, name)
	}
	slices.Sort(root.Tools)
	owners["admin"] = root
	now := time.Now()
	for name, user := range users {
		if !user.active(name, now) {
			continue
		}
		p := user.Profile
		generation, e := user.customerGeneration(db)
		if e != nil || generation != user.CustomerGeneration || p.Customer != "" && !s.appEnabled("commerce") {
			continue
		}
		entry := mcpOwner{binding: memberHash([]any{p, user.Hash, user.Bindings, generation}), Role: p.Role}
		if p.Expires != nil {
			entry.Until = p.Expires.Unix()
		}
		if p.Role == "operator" && len(p.Operations) > 0 {
			entry.Tools = []string{"hopaxis_rules"}
		} else if p.Customer != "" {
			if p.has("routes.read") {
				entry.Tools = []string{"hopaxis_rules"}
			}
			if p.has("usage.read") {
				entry.Tools = append(entry.Tools, "hopaxis_usage_rank")
			}
		} else {
			if p.has("routes.read") {
				entry.Tools = append(entry.Tools, "hopaxis_rules", "hopaxis_routes", "hopaxis_tunnels")
			}
			if p.has("observe.read") && p.has("routes.read") {
				entry.Tools = append(entry.Tools, "hopaxis_hosts", "hopaxis_nodes", "hopaxis_health", "hopaxis_checkup")
			}
			if p.has("usage.read") {
				entry.Tools = append(entry.Tools, "hopaxis_traffic")
			}
			if p.has("jobs.read") {
				entry.Tools = append(entry.Tools, "hopaxis_jobs")
			}
		}
		if len(entry.Tools) > 0 {
			owners[name] = entry
		}
	}
	return owners, nil
}

func (c mcpClient) state(owners map[string]mcpOwner) string {
	if c.Card.Expires <= time.Now().Unix() {
		return "expired"
	}
	owner, ok := owners[c.Card.Owner]
	if !ok || c.Binding == "" || !identity.Matches(c.Binding, owner.binding) {
		return "invalid"
	}
	return "active"
}

func (s *Server) mcpAuthorize(ctx context.Context, key string) (assistant.Access, bool, bool) {
	var none assistant.Access
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tx, e := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return none, false, false
	}
	defer tx.Rollback()
	all, e := readMCP(tx)
	if e != nil || len(all.Clients) == 0 {
		return none, false, false
	}
	if !strings.HasPrefix(key, assistant.ClientPrefix) || len(key) > 160 {
		return none, false, true
	}
	digest := identity.Hash(key)
	for _, item := range all.Clients {
		if !identity.Matches(item.Hash, digest) {
			continue
		}
		owners, e := s.mcpOwners(tx)
		if e != nil || item.state(owners) != "active" {
			return none, false, true
		}
		allowed, e := assistantToolsFrom(tx)
		if e != nil {
			return none, false, true
		}
		names, ok := assistant.ToolSelection(item.Card.Tools)
		if !ok {
			return none, false, true
		}
		names = slices.DeleteFunc(names, func(n string) bool {
			return !slices.Contains(allowed, n) || !slices.Contains(owners[item.Card.Owner].Tools, n)
		})
		return assistant.Access{Owner: item.Card.Owner, Tools: names}, true, true
	}
	return none, false, true
}

type mcpRequest struct {
	lifecycleApproval
	Action string   `json:"action"`
	ID     string   `json:"id"`
	Owner  string   `json:"owner"`
	Name   string   `json:"name"`
	Tools  []string `json:"tools"`
	Days   int      `json:"days"`
	Ticket string   `json:"ticket"`
}
type mcpPreview struct {
	Digest string
	At     int64
}

func (s *Server) mcpManagement(r *http.Request) (any, error) {
	var req mcpRequest
	if r.Method == "POST" {
		r.Body = http.MaxBytesReader(nil, r.Body, 8192)
		if e := decode(r, &req); e != nil {
			return nil, e
		}
	}
	credentials := req.lifecycleApproval
	req.lifecycleApproval = lifecycleApproval{}
	session := browserHash(r, cookieName)
	p := r.Context().Value(principalKey{}).(principal)
	if p.staff != nil || p.scope != "admin" || !s.primaryAdmin(r) {
		return nil, problem(403, "请以主管理员登录控制台")
	}
	var out any
	apply := func(tx *sql.Tx) error {
		if !time.Now().Before(s.sessions[session]) {
			return problem(401, "请重新登录")
		}
		all, e := readMCP(tx)
		if e != nil {
			return e
		}
		owners, e := s.mcpOwners(tx)
		if e != nil {
			return e
		}
		allowed, e := assistantToolsFrom(tx)
		if e != nil {
			return e
		}
		if r.Method == "GET" {
			items := []any{}
			for _, item := range all.Clients {
				items = append(items, map[string]any{"client": item.Card, "state": item.state(owners)})
			}
			out = map[string]any{"owners": owners, "clients": items, "tools": allowed, "catalog": assistant.Catalog()}
			return nil
		}
		var card mcpCard
		var owner mcpOwner
		switch req.Action {
		case "create", "rotate":
			if req.Action == "rotate" {
				idx := slices.IndexFunc(all.Clients, func(x mcpClient) bool { return x.Card.ID == req.ID })
				if idx < 0 || all.Clients[idx].Card.Owner != req.Owner {
					return problem(409, "客户端不存在或归属已变化")
				}
			}
			var ok bool
			owner, ok = owners[req.Owner]
			if !ok {
				return problem(403, "该管理员不可授权")
			}
			names, valid := assistant.ToolSelection(req.Tools)
			if !valid || len(names) == 0 || req.Action == "create" && len(all.Clients) >= 256 || !textOps(req.Name, 64) || strings.TrimSpace(req.Name) == "" || strings.Contains(req.Name, assistant.ClientPrefix) || req.Days < 1 || req.Days > 365 {
				return problem(422, "请核对名称、工具和有效天数，最多保存 256 个客户端")
			}
			for _, n := range names {
				if !slices.Contains(allowed, n) || !slices.Contains(owner.Tools, n) {
					return problem(403, "工具未启用或超出管理员权限")
				}
			}
			card = mcpCard{Name: req.Name, Owner: req.Owner, Tools: names}
		case "revoke":
			i := slices.IndexFunc(all.Clients, func(v mcpClient) bool { return v.Card.ID == req.ID })
			if i < 0 {
				return problem(404, "客户端已不存在")
			}
			card = all.Clients[i].Card
		default:
			return problem(422, "请选择创建或撤销客户端")
		}
		now := time.Now().Unix()
		purpose := "assistant/mcp/" + session
		ticket := req.Ticket
		req.Ticket = ""
		digest := memberHash([]any{req, card, owner.binding, all.Version, allowed})
		review := mcpPreview{digest, now}
		if ticket != "" {
			raw, err := identity.OpenMaterial(s.auth.Root.Key, purpose, ticket)
			if err != nil || json.Unmarshal([]byte(raw), &review) != nil || review.At > now || review.At+180 <= now || !identity.Matches(review.Digest, digest) {
				return problem(409, "预览失效，请重新核对管理员、工具和有效期")
			}
		}
		if req.Action == "create" || req.Action == "rotate" {
			card.Created = review.At
			card.Expires = review.At + int64(req.Days)*86400
			if owner.Until != 0 {
				card.Expires = min(card.Expires, owner.Until)
			}
			if card.Expires <= now {
				return problem(409, "管理员已到期")
			}
		}
		if ticket == "" {
			raw, _ := json.Marshal(review)
			sealed, e := identity.SealMaterial(s.auth.Root.Key, purpose, string(raw))
			out = map[string]any{"client": card, "ticket": sealed}
			return e
		}
		if req.Action == "create" || req.Action == "rotate" {
			if req.Action == "rotate" {
				all.Clients = slices.DeleteFunc(all.Clients, func(x mcpClient) bool { return x.Card.ID == req.ID })
			}
			card.ID = identity.Random()
			secret := assistant.ClientPrefix + identity.Random() + identity.Random()
			all.Clients = append(all.Clients, mcpClient{card, identity.Hash(secret), owner.binding})
			out = map[string]any{"client": card, "token": secret}
		} else {
			all.Clients = slices.DeleteFunc(all.Clients, func(x mcpClient) bool { return x.Card.ID == card.ID })
		}
		all.Version++
		if e = persist.Save(tx, assistantClientKey, all); e != nil {
			return e
		}
		return audit(tx, p.actor, "assistant_mcp_"+req.Action, card.Owner+"/"+card.ID+"/"+strings.Join(card.Tools, ","))
	}
	var err error
	if req.Action == "rotate" && req.Ticket != "" {
		err = s.approveLifecycle(r, credentials, apply)
	} else {
		s.mu.Lock()
		defer s.mu.Unlock()
		err = s.db.Update(apply)
	}
	return out, err
}
