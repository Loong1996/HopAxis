package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const (
	tgPath        = "/api/v2/bots/telegram"
	tgPortalPath  = "/api/v2/portal/telegram"
	tgSecretFile  = "HOPAXIS_TELEGRAM_USER_WEBHOOK_SECRET_FILE"
	tgWrites      = "HOPAXIS_TELEGRAM_USER_ALLOW_WRITES"
	tgCodesKey    = "telegram/user/codes"
	tgReceiptsKey = "telegram/user/receipts"
	tgAccountKey  = "telegram/user/account/"
	tgChatKey     = "telegram/user/chat/"
)

type tgCode struct {
	Account string
	Expires int64
}
type tgLink struct {
	Login            bool   `json:"login,omitempty"`
	Recipient        string `json:"recipient,omitempty"`
	Chat, Generation string
	Issued           []int64
	Pending          *tgConfirmation
}
type tgConfirmation struct {
	Hash, Generation string
	Expires          int64
	Command          selfCommand
}
type tgReceipt struct {
	Chat            string
	ID, Message, At int64
}

func init() {
	register(module{Settings: "telegram", App: "bots", Routes: (*Server).telegramUserRoutes})
}

func tgLoad(db persist.DB, key string, dst any) error {
	err := persist.Load(db, key, dst)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func (s *Server) telegramUserRoutes(mux *http.ServeMux) {
	secret := s.telegramSecret(tgSecretFile)
	enabled := secret != "" && !identity.Matches(secret, s.telegramSecret("HOPAXIS_TELEGRAM_WEBHOOK_SECRET_FILE"))
	writes := enabled && botGrant("telegram", "USER_ALLOW_WRITES")
	if enabled {
		s.telegramWebhook(mux, tgPath, secret, func(ctx context.Context, u telegramUpdate, sender int64) (string, error) {
			mode, e := loadTelegramMode(s.db)
			if e != nil || mode.Mode != "webhook" || mode.Credential != "" && mode.Credential != identity.Hash(s.botToken("telegram")) || !identity.Matches(secret, s.telegramSecret(tgSecretFile)) {
				return "", e
			}
			return s.tgReceive(ctx, u, sender, writes)
		})
	}
	// Revocation stays available even after the webhook has been switched off.
	for _, method := range []string{"GET", "POST"} {
		mux.HandleFunc(method+" "+tgPortalPath, func(w http.ResponseWriter, r *http.Request) {
			data, err := s.tgPortal(w, r, enabled, writes)
			write(w, data, err)
		})
	}
}

func (s *Server) tgPortal(w http.ResponseWriter, r *http.Request, enabled, writes bool) (any, error) {
	var req struct{ Account, Action string }
	if r.Method == "POST" {
		if _, err := commercePrincipal(s.db, r); err != nil {
			return nil, err
		}
		if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
			return nil, problem(415, "需发送 application/json")
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if err := decode(r, &req); err != nil {
			return nil, err
		}
	}
	out := map[string]any{"enabled": enabled, "writes": writes}
	err := s.db.Update(func(tx *sql.Tx) error {
		uid, err := commercePrincipal(tx, r)
		if err != nil {
			return err
		}
		if r.Method == "POST" && req.Account != uid {
			return problem(401, "登录状态已变更")
		}
		var link tgLink
		if err = tgLoad(tx, tgAccountKey+uid, &link); err != nil {
			return err
		}
		p, e := loadBotPolicy(tx)
		if e != nil {
			return e
		}
		mode := p.Telegram
		transport, err := loadTelegramMode(tx)
		if err != nil {
			return err
		}
		enabled = enabled && !mode.Paused && transport.Mode != "off" && (transport.Credential == "" || transport.Credential == identity.Hash(s.botToken("telegram")))
		out["enabled"], out["personal"], out["login"], out["login_available"] = enabled, mode.Personal, link.Login, enabled && mode.Personal && mode.Login && s.botLimits("telegram").Login
		if link.Generation != "" {
			out["binding"] = identity.Hash(link.Generation)
		}
		out["writes"] = writes && enabled && s.telegramWrites(p)
		out["account"], out["bound"] = uid, link.Chat != ""
		if r.Method == "GET" {
			return nil
		}
		codes := map[string]tgCode{}
		if err = tgLoad(tx, tgCodesKey, &codes); err != nil {
			return err
		}
		now := time.Now().Unix()
		for key, v := range codes {
			if v.Expires <= now || v.Account == uid {
				delete(codes, key)
			}
		}
		switch req.Action {
		case "issue":
			if !enabled || link.Chat != "" {
				return problem(409, "机器人未开启或当前账户已绑定")
			}
			recent := link.Issued[:0]
			for _, at := range link.Issued {
				if at > now-60 {
					recent = append(recent, at)
				}
			}
			if len(recent) >= 3 || len(codes) >= 4096 {
				return problem(429, "请稍后再申请绑定码")
			}
			link.Issued = append(recent, now)
			code := identity.Random()
			codes[identity.Hash(code)] = tgCode{uid, now + 300}
			out["code"], out["expires"] = code, now+300
		case "revoke":
			if link.Chat != "" {
				if err = persist.Save(tx, tgChatKey+link.Chat, ""); err != nil {
					return err
				}
			}
			link = tgLink{Issued: link.Issued}
			out["bound"] = false
		default:
			return problem(400, "仅支持生成绑定码或解除绑定")
		}
		if err = persist.Save(tx, tgCodesKey, codes); err != nil {
			return err
		}
		if err = persist.Save(tx, tgAccountKey+uid, link); err != nil {
			return err
		}
		return audit(tx, "portal:"+uid, "telegram_"+req.Action, uid)
	})
	return out, err
}

func tgEnabled(tx *sql.Tx, uid string) (bool, error) {
	if uid == "" {
		return false, nil
	}
	var enabled bool
	var sponsor sql.NullString
	err := tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", uid).Scan(&enabled, &sponsor)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return enabled, err
}

// Keep replay and guess limits independent of the admin bot, across restarts.
// An update ID is scoped to the bot. Message IDs are scoped to a single chat.
func tgClaim(tx *sql.Tx, u telegramUpdate, chat string, now int64) (bool, error) {
	var receipts []tgReceipt
	if err := tgLoad(tx, tgReceiptsKey, &receipts); err != nil {
		return false, err
	}
	keep := receipts[:0]
	recent := 0
	for _, v := range receipts {
		if v.At < now-180 {
			continue
		}
		if v.ID == u.ID || (v.Chat == chat && v.Message == u.Message.ID) {
			return false, nil
		}
		if v.Chat == chat && v.At > now-60 {
			recent++
		}
		keep = append(keep, v)
	}
	if recent >= 12 || len(keep) >= 1600 {
		return false, nil
	}
	return true, persist.Save(tx, tgReceiptsKey, append(keep, tgReceipt{chat, u.ID, u.Message.ID, now}))
}

var tgCommand = regexp.MustCompile(`^/(account|usage|expiry|help|start|rules( [1-9][0-9]{0,2})?|(bind|confirm) [A-Z2-7]{26,64}|(enable|disable) [0-9a-f]{12})$`)

func (s *Server) tgReceive(ctx context.Context, u telegramUpdate, sender int64, writes bool) (string, error) {
	if cmd, ok := parseChat(u.Message.Text, u.Callback != nil); ok {
		return s.telegramPrivate(ctx, u, sender, cmd)
	}
	if u.Callback != nil || !tgCommand.MatchString(u.Message.Text) {
		return "", nil
	}
	op, arg, _ := strings.Cut(u.Message.Text, " ")
	chat := identity.Hash("telegram/" + strconv.FormatInt(sender, 10))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	ok, err := tgClaim(tx, u, chat, now)
	if !ok || err != nil {
		return "", err
	}
	p, err := loadBotPolicy(tx)
	if err != nil || p.Telegram.Paused {
		return "", err
	}
	writes = writes && s.telegramWrites(p)
	text, confirm, err := s.tgProcess(tx, chat, op, arg, now, writes, strconv.FormatInt(sender, 10))
	if text != "" && p.Telegram.Personal && (op == "/help" || op == "/start" || op == "/bind") {
		text += "\n发送 /hx 查看可用操作。"
	}
	if err != nil {
		return "", err
	}
	// Consume even a failed confirmation before planning. Retries can never
	// authorize a later change, including after a rollback or transient error.
	if err = tx.Commit(); err != nil {
		return "", err
	}
	if confirm != nil {
		if err = s.tgApply(ctx, chat, *confirm); err != nil {
			return "未能确认变更，请在用户中心核对状态，重新发起操作。", nil
		}
		return "已提交变更，请在用户中心查看节点确认结果。", nil
	}
	return text, nil
}

func (s *Server) tgProcess(tx *sql.Tx, chat, op, arg string, now int64, writes bool, recipient ...string) (string, *tgConfirmation, error) {
	var uid string
	if err := tgLoad(tx, tgChatKey+chat, &uid); err != nil {
		return "", nil, err
	}
	var link tgLink
	if op == "/bind" {
		if uid != "" {
			return "", nil, nil
		}
		var codes map[string]tgCode
		if err := tgLoad(tx, tgCodesKey, &codes); err != nil {
			return "", nil, err
		}
		hash := identity.Hash(arg)
		code := codes[hash]
		if code.Expires <= now {
			return "", nil, nil
		}
		uid = code.Account
		ok, err := tgEnabled(tx, uid)
		if !ok || err != nil {
			return "", nil, err
		}
		if err = tgLoad(tx, tgAccountKey+uid, &link); err != nil || link.Chat != "" {
			return "", nil, err
		}
		delete(codes, hash)
		link.Chat, link.Generation, link.Pending, link.Login = chat, identity.Random(), nil, false
		if len(recipient) == 1 {
			link.Recipient = s.protectBotRecipient("telegram", uid, recipient[0])
		}
		if err = persist.Save(tx, tgCodesKey, codes); err != nil {
			return "", nil, err
		}
		if err = persist.Save(tx, tgAccountKey+uid, link); err != nil {
			return "", nil, err
		}
		if err = persist.Save(tx, tgChatKey+chat, uid); err != nil {
			return "", nil, err
		}
		return "绑定成功。发送 /help 查看个人命令。", nil, audit(tx, "portal:"+uid, "telegram_bind", uid)
	}
	ok, err := tgEnabled(tx, uid)
	if !ok || err != nil {
		return "", nil, err
	}
	if err = tgLoad(tx, tgAccountKey+uid, &link); err != nil || link.Chat != chat {
		return "", nil, err
	}
	switch op {
	case "/help", "/start":
		msg := "/account 账户余额\n/usage 本月订阅用量\n/expiry 订阅到期\n/rules 自助规则"
		if writes {
			msg += "\n/enable 编号 或 /disable 编号，需再次确认。"
		}
		return msg, nil, nil
	case "/account", "/usage", "/expiry":
		text, err := tgSummary(tx, uid, op, now)
		return text, nil, err
	case "/confirm":
		p := link.Pending
		if !writes || p == nil {
			return "", nil, nil
		}
		link.Pending = nil
		if err = persist.Save(tx, tgAccountKey+uid, link); err != nil {
			return "", nil, err
		}
		if p.Expires <= now || p.Generation != link.Generation || p.Command.Account != uid || !identity.Matches(p.Hash, identity.Hash(arg)) {
			return "", nil, nil
		}
		return "", p, nil
	default:
		text, err := tgRules(tx, uid, link, op, arg, now, writes)
		return text, nil, err
	}
}

func tgSummary(tx *sql.Tx, uid, op string, now int64) (string, error) {
	if op == "/account" {
		var cents int64
		err := tx.QueryRow("SELECT cents FROM commerce_accounts WHERE id=?", uid).Scan(&cents)
		return fmt.Sprintf("账户已启用，余额 %d.%02d 元。", cents/100, cents%100), err
	}
	rows, err := tx.Query("SELECT account,plan,service,expires FROM commerce_subscriptions WHERE ?='' OR account=? ORDER BY expires DESC", uid, uid)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var nearest int64
	var services []string
	for rows.Next() {
		var owner, plan, id string
		var expires int64
		if err = rows.Scan(&owner, &plan, &id, &expires); err != nil {
			return "", err
		}
		if owner == uid && expires > now {
			nearest = expires
			services = append(services, id)
		}
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	if nearest == 0 {
		return "暂无未到期订阅。", nil
	}
	if op == "/expiry" {
		return fmt.Sprintf("未到期订阅 %d 个，最近到期时间 %s UTC。", len(services), time.Unix(nearest, 0).UTC().Format(time.DateTime)), nil
	}
	cur, err := current(tx)
	if err != nil {
		return "", err
	}
	owned := map[string]bool{}
	for _, v := range cur.Catalog.Services {
		if v.Owner == "portal-"+uid && !v.Disabled {
			owned[v.ID] = true
		}
	}
	var up, down uint64
	count := 0
	for _, id := range services {
		if !owned[id] {
			continue
		}
		var rx, txBytes uint64
		if err = tx.QueryRow("SELECT IFNULL(SUM(rx),0),IFNULL(SUM(tx),0) FROM usage WHERE role='entry' AND service=? AND day>=date('now','start of month')", id).Scan(&rx, &txBytes); err != nil {
			return "", err
		}
		count++
		up += rx
		down += txBytes
	}
	return fmt.Sprintf("本月（UTC）已启用订阅 %d 个，入口已上报上传 %d B，下载 %d B。", count, up, down), nil
}
