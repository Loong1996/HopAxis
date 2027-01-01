package control

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const ticketBodyLimit = 6 << 20

var ticketTransfers = make(chan struct{}, 2)

var ticketRequestKey = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// The receipt commits with the message, attachments and quota counters. A
// retry after losing the response must succeed even if the thread advanced.
// Never persist another copy of the message or the attachment bodies.
func (s *Server) ticketSubmit(tx *sql.Tx, actor string, c ticketCommand, policy *ticketPolicy) (any, error) {
	if c.Key == "" {
		result, err := s.ticketChange(tx, actor, c, policy)
		if err == nil && (c.Action == "delete" || c.Action == "bulk_delete") {
			err = clearArchivedTickets(tx, c)
		}
		return result, err
	}
	if (c.Action != "create" && c.Action != "reply" && c.Action != "note") || !ticketRequestKey.MatchString(c.Key) {
		return nil, problem(422, "请检查工单提交标识")
	}
	key := "ticket-receipt/v1/" + actor + "/" + c.Key
	var receipt struct {
		ID     string
		Digest [sha256.Size]byte
	}
	if err := ticketLoad(tx, key, &receipt); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(raw)
	if receipt.ID != "" {
		if receipt.Digest != digest {
			return nil, problem(409, "该提交标识已使用，请先核对已发送的工单或回复")
		}
		// A replay after an approved purge must never recreate a ticket.
		var owner string
		err = tx.QueryRow("SELECT account FROM commerce_tickets WHERE id=?", receipt.ID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) || err == nil && actor != "admin" && actor != owner {
			return nil, problem(410, "该工单已删除，不能重放原提交")
		}
		if err != nil {
			return nil, err
		}
		return map[string]string{"id": receipt.ID}, nil
	}
	result, err := s.ticketChange(tx, actor, c, policy)
	if err != nil {
		return nil, err
	}
	receipt.ID, receipt.Digest = result.(map[string]string)["id"], digest
	return result, persist.Save(tx, key, receipt)
}

// Bound element counts during decoding, before allocating a potentially huge
// slice from a request containing millions of empty objects.
type ticketArray[T any] []T

func (a *ticketArray[T]) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(raw, []byte("null")) {
		*a = nil
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return errors.New("expected array")
	}
	*a = ticketArray[T]{}
	for d.More() {
		if len(*a) >= 20 {
			return errors.New("too many ticket items")
		}
		var item T
		if err := d.Decode(&item); err != nil {
			return err
		}
		*a = append(*a, item)
	}
	return nil
}

type ticketTarget struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

func (s *Server) ticketBatch(tx *sql.Tx, c ticketCommand, policy *ticketPolicy) (any, error) {
	targets := c.Tickets
	action := strings.TrimPrefix(c.Action, "bulk_")
	count := map[string]string{"resolve": "resolved", "close": "closed", "delete": "deleted"}[action]
	if c.ID != "" || c.Version != "" || count == "" {
		return nil, problem(422, "请按批量操作格式提交工单列表")
	}
	if len(targets) == 0 || len(targets) > 20 {
		return nil, problem(422, "请选择 1–20 张工单")
	}
	result := map[string]int{count: len(targets)}
	seen := map[string]bool{}
	for _, target := range targets {
		if target.ID == "" || seen[target.ID] {
			return nil, problem(422, "工单编号缺失或重复")
		}
		seen[target.ID] = true
		before := policy.Bytes
		if _, err := s.ticketChange(tx, "admin", ticketCommand{Action: action, ID: target.ID, Version: target.Version, Confirm: c.Confirm}, policy); err != nil {
			return nil, err
		}
		if action == "delete" {
			result["released_bytes"] += before - policy.Bytes
		}
	}
	return result, nil
}

const ticketSnippetsKey = "ticket-snippets/v1"

type ticketLibrary struct {
	Items   []string
	Version string
}

func ticketSnippets(tx *sql.Tx) (ticketLibrary, error) {
	lib := ticketLibrary{Items: []string{"请补充故障发生时间、入口地址和错误提示。请勿发送密码或令牌。", "我们正在检查线路，核实后会在此工单回复。", "已完成处理，请重新连接并确认是否恢复。"}, Version: "initial"}
	err := ticketLoad(tx, ticketSnippetsKey, &lib)
	return lib, err
}

func ticketSaveSnippets(tx *sql.Tx, c ticketCommand) (any, error) {
	lib, err := ticketSnippets(tx)
	if err != nil {
		return nil, err
	}
	if c.Version != lib.Version {
		return nil, problem(409, "快捷回复已更新，请刷新后重试")
	}
	if c.Snippets == nil || len(c.Snippets) > 20 {
		return nil, problem(422, "请提交最多 20 条快捷回复")
	}
	lib.Items = []string{}
	seen := map[string]bool{}
	for _, item := range c.Snippets {
		item = strings.TrimSpace(item)
		if !commerceText(item, 500) || seen[item] {
			return nil, problem(422, "快捷回复不能重复，每条 1–500 字")
		}
		seen[item] = true
		lib.Items = append(lib.Items, item)
	}
	lib.Version = identity.Random()
	if err := persist.Save(tx, ticketSnippetsKey, lib); err != nil {
		return nil, err
	}
	return map[string]string{"version": lib.Version}, audit(tx, "admin", "ticket_snippets", lib.Version)
}
