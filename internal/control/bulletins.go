package control

import (
	"cmp"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	bulletinKey    = "bulletins/v1"
	bulletinReads  = "bulletin-reads/v1/"
	bulletinCounts = "bulletin-counts/v1"
	bulletinLimit  = 100
)

// Only these fields can cross from the administrator's draft to a customer.
type bulletinText struct {
	Rich      bool   `json:"rich,omitempty"`
	Popup     bool   `json:"popup,omitempty"`
	Release   string `json:"release,omitempty"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Important bool   `json:"important"`
	PublishAt int64  `json:"publish_at"`
	ExpiresAt int64  `json:"expires_at"`
}

type bulletinDraft struct {
	bulletinText
	Push     bool     `json:"push,omitempty"`
	Audience string   `json:"audience"`
	Accounts []string `json:"accounts,omitempty"`
}

type bulletin struct {
	bulletinDraft
	ID          string `json:"id"`
	Version     string `json:"version"`
	PushAt      int64  `json:"push_at,omitempty"`
	WithdrawnAt int64  `json:"withdrawn_at,omitempty"`
}

type bulletinBoard struct {
	Version string     `json:"version"`
	Items   []bulletin `json:"items"`
}

func loadBulletins(tx *sql.Tx) (bulletinBoard, error) {
	b := bulletinBoard{Version: "0", Items: []bulletin{}}
	err := persist.Load(tx, bulletinKey, &b)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return b, err
}

// Keep read statistics separate. A customer's confirmation must neither
// rewrite the announcement bodies nor invalidate an administrator's form.
func loadBulletinCounts(tx *sql.Tx) (map[string]int, error) {
	counts := map[string]int{}
	err := persist.Load(tx, bulletinCounts, &counts)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return counts, err
}

type bulletinCommand struct {
	Action  string         `json:"action"`
	Version string         `json:"version"`
	ID      string         `json:"id"`
	Item    *bulletinDraft `json:"item"`
}

var bulletinTag = regexp.MustCompile(`<[[:space:]]*[a-zA-Z!?/][^>]*>`)

func bulletinPlain(value string, max int, multiline bool) bool {
	if value == "" || utf8.RuneCountInString(value) > max || bulletinTag.MatchString(value) {
		return false
	}
	for _, r := range value {
		if multiline && (r == '\n' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return false
		}
	}
	return true
}

func (d *bulletinDraft) validate(tx *sql.Tx, now int64) error {
	d.Title = strings.TrimSpace(d.Title)
	d.Body = strings.TrimSpace(strings.ReplaceAll(d.Body, "\r\n", "\n"))
	if !bulletinPlain(d.Title, 100, false) || !bulletinPlain(d.Body, 4000, true) {
		return problem(422, "请填写纯文本标题（1 至 100 字）和正文（1 至 4000 字），不支持 HTML 标签或控制字符")
	}
	if d.Release != "" && (!d.Popup || !spec.ValidVersion(d.Release)) {
		return problem(422, "版本弹窗须填写 v2.x.y 正式版本并启用弹窗")
	}
	if d.PublishAt == 0 {
		d.PublishAt = now
	}
	const latest = 253402300799 // Last second of year 9999.
	if d.PublishAt < 0 || d.PublishAt > latest || d.ExpiresAt > latest || (d.ExpiresAt != 0 && d.ExpiresAt <= max(now, d.PublishAt)) {
		return problem(422, "请核对发布时间，到期时间须晚于当前时间和发布时间")
	}
	if d.Audience == "all" && len(d.Accounts) == 0 {
		return nil
	}
	if d.Audience != "accounts" || len(d.Accounts) < 1 || len(d.Accounts) > 128 {
		return problem(422, "请选择全部客户，或指定 1 至 128 个账户")
	}
	slices.Sort(d.Accounts)
	for i, id := range d.Accounts {
		if id == "" || i > 0 && id == d.Accounts[i-1] {
			return problem(422, "指定账户不能为空或重复")
		}
		var enabled bool
		var sponsor sql.NullString
		err := tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", id).Scan(&enabled, &sponsor)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !enabled {
			return problem(422, "指定账户不存在或已停用")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (b bulletin) ended(now int64) bool {
	return b.WithdrawnAt != 0 || b.ExpiresAt != 0 && b.ExpiresAt <= now
}

func (b *bulletinBoard) change(tx *sql.Tx, cmd bulletinCommand, now int64) error {
	if cmd.Version != b.Version {
		return problem(409, "公告列表已更新，请刷新后重试")
	}
	item := bulletin{ID: identity.Random(), Version: identity.Random()}
	var discard string
	switch cmd.Action {
	case "create":
		if cmd.ID != "" || cmd.Item == nil {
			return problem(400, "请提交新公告内容")
		}
		if len(b.Items) >= bulletinLimit {
			// Never evict a live or scheduled announcement to make room.
			i := len(b.Items) - 1
			for i >= 0 && !b.Items[i].ended(now) {
				i--
			}
			if i < 0 {
				return problem(409, "已有 100 条有效或待发布公告，请先撤回旧公告")
			}
			discard = b.Items[i].Version
			b.Items = slices.Delete(b.Items, i, i+1)
		}
	case "edit", "withdraw":
		i := slices.IndexFunc(b.Items, func(x bulletin) bool { return x.ID == cmd.ID })
		if i < 0 {
			return problem(404, "未找到公告")
		}
		if b.Items[i].ended(now) {
			return problem(409, "公告已到期或已撤回")
		}
		item.ID = cmd.ID
		if cmd.Action == "withdraw" {
			if cmd.Item != nil {
				return problem(400, "撤回时不能修改公告")
			}
			item = b.Items[i]
			item.WithdrawnAt = now
		} else if cmd.Item == nil {
			return problem(400, "请提交公告内容")
		} else {
			discard = b.Items[i].Version
		}
		b.Items = slices.Delete(b.Items, i, i+1)
	default:
		return problem(400, "不支持的公告操作")
	}
	if cmd.Item != nil {
		if err := cmd.Item.validate(tx, now); err != nil {
			return err
		}
		item.bulletinDraft = *cmd.Item
		if item.Push {
			item.PushAt = now
		}
	}
	if discard != "" {
		counts, err := loadBulletinCounts(tx)
		if err != nil {
			return err
		}
		delete(counts, discard)
		if err := persist.Save(tx, bulletinCounts, counts); err != nil {
			return err
		}
	}
	b.Version = identity.Random()
	b.Items = append([]bulletin{item}, b.Items...)
	if err := persist.Save(tx, bulletinKey, b); err != nil {
		return err
	}
	return audit(tx, "admin", "bulletin_"+cmd.Action, item.ID)
}

type bulletinSummary struct {
	Popup   bool   `json:"popup,omitempty"`
	Version string `json:"version"`
	Unread  int    `json:"unread"`
	Urgent  string `json:"urgent,omitempty"`
	NextIn  int64  `json:"next_in,omitempty"`
}

type bulletinMessage struct {
	bulletinText
	ID      string `json:"id"`
	Read    bool   `json:"read"`
	version string
}

type bulletinInbox struct {
	Current string `json:"current,omitempty"`
	bulletinSummary
	Account string            `json:"account"`
	Items   []bulletinMessage `json:"items"`
}

func (b bulletinBoard) inbox(tx *sql.Tx, user string, now int64) (bulletinInbox, error) {
	out := bulletinInbox{Account: user, Items: []bulletinMessage{}}
	var read map[string]string
	if len(b.Items) > 0 {
		if err := persist.Load(tx, bulletinReads+user, &read); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
	}
	for _, item := range b.Items {
		if item.ended(now) || !(item.Audience == "all" || item.Audience == "accounts" && slices.Contains(item.Accounts, user)) {
			continue
		}
		for _, at := range []int64{item.PublishAt, item.ExpiresAt} {
			if at > now && (out.NextIn == 0 || at-now < out.NextIn) {
				out.NextIn = at - now
			}
		}
		if item.PublishAt > now {
			continue
		}
		out.Items = append(out.Items, bulletinMessage{item.bulletinText, item.ID, read[item.ID] == item.Version, item.Version})
	}
	slices.SortStableFunc(out.Items, func(a, b bulletinMessage) int {
		if a.Important != b.Important {
			if a.Important {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.PublishAt, a.PublishAt)
	})
	// Derive a version solely from visible editions and the caller's receipts.
	// A scheduled release or expiry changes it even without an admin write.
	var fingerprint strings.Builder
	fingerprint.WriteString(user)
	for _, item := range out.Items {
		fingerprint.WriteString("/" + item.version)
		if item.Read {
			fingerprint.WriteString("+")
			continue
		}
		out.Unread++
		out.Popup = out.Popup || item.Popup
		if item.Important && out.Urgent == "" {
			out.Urgent = item.Title
		}
	}
	out.Version = identity.Hash(fingerprint.String())
	return out, nil
}

func bulletinPortal(tx *sql.Tx, user string, state map[string]any) error {
	b, err := loadBulletins(tx)
	if err != nil {
		return err
	}
	inbox, err := b.inbox(tx, user, time.Now().Unix())
	if err == nil {
		state["bulletins"] = inbox.bulletinSummary
	}
	return err
}

type bulletinReadCommand struct {
	Account string `json:"account"`
	Version string `json:"version"`
	Action  string `json:"action"`
	ID      string `json:"id"`
}

func (inbox bulletinInbox) markRead(tx *sql.Tx, cmd bulletinReadCommand) error {
	if cmd.Version != inbox.Version {
		return problem(409, "公告或已读状态已更新，请刷新后重试")
	}
	if !(cmd.Action == "read" && cmd.ID != "" || cmd.Action == "read_all" && cmd.ID == "") {
		return problem(400, "请指定要确认的公告或选择全部已读")
	}
	// Rebuild from visible editions so old and withdrawn receipts stay bounded.
	receipts := map[string]string{}
	counts, err := loadBulletinCounts(tx)
	if err != nil {
		return err
	}
	found := cmd.Action == "read_all"
	changed := false
	for _, item := range inbox.Items {
		selected := cmd.Action == "read_all" || item.ID == cmd.ID
		found = found || selected
		if selected && !item.Read {
			counts[item.version]++
			changed = true
		}
		if selected || item.Read {
			receipts[item.ID] = item.version
		}
	}
	if !found {
		return problem(404, "未找到公告")
	}
	if !changed {
		return nil
	}
	if err := persist.Save(tx, bulletinCounts, counts); err != nil {
		return err
	}
	return persist.Save(tx, bulletinReads+inbox.Account, receipts)
}
