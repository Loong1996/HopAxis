package control

import (
	"database/sql"
	"errors"
	"mime"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const discordLinksKey = "discord/links"

// One record per account, pending OR linked. User and Code are
// application-scoped digests, independent of federated login identities.
type discordLink struct {
	Profile    string `json:"profile,omitempty"`
	Refreshed  int64  `json:"refreshed,omitempty"`
	Login      bool   `json:"login,omitempty"`
	Generation string `json:"generation,omitempty"`
	Recipient  string `json:"recipient,omitempty"`
	User       string `json:"user,omitempty"`
	Tail       string `json:"tail,omitempty"`
	Code       string `json:"code,omitempty"`
	Expires    int64  `json:"expires,omitempty"`
}

func discordLinks(tx *sql.Tx, now int64) (map[string]discordLink, error) {
	links := map[string]discordLink{}
	if err := persist.Load(tx, discordLinksKey, &links); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if links == nil {
		return nil, errors.New("Discord 绑定数据无效")
	}
	for account, l := range links {
		if l.User == "" && l.Expires <= now {
			delete(links, account)
		}
	}
	return links, nil
}

type discordPortalRequest struct {
	Account  string `json:"account"`
	Action   string `json:"action"`
	Password string `json:"password"`
	Code     string `json:"code"`
}

func (b discordBot) portal(w http.ResponseWriter, r *http.Request) {
	var input discordPortalRequest
	var hash []byte
	if r.Method == http.MethodPost {
		if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
			write(w, nil, problem(415, "请求须使用 application/json"))
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := decode(r, &input); err != nil {
			write(w, nil, err)
			return
		}
		if input.Action != "issue" && input.Action != "unlink" && input.Action != "forget" {
			write(w, nil, problem(400, "无效的绑定操作"))
			return
		}
		id, digest, err := b.server.reauthenticate(r, input.Password)
		if err != nil {
			write(w, nil, err)
			return
		}
		if id != input.Account {
			write(w, nil, problem(401, "登录状态已变更"))
			return
		}
		hash = digest
	}
	result := map[string]any{"enabled": b.key != nil}
	err := b.server.db.Update(func(tx *sql.Tx) error {
		account := input.Account
		if r.Method == http.MethodGet {
			id, err := commercePrincipal(tx, r)
			if err != nil {
				return err
			}
			account = id
		} else {
			if err := checkAccount(tx, r, account, hash); err != nil {
				return err
			}
			if err := requireFactor(tx, account, input.Code); err != nil {
				return err
			}
		}
		now := time.Now().Unix()
		links, err := discordLinks(tx, now)
		if err != nil {
			return err
		}
		p, err := loadBotPolicy(tx)
		if err != nil {
			return err
		}
		mode := p.Discord
		result["enabled"] = b.key != nil && !mode.Paused
		result["personal"], result["writes"], result["login_available"] = mode.Personal, mode.Writes && b.server.botLimits("discord").Writes, mode.Login && b.server.botLimits("discord").Login
		switch input.Action {
		case "issue":
			if b.key == nil || mode.Paused {
				return problem(409, "Discord 机器人尚未启用")
			}
			if links[account].User != "" {
				return problem(409, "请先解除现有绑定")
			}
			code := identity.Random()
			links[account] = discordLink{Code: identity.Hash(b.app + "/code/" + code), Expires: now + 300}
			result["code"] = code
		case "forget":
			l := links[account]
			l.Profile = ""
			l.Refreshed = 0
			links[account] = l
		case "unlink":
			delete(links, account)
		}
		l := links[account]
		if l.Generation != "" {
			result["binding"] = identity.Hash(l.Generation)
		}
		result["profile"] = l.Profile
		result["refreshed"] = l.Refreshed
		result["login"] = l.Login
		result["account"], result["bound"], result["tail"], result["expires"] = account, l.User != "", l.Tail, l.Expires
		if b.key != nil {
			result["application_id"] = b.app
		}
		if input.Action == "" {
			return nil
		}
		if err = persist.Save(tx, discordLinksKey, links); err != nil {
			return err
		}
		return audit(tx, "portal:"+account, "discord_"+input.Action, account)
	})
	write(w, result, err)
}

func (b discordBot) accountCommand(tx *sql.Tx, in discordInteraction, user string, now int64) (string, error) {
	links, err := discordLinks(tx, now)
	if err != nil {
		return "", err
	}
	var account, redeem string
	bind := in.Data.Name == "bind"
	var digest string
	if bind {
		digest = identity.Hash(b.app + "/code/" + in.Data.Options[0].Value)
	}
	for id, l := range links {
		if l.User == user {
			account = id
		}
		if bind && l.User == "" && identity.Matches(l.Code, digest) {
			redeem = id
		}
	}
	if bind {
		if account != "" {
			return "此 Discord 已绑定，请先在原账户的用户中心解除。", nil
		}
		account = redeem
	}
	var enabled bool
	var sponsor sql.NullString
	if account != "" {
		err = tx.QueryRow("SELECT enabled,sponsor FROM commerce_accounts WHERE id=?", account).Scan(&enabled, &sponsor)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
	}
	if account == "" || account == "admin" || !enabled {
		if bind {
			return "绑定码无效、已使用或已过期，请到用户中心重新生成。", nil
		}
		return "HopAxis 机器人在线。请到用户中心检查账户及 Discord 绑定。", nil
	}
	switch in.Data.Name {
	case "bind":
		id := in.User.ID
		links[account] = discordLink{User: user, Tail: id[max(0, len(id)-4):], Generation: identity.Random(), Recipient: b.server.protectBotRecipient("discord", account, id)}
		if err = persist.Save(tx, discordLinksKey, links); err != nil {
			return "", err
		}
		return "绑定成功。使用 /traffic、/plan 或 /tickets 查询本人信息。", audit(tx, "portal:"+account, "discord_bind", account)
	case "status":
		return "HopAxis 机器人在线，已绑定的账户可用。", nil
	case "tickets":
		return discordTickets(tx, account)
	case "traffic", "plan":
		return discordPlans(tx, account, in.Data.Name == "traffic", now)
	default:
		return "不支持此命令。", nil
	}
}

// Copy only the display name delivered by the signed, private interaction.
// A portal client cannot supply an ID, a profile or a URL.
func (b discordBot) refreshProfile(tx *sql.Tx, in discordInteraction) (string, error) {
	p, e := loadBotPolicy(tx)
	if e != nil {
		return "", e
	}
	a, e := b.server.botIdentity(tx, "discord", in.User.ID, false, p)
	if e != nil {
		return "请核对本人绑定和个人服务权限。", nil
	}
	links, e := discordLinks(tx, time.Now().Unix())
	if e != nil {
		return "", e
	}
	l := links[a.Account]
	if l.Generation != a.Generation || l.User != a.Subject {
		return "请核对绑定。", nil
	}
	name := in.User.Display
	if name == "" {
		name = in.User.Username
	}
	if !bulletinPlain(name, 80, false) {
		return "未获得有效显示名。", nil
	}
	l.Profile = botText(name, 64)
	l.Refreshed = time.Now().Unix()
	links[a.Account] = l
	if e = persist.Save(tx, discordLinksKey, links); e != nil {
		return "", e
	}
	return "已授权将本次私聊显示名同步到本人门户。可在 Discord 绑定页清除。", audit(tx, a.label(), "discord_profile", a.Account)
}
