package control

import (
	"database/sql"
	"net"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

const panelTrialDuration = 3 * time.Minute

type panelPreview struct {
	session, token   string
	expires          time.Time
	revision, policy int64
	trial            panelTrial
	pair             identity.Pair
}

func (p *PanelSession) clearPreview() {
	if p.cleanup != nil {
		p.cleanup.Stop()
		p.cleanup = nil
	}
	p.preview = nil
}

func (p *PanelSession) panelStatus(r *http.Request) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, e := p.certificate()
	if e != nil {
		return nil, e
	}
	factor, e := readAdminFactor(p.s.db)
	if e != nil {
		return nil, e
	}
	out := map[string]any{"origin": p.s.options.Advertise, "port": p.port, "certificate": panelInfo(c), "origins": p.host.origins(p.s.panelAccess()), "ports": p.host.ports(p.s.panelAccess()), "otp": factor.Mode == "enabled"}
	if p.trial != nil {
		out["trial"] = p.trial.id
		out["deadline"] = p.trial.deadline
		out["matched"] = samePanelHost(r.Host, p.trial.next.Origin)
		out["previous"] = p.host.saved.Origin
		if p.host.saved.Origin == "" {
			out["previous"] = p.host.base.Advertise
		}
	}
	return out, nil
}

func (p *PanelSession) review(r *http.Request) (any, error) {
	var q panelChange
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	if p.trial != nil {
		return nil, problem(409, "请先确认或撤销试用")
	}
	session := browserHash(r, cookieName)
	if !p.s.factorAttempt("panel-preview:" + session) {
		return nil, problem(429, "预览次数过多，请稍后再试")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clearPreview()
	next, cert, err := p.propose(q)
	if err != nil {
		return nil, err
	}
	cur, err := current(p.s.db)
	if err != nil {
		return nil, err
	}
	info := panelInfo(cert)
	if info.Pin != p.s.fingerprint && len(cur.Catalog.Nodes) > 0 {
		return nil, problem(409, "已有节点固定控制器公钥，请沿用原私钥签发证书")
	}
	factor, err := readAdminFactor(p.s.db)
	if err != nil {
		return nil, err
	}
	old, err := p.certificate()
	if err != nil {
		return nil, err
	}
	token := identity.Random()
	expires := time.Now().Add(3 * time.Minute)
	p.preview = &panelPreview{
		session: session, token: token, expires: expires, revision: cur.Revision, policy: p.s.panelPolicyRevision(),
		trial: panelTrial{next: next, pin: info.Pin, digest: info.Digest, id: identity.Random()},
		pair:  identity.Pair{Cert: q.Certificate, Key: q.Key},
	}
	p.cleanup = time.AfterFunc(time.Until(expires), func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.preview != nil && p.preview.token == token {
			p.preview = nil
		}
	})
	return map[string]any{"origin": next.Origin, "port": next.Port, "certificate": info, "current": panelInfo(old), "expires": expires, "otp": factor.Mode == "enabled", "ticket": token, "nodes": len(cur.Catalog.Nodes), "seconds": int(panelTrialDuration.Seconds())}, nil
}

func (p *PanelSession) apply(r *http.Request) (any, error) {
	var q struct {
		lifecycleApproval
		Ticket string `json:"ticket"`
		NewPin string `json:"new_pin"`
	}
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	tk := p.preview
	if tk == nil || !identity.Matches(q.Ticket, tk.token) || tk.session != browserHash(r, cookieName) || !time.Now().Before(tk.expires) {
		return nil, problem(409, "预览已过期或会话不符，请重新核对")
	}
	t := tk.trial
	s := p.s
	if t.pin != s.Fingerprint() && q.NewPin != t.pin {
		return nil, problem(422, "请单独确认控制器公钥变更")
	}
	d := &s.database
	d.mu.Lock()
	defer d.mu.Unlock()
	if e := p.available(); e != nil {
		return nil, e
	}
	h := p.host
	err := s.approveLifecycle(r, q.lifecycleApproval, func(tx *sql.Tx) error {
		if !time.Now().Before(tk.expires) || !h.allowed(t.next, s.panelAccess()) || tk.policy != s.panelPolicyRevision() {
			return problem(409, "预览或本机授权已变更")
		}
		if e := s.panelReady(tx, tk.revision); e != nil {
			return e
		}
		if t.pin != s.Fingerprint() {
			cur, e := current(tx)
			if e != nil {
				return e
			}
			if len(cur.Catalog.Nodes) > 0 {
				return problem(409, "已有节点，不能更换固定公钥")
			}
		}
		t.next.Grant = ""
		if !h.allowed(t.next) {
			seal, e := identity.SealMaterial(s.auth.Root.Key, "panel/local-binding/v1", panelGrantContent(t.next))
			if e != nil {
				return e
			}
			t.next.Grant = seal
		}
		return audit(tx, "admin", "panel_approved", t.next.Origin+" / "+t.digest)
	})
	if err != nil {
		return nil, err
	}
	p.clearPreview()
	if t.next.Port != p.port {
		h.reserved, err = net.Listen("tcp", h.bind(t.next.Port))
		if err != nil {
			return nil, problem(409, "新端口无法监听，原入口保持运行，请检查本机授权和端口占用")
		}
	}
	if tk.pair.Cert != "" {
		if err = h.stageUpload(t.next.Upload, tk.pair); err != nil {
			h.Close()
			h.cleanUpload(t.next.Upload)
			return nil, problem(409, "证书保存失败，请检查 panel-tls 权限和可用空间")
		}
	}
	t.deadline = time.Now().Add(panelTrialDuration)
	h.trial = &t
	p.restart()
	return map[string]any{"origin": t.next.Origin, "deadline": t.deadline}, nil
}

func (p *PanelSession) decide(r *http.Request) (any, error) {
	var q struct {
		lifecycleApproval
		Trial string `json:"trial"`
		Keep  bool   `json:"keep"`
	}
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	t := p.trial
	if t == nil || t.id != q.Trial || !time.Now().Before(t.deadline) {
		return nil, problem(409, "试用已结束，请重新登录")
	}
	if q.Keep && !samePanelHost(r.Host, t.next.Origin) {
		return nil, problem(409, "请从新管理地址登录并确认")
	}
	s := p.s
	d := &s.database
	d.mu.Lock()
	defer d.mu.Unlock()
	if e := p.available(); e != nil {
		return nil, e
	}
	action := "panel_reverted"
	if q.Keep {
		action = "panel_confirm"
	}
	err := s.approveLifecycle(r, q.lifecycleApproval, func(tx *sql.Tx) error {
		if !time.Now().Before(t.deadline) || !p.host.allowed(t.next, s.panelAccess()) || !s.verifyPanelGrant(t.next) {
			return problem(409, "授权已过期")
		}
		if q.Keep && t.next.Self != "" {
			// Signatures and the key match were verified during trial startup.
			// Only the leaf changes, retaining all old names and the same key.
			c := s.auth
			c.Server.Cert = t.next.Self
			if e := persist.Save(tx, "auth", c); e != nil {
				return e
			}
		}
		return audit(tx, "admin", action, t.next.Origin+" / "+t.digest)
	})
	if err != nil {
		return nil, err
	}
	if q.Keep {
		if err = p.host.save(t.next); err != nil {
			if t.next.Self != "" {
				if e := persist.Save(s.db, "auth", s.auth); e != nil {
					return nil, problem(500, "入口保存失败，原证书写回失败，请立即检查主库存储。原地址和公钥仍可用")
				}
			}
			return nil, problem(409, "保存失败，请检查数据目录权限，超时后自动撤销")
		}
	}
	p.host.Close()
	p.restart()
	return map[string]bool{"kept": q.Keep, "relogin": true}, nil
}
