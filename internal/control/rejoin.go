package control

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/time/rate"
)

// Only anonymous, bounded offers live here. The whole window (including
// temporary authority) is destroyed on logout, timeout, stop and restart.
type rejoinState struct {
	mu, kdf sync.Mutex
	w       *rejoinWindow
}
type rejoinWindow struct {
	id, owner, salt, key string
	expires              time.Time
	allow                []netip.Prefix
	blocked              int64
	pending              map[string]*rejoinOffer
	limits               map[string]*rate.Limiter
	global               *rate.Limiter
	closing              bool
}
type rejoinOffer struct {
	req      spec.Rejoin
	IP       string               `json:"ip"`
	Seen     time.Time            `json:"seen"`
	ID       string               `json:"id"`
	Name     string               `json:"name"`
	Address  string               `json:"address"`
	Channel  string               `json:"channel"`
	Ports    []spec.RecoveredPort `json:"ports"`
	Handle   string               `json:"handle"`
	Conflict string               `json:"conflict,omitempty"`
	member   recoveryIdentity
	proof    spec.RejoinProof
	grant    string
}
type recoveryInput struct {
	Password string           `json:"password"`
	OTP      string           `json:"otp,omitempty"`
	File     *recoveryArchive `json:"file,omitempty"`
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		m.HandleFunc("POST "+spec.RejoinPath, s.receiveRejoin)
		m.HandleFunc("POST /api/v2/node/escrow", s.syncEscrow)
		for path, fn := range map[string]func(*http.Request) (any, error){
			"GET /recovery/nodes": s.escrowStatus, "POST /recovery/export": s.exportRecovery, "POST /recovery/check": s.checkRecovery,
			"GET /recovery/status": s.rejoinStatus, "POST /recovery/open": s.openRejoin, "POST /recovery/verify": s.verifyRejoin, "POST /recovery/claim": s.claimRejoin,
			"POST /recovery/stop": func(r *http.Request) (any, error) { s.stopRecovery("manual " + remoteSource(r)); return nil, nil },
		} {
			s.adminRoute(m, path, func(r *http.Request) (any, error) {
				if r.TLS == nil || !s.primaryAdmin(r) {
					return nil, problem(403, "仅限主管理员 HTTPS 会话")
				}
				return fn(r)
			})
		}
	}, Run: func(ctx context.Context, s *Server) {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				s.rejoin.mu.Lock()
				s.expireWindow(now)
				s.rejoin.mu.Unlock()
			}
		}
	}})
}
func remoteSource(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip, e := netip.ParseAddr(host); e == nil {
		return ip.Unmap().String()
	}
	return ""
}
func (s *Server) stopRecovery(why string) {
	s.rejoin.mu.Lock()
	defer s.rejoin.mu.Unlock()
	s.closeWindow(why)
}
func (s *Server) closeWindow(why string) {
	if w := s.rejoin.w; w != nil {
		s.rejoin.w = nil
		_ = audit(s.db, "admin", "recovery_closed", why+" / rejected "+strconv.FormatInt(w.blocked, 10))
	}
}
func (s *Server) expireWindow(now time.Time) {
	w := s.rejoin.w
	if w == nil {
		return
	}
	if !now.Before(w.expires) {
		s.closeWindow("expired")
		return
	}
	for k, o := range w.pending {
		if now.Sub(o.Seen) > 90*time.Second {
			delete(w.pending, k)
		}
	}
	if w.closing && len(w.pending) == 0 {
		s.closeWindow("completed")
	}
}
func (s *Server) openRejoin(r *http.Request) (any, error) {
	var q struct {
		lifecycleApproval
		Minutes int      `json:"minutes"`
		Allow   []string `json:"allow"`
	}
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	if !slices.Contains([]int{5, 15, 30}, q.Minutes) || len(q.Allow) > 128 {
		return nil, problem(422, "请核对接收时长和来源")
	}
	w := &rejoinWindow{id: identity.Random(), owner: browserHash(r, cookieName), global: rate.NewLimiter(80, 160), limits: map[string]*rate.Limiter{}, pending: map[string]*rejoinOffer{}}
	for _, v := range q.Allow {
		p, e := netip.ParsePrefix(v)
		if e != nil {
			ip, err := netip.ParseAddr(v)
			if err != nil || ip.Zone() != "" {
				return nil, problem(422, "请填写有效的 IP 或 CIDR")
			}
			p = netip.PrefixFrom(ip.Unmap(), ip.Unmap().BitLen())
		}
		w.allow = append(w.allow, p.Masked())
	}
	e := s.approveLifecycle(r, q.lifecycleApproval, func(tx *sql.Tx) error {
		return audit(tx, "admin", "recovery_open", remoteSource(r)+" / "+strconv.Itoa(q.Minutes)+" min")
	}, func() {
		s.rejoin.mu.Lock()
		defer s.rejoin.mu.Unlock()
		s.closeWindow("replaced")
		w.expires = time.Now().Add(time.Duration(q.Minutes) * time.Minute)
		s.rejoin.w = w
	})
	if e != nil {
		return nil, e
	}
	return s.rejoinStatus(r)
}
func (s *Server) ownedWindow(r *http.Request) *rejoinWindow {
	s.expireWindow(time.Now())
	w := s.rejoin.w
	if w == nil || w.owner != browserHash(r, cookieName) {
		return nil
	}
	return w
}
func (s *Server) rejoinStatus(r *http.Request) (any, error) {
	s.rejoin.mu.Lock()
	defer s.rejoin.mu.Unlock()
	w := s.ownedWindow(r)
	if w == nil {
		return map[string]bool{"active": s.rejoin.w != nil, "other": s.rejoin.w != nil}, nil
	}
	list := []rejoinOffer{}
	for _, v := range w.pending {
		if v.ID != "" {
			list = append(list, *v)
		}
	}
	slices.SortFunc(list, func(a, b rejoinOffer) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return map[string]any{"active": true, "closing": w.closing, "expires": w.expires, "seconds": int(time.Until(w.expires).Seconds()), "allowed": len(w.allow), "blocked": w.blocked, "pending": len(w.pending) - len(list), "verified": w.key != "", "nodes": list}, nil
}
func (w *rejoinWindow) accept(ip string) bool {
	a, e := netip.ParseAddr(ip)
	if e != nil || len(w.allow) > 0 && !slices.ContainsFunc(w.allow, func(p netip.Prefix) bool { return p.Contains(a) }) || !w.global.Allow() {
		return false
	}
	l := w.limits[ip]
	if l == nil {
		if len(w.limits) >= 512 {
			for k, v := range w.limits {
				if v.Tokens() >= float64(v.Burst()) {
					delete(w.limits, k)
				}
			}
		}
		if len(w.limits) >= 512 {
			return false
		}
		l = rate.NewLimiter(10, 30)
		w.limits[ip] = l
	}
	return l.Allow()
}
func (s *Server) receiveRejoin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ip := remoteSource(r)
	s.rejoin.mu.Lock()
	win := s.rejoin.w
	if win == nil || !time.Now().Before(win.expires) || !win.accept(ip) {
		if win != nil {
			win.blocked++
		}
		s.rejoin.mu.Unlock()
		w.WriteHeader(404)
		return
	}
	s.rejoin.mu.Unlock()
	// Do not hold the window lock while reading an untrusted body.
	var req spec.Rejoin
	r.Body = http.MaxBytesReader(w, r.Body, 48<<10)
	e := decode(r, &req)
	s.rejoin.mu.Lock()
	if win != s.rejoin.w || !time.Now().Before(win.expires) {
		s.rejoin.mu.Unlock()
		w.WriteHeader(404)
		return
	}
	reply := spec.RejoinReply{Window: win.id, Expires: win.expires.Unix(), Pin: s.fingerprint}
	if e == nil && req.Window == "" && (req.Salt != "" || req.Proof != "" || req.Ticket != "" || win.closing) {
		e = rejectOffer
	}
	if e == nil && req.Window != "" {
		e = s.offer(win, ip, r, req, &reply)
	}
	if e != nil {
		win.blocked++
	}
	s.rejoin.mu.Unlock()
	if e != nil {
		w.WriteHeader(404)
		return
	}
	write(w, reply, nil)
}

var rejectOffer = errors.New("认领请求无效")

func (s *Server) offer(w *rejoinWindow, ip string, r *http.Request, q spec.Rejoin, out *spec.RejoinReply) error {
	if q.Window != w.id || !strings.HasPrefix(q.Ticket, "enc1.") || !strings.HasPrefix(q.Proof, "enc1.") || len(q.Salt) != 26 || len(q.Ticket) < 60 || len(q.Ticket) > 24<<10 || len(q.Proof) < 60 || len(q.Proof) > 36<<10 {
		return rejectOffer
	}
	h := identity.Hash(q.Ticket)
	prev := w.pending[h]
	if prev != nil && prev.IP == ip && q == prev.req {
		prev.Seen = time.Now().UTC()
		out.Grant = prev.grant
		return nil
	}
	if w.closing || len(w.pending) >= 256 && prev == nil {
		return rejectOffer
	}
	channel := "mTLS"
	if r.TLS == nil {
		channel = "TCP · SSH"
	}
	v := &rejoinOffer{req: q, IP: ip, Seen: time.Now().UTC(), Channel: channel, Handle: identity.Random()}
	if w.key != "" {
		if e := s.checkOffer(w, v); e != nil {
			return e
		}
	}
	w.pending[h] = v
	return nil
}
func (s *Server) checkOffer(w *rejoinWindow, o *rejoinOffer) error {
	if o.req.Salt != w.salt {
		return rejectOffer
	}
	var m recoveryIdentity
	box, e := identity.OpenMaterial(w.key, envelopeScope, o.req.Ticket)
	if e != nil || json.Unmarshal([]byte(box), &m) != nil || m.Node.ID == "" || m.Key == "" {
		return rejectOffer
	}
	scope := spec.RejoinScope(w.id, s.fingerprint)
	body, e := identity.OpenMaterial(m.Key, scope+"/offer", o.req.Proof)
	var p spec.RejoinProof
	if e != nil || json.Unmarshal([]byte(body), &p) != nil || len(p.Challenge) != 26 || !validPorts(p.Ports) {
		return rejectOffer
	}
	csr, e := x509.ParseCertificateRequest(p.CSR)
	if e != nil || csr.Subject.CommonName != m.Node.ID || csr.CheckSignature() != nil || !identity.VerifyProof(m.Pin, csr.RawSubjectPublicKeyInfo, p.Signature, []byte(scope+"/"+p.Challenge)) {
		return rejectOffer
	}
	o.ID = m.Node.ID
	o.Name = m.Node.Name
	o.Address = m.Node.Address
	o.member = m
	o.proof = p
	o.Ports = p.Ports
	for _, o2 := range w.pending {
		if o2 != o && o2.ID == o.ID && o2.req.Ticket != o.req.Ticket {
			o.Conflict = "节点 ID 重复"
			o2.Conflict = o.Conflict
		}
	}
	cur, e := current(s.db)
	if e != nil {
		return e
	}
	if _, ok := getNode(cur.Catalog, o.ID); !ok || !retryRejoin(s.db, o) {
		o.Conflict = conflict(cur.Catalog, m.Node, o.Conflict)
	}
	return nil
}

// Retry only an unacknowledged delivery to the identical private key
// with the identical original membership ticket. Never reclaim by ID alone.
func retryRejoin(db persist.DB, o *rejoinOffer) bool {
	var prev recoveryReceipt
	var cert string
	if persist.Load(db, escrowPrefix+o.ID, &prev) != nil || !identity.Matches(prev.Pending, identity.Hash(o.req.Ticket)) || db.QueryRow("SELECT cert FROM nodes WHERE id=?", o.ID).Scan(&cert) != nil {
		return false
	}
	c, e := parse(cert)
	return e == nil && identity.Fingerprint(c) == o.member.Pin
}
func conflict(c spec.Catalog, n spec.Node, reason string) string {
	for _, v := range c.Nodes {
		if v.ID == n.ID {
			return "节点 ID 已存在"
		}
		if n.Address != "" && v.Address == n.Address && (len(v.NAT) > 0 || len(n.NAT) > 0 || !planner.DisjointPools(n.Pool, v.Pool)) {
			return "业务地址已存在"
		}
	}
	return reason
}
func (s *Server) verifyRejoin(r *http.Request) (any, error) {
	var q recoveryInput
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	if len(q.Password) < 12 || len(q.Password) > 72 || !s.factorAttempt("recovery-unlock") || !s.rejoin.kdf.TryLock() {
		return nil, problem(429, "请核对密码或稍后重试")
	}
	defer s.rejoin.kdf.Unlock()
	s.rejoin.mu.Lock()
	w := s.ownedWindow(r)
	if w == nil || w.closing || w.key != "" {
		s.rejoin.mu.Unlock()
		return nil, problem(409, "接收已结束或已验证")
	}
	salts := map[string]int{}
	for _, v := range w.pending {
		salts[v.req.Salt]++
	}
	s.rejoin.mu.Unlock()
	var salt string
	if q.File != nil {
		salt = q.File.Salt
		if len(salt) != 26 || len(q.File.Body) > 4096 {
			return nil, problem(422, "请核对灾备包")
		}
	} else {
		for k, v := range salts {
			if v > salts[salt] {
				salt = k
			}
		}
	}
	if salt == "" {
		return nil, problem(409, "正在等待旧节点连接")
	}
	base := recoveryPasswordKey(q.Password, salt)
	var a recoveryAnchor
	if q.File != nil {
		var e error
		a, e = unpackRecovery(base, *q.File)
		if e != nil {
			return nil, e
		}
	}
	s.rejoin.mu.Lock()
	defer s.rejoin.mu.Unlock()
	if w != s.ownedWindow(r) || w.closing || w.key != "" {
		return nil, problem(409, "接收已结束")
	}
	if a.Secret != "" {
		step := matchedStep(a.Secret, q.OTP, time.Now())
		k := "recovery/otp/" + identity.Hash(a.Secret)
		var last int64
		e := persist.Load(s.db, k, &last)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		if step <= last {
			return nil, problem(403, "请使用原验证器的新动态码")
		}
		if e = persist.Save(s.db, k, step); e != nil {
			return nil, e
		}
	}
	w.salt = salt
	w.key = memberKey(base, a)
	count := 0
	for _, v := range w.pending {
		if s.checkOffer(w, v) == nil {
			count++
		}
	}
	if count == 0 && q.File == nil {
		w.key = ""
		w.salt = ""
		_ = audit(s.db, "admin", "recovery_denied", remoteSource(r))
		return nil, problem(403, "请核对原管理员密码。原面板启用两步验证时还需要对应灾备包和动态码。")
	}
	for k, v := range w.pending {
		if v.ID == "" {
			delete(w.pending, k)
			w.blocked++
		}
	}
	return nil, audit(s.db, "admin", "recovery_verified", remoteSource(r))
}
func (s *Server) claimRejoin(r *http.Request) (any, error) {
	var q struct {
		Handles []string `json:"handles"`
	}
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rejoin.mu.Lock()
	defer s.rejoin.mu.Unlock()
	w := s.ownedWindow(r)
	if w == nil || w.closing || w.key == "" || len(q.Handles) < 1 || len(q.Handles) > 256 || !time.Now().Before(s.sessions[w.owner]) {
		return nil, problem(409, "接收已结束或未验证")
	}
	if err := s.checkVerification(w.owner, true); err != nil {
		return nil, err
	}
	selected := map[string]*rejoinOffer{}
	for _, o := range w.pending {
		if slices.Contains(q.Handles, o.Handle) && o.ID != "" && o.Conflict == "" {
			selected[o.Handle] = o
		}
	}
	if len(selected) != len(q.Handles) {
		return nil, problem(409, "节点已变化或存在冲突，请刷新")
	}
	grants := map[string]string{}
	e := s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		d, e := active(tx)
		if e != nil {
			return e
		}
		if d.Job.ID != "" {
			return problem(409, "请先完成当前作业或核对节点数量")
		}
		resume := map[string]bool{}
		next := cur
		next.Catalog.Nodes = slices.Clone(cur.Catalog.Nodes)
		job := spec.Job{ID: identity.Random(), Actor: "admin", Status: "pending", CreatedAt: time.Now().UTC()}
		for _, h := range q.Handles {
			o := selected[h]
			n := o.member.Node
			if _, exists := getNode(cur.Catalog, o.ID); exists && retryRejoin(tx, o) {
				resume[o.ID] = true
				continue
			}
			if len(next.Catalog.Nodes) >= 1000 {
				return problem(409, "已达到节点上限")
			}
			if msg := conflict(next.Catalog, n, ""); msg != "" {
				return problem(409, msg)
			}
			if _, e = planner.Build(spec.Catalog{Nodes: []spec.Node{n}}, spec.Plan{}); e != nil {
				return problem(422, "节点资料需要在原机重新核对")
			}
			next.Catalog.Nodes = append(next.Catalog.Nodes, n)
			job.Changes = append(job.Changes, "认领旧节点 "+o.ID+" · 保留本机配置")
		}
		if len(job.Changes) > 0 {
			row, e := tx.Exec("INSERT INTO jobs(id,body) VALUES(?,?)", job.ID, "{}")
			if e != nil {
				return e
			}
			job.Revision, e = row.LastInsertId()
			if e != nil {
				return e
			}
			next.Revision = job.Revision
			next.Plan.Changes = job.Changes
			next.Plan.Order = nil
			dep := deployment{Job: job, Previous: cur, Next: next}
			if e = dep.advance(tx); e != nil {
				return e
			}
		}
		for _, o := range selected {
			var cert string
			if resume[o.ID] {
				if e = tx.QueryRow("SELECT cert FROM nodes WHERE id=?", o.ID).Scan(&cert); e != nil {
					return e
				}
			} else {
				cert, e = s.auth.Root.Client(o.ID, o.proof.CSR)
				if e != nil {
					return e
				}
				if _, e = tx.Exec("INSERT INTO nodes(id,token,expires,cert) VALUES(?,'',0,?)", o.ID, cert); e != nil {
					return e
				}
				if e = persist.Save(tx, escrowPrefix+o.ID, recoveryReceipt{Pending: identity.Hash(o.req.Ticket)}); e != nil {
					return e
				}
			}
			v, _ := json.Marshal(spec.RejoinGrant{Cert: cert, Challenge: o.proof.Challenge})
			grants[o.Handle], e = identity.SealMaterial(o.member.Key, spec.RejoinScope(w.id, s.fingerprint)+"/grant", string(v))
			if e != nil {
				return e
			}
			if e = audit(tx, "admin", "recovery_claim", o.ID+" "+o.IP+" by "+remoteSource(r)); e != nil {
				return e
			}
		}
		if !time.Now().Before(w.expires) {
			return problem(409, "接收已到期")
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	for h, o := range w.pending {
		if g := grants[o.Handle]; g != "" {
			o.grant = g
			o.Seen = time.Now().UTC()
		} else {
			delete(w.pending, h)
		}
	}
	w.key = ""
	w.closing = true
	w.expires = beforeExpiry(w.expires, time.Now().Add(85*time.Second))
	return nil, nil
}
func beforeExpiry(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
