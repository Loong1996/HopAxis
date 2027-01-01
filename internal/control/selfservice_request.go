package control

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

type selfRateWindow struct {
	minute   int64
	requests int
}

var selfRates struct {
	sync.Mutex
	items map[string]selfRateWindow
}

func allowSelfRequest(account string) bool {
	selfRates.Lock()
	defer selfRates.Unlock()
	if selfRates.items == nil {
		selfRates.items = map[string]selfRateWindow{}
	}
	n := time.Now().Unix() / 60
	if len(selfRates.items) >= 4096 {
		for k, v := range selfRates.items {
			if v.minute != n {
				delete(selfRates.items, k)
			}
		}
	}
	key := identity.Hash(account)
	w := selfRates.items[key]
	if w.minute != n {
		if len(selfRates.items) >= 4096 {
			return false
		}
		w = selfRateWindow{minute: n}
	}
	w.requests++
	selfRates.items[key] = w
	return w.requests <= 120
}

// Presence matters: sending an additional, even empty, destination branch
// is not equivalent to selecting exactly one source. Refuse duplicated or
// noncanonical JSON keys throughout the document before decoding fields.
func selfJSON(r io.Reader) ([]byte, error) {
	raw, e := io.ReadAll(io.LimitReader(r, (2<<20)+1))
	if e != nil || len(raw) > 2<<20 {
		return nil, problem(400, "请求过大")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	var valid func(int) bool
	valid = func(depth int) bool {
		if depth > 10 {
			return false
		}
		v, e := d.Token()
		if e != nil || v == nil {
			return false
		}
		if v != json.Delim('{') && v != json.Delim('[') {
			return true
		}
		keys := map[string]bool{}
		for d.More() {
			if v == json.Delim('{') {
				k, e := d.Token()
				key, ok := k.(string)
				if e != nil || !ok || keys[key] || strings.ToLower(key) != key {
					return false
				}
				keys[key] = true
			}
			if !valid(depth + 1) {
				return false
			}
		}
		_, e = d.Token()
		return e == nil
	}
	if !valid(0) {
		return nil, problem(400, "请检查字段名、重复项和空值")
	}
	if _, e = d.Token(); e != io.EOF {
		return nil, problem(400, "只能提交一次操作")
	}
	return raw, nil
}
func selfRequest(r *http.Request) (selfCommand, error) {
	return readSelfCommand(r.Body)
}

// Bot, assistant and plugin adapters must validate the original client
// JSON before turning it into a typed command. Presence of forbidden, even
// empty, fields would otherwise be lost to omitempty on the second pass.
func decodeSelfCommand(raw []byte) (selfCommand, error) {
	return readSelfCommand(bytes.NewReader(raw))
}
func readSelfCommand(reader io.Reader) (selfCommand, error) {
	var cmd selfCommand
	raw, e := selfJSON(reader)
	if e != nil {
		return cmd, e
	}
	var fields map[string]json.RawMessage
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&cmd) != nil || json.Unmarshal(raw, &fields) != nil {
		return cmd, problem(400, "无效的 JSON 字段或类型")
	}
	return cmd, selfFields(cmd, fields)
}
func selfFields(cmd selfCommand, fields map[string]json.RawMessage) error {
	common := []string{"account", "version", "revision", "key", "action", "preview"}
	allowed := common
	switch cmd.Action {
	case "ix_fronts":
		allowed = append(allowed, "source", "fronts")
	case "display_date":
		allowed = append(allowed, "display_date", "id")
	case "batch", "layout", "group", "reset":
		allowed = append(allowed, cmd.Action)
	case "meter_offer", "meter_claim", "meter_return":
		allowed = append(allowed, "metered")
	case "grant":
		allowed = append(allowed, "grant")
	case "disable", "stop_all", "delete_all", "revoke":
	case "delete", "start", "stop", "restart":
		allowed = append(allowed, "id")
	case "create", "copy", "update", "move":
		allowed = append(allowed, "id", "name", "source", "template", "protocol", "proxy", "port", "auto", "random", "ticket", "listen_family", "target_family", "managed", "destination_mode")
		switch cmd.DestinationMode {
		case "fixed", "":
			allowed = append(allowed, "destination")
		case "custom":
			allowed = append(allowed, "target_host", "target_port")
		case "multi":
			allowed = append(allowed, "targets")
		default:
			return problem(400, "目标模式无效")
		}
	default:
		return problem(400, "不支持的自助操作")
	}
	for key := range fields {
		if !slices.Contains(allowed, key) {
			return problem(400, "该操作不接受多余字段")
		}
	}
	return nil
}

func (s *Server) selfWrite(r *http.Request, admin bool) (any, error) {
	cmd, err := selfRequest(r)
	if err != nil {
		return nil, err
	}
	if !admin {
		uid, e := commercePrincipal(s.db, r)
		if e != nil {
			return nil, e
		}
		if uid != cmd.Account {
			return nil, problem(401, "登录状态已变更")
		}
		if !allowSelfRequest(uid) {
			return nil, problem(429, "操作过于频繁，请稍后再试")
		}
	}
	if cmd.Action == "grant" || cmd.Action == "disable" || cmd.Action == "revoke" {
		if !admin {
			return nil, problem(403, "需要管理员权限")
		}
		return s.selfGrantWrite(r, cmd)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result any
	err = s.db.Update(func(tx *sql.Tx) error {
		var e error
		result, e = s.selfExecute(tx, r, cmd, admin)
		return e
	})
	return result, err
}
