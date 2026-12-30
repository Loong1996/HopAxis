package control

import (
	"database/sql"
	"net/http"
	"net/url"
	"strings"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

// Use only inside the new-account transaction (including federated signup).
// Existing sign-ins and identity bindings cannot rewrite sponsorship.
func registrationSponsor(tx *sql.Tx, invite string) (*string, error) {
	if invite == "" {
		return nil, nil
	}
	id, e := inviteSponsor(tx, invite)
	if e != nil {
		return nil, e
	}
	return &id, nil
}

func validInviteLimit(n *int) bool { return n == nil || *n >= 0 && *n <= 64 }

func (m commissionMember) invitationQuota(p commissionPolicy) (int, int) {
	limit := 64
	if p.InviteLimit != nil {
		limit = *p.InviteLimit
	}
	if m.InviteLimit != nil {
		limit = *m.InviteLimit
	}
	used := 0
	for _, v := range m.Invites {
		if v.Active {
			used++
		}
	}
	return used, limit
}

// The submitted code must be a live code of this session. Build the URL
// from this request only, never an arbitrary link supplied by the client.
func (s *Server) inviteQR(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Account string `json:"account"`
		Invite  string `json:"invite"`
	}
	if e := portalJSON(w, r, &in); e != nil {
		write(w, nil, e)
		return
	}
	e := s.db.Update(func(tx *sql.Tx) error {
		actor, e := commercePrincipal(tx, r)
		if e != nil {
			return e
		}
		if actor != in.Account || supportMode(r) != nil {
			return problem(403, "仅限本人生成邀请二维码")
		}
		if !s.portalAuth.allow("invite-qr/"+actor, 30, time.Minute) {
			return problem(429, "生成次数过多，请稍后再试")
		}
		id, e := inviteSponsor(tx, in.Invite)
		if e != nil {
			return e
		}
		if id != actor {
			return problem(403, "仅可使用自己的邀请码")
		}
		return nil
	})
	if e != nil {
		write(w, nil, e)
		return
	}
	if r.Host == "" || len(r.Host) > 300 || strings.ContainsAny(r.Host, "/@?#\\") {
		write(w, nil, problem(400, "门户地址无效"))
		return
	}
	origin := &url.URL{Scheme: "https", Host: r.Host, Path: "/portal", Fragment: "invite=" + in.Invite}
	qr, e := qrcode.New(origin.String(), qrcode.Medium)
	if e != nil {
		write(w, nil, problem(422, "二维码生成失败"))
		return
	}
	write(w, map[string]any{"url": origin.String(), "matrix": qr.Bitmap()}, nil)
}
