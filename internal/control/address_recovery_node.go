package control

import (
	"database/sql"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/hostguard"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

func (p *addressPolicy) bound(a addressAdapter) bool {
	if a.Executor != "" {
		return p.ExecutorKey != "" && a.Executor == p.Rule.Executor && a.Permit != ""
	}
	return p.Rule.Executor == "" && p.Token != ""
}

func executorReady(db persist.DB, id string) (string, error) {
	st, e := status(db, id)
	if e != nil || !st.Enrolled || !st.Online || st.Error != "" || st.Diverged || !slices.Contains(st.Drivers, hostguard.Recovery) {
		return "", problem(409, "执行节点离线、缺少本机换址许可或许可已使用")
	}
	return streamPeerID(db, id)
}

func guardHostOperation(db persist.DB, ids ...string) error {
	book, e := powerLoad(db)
	if e != nil {
		return e
	}
	for _, id := range ids {
		if p := book[id]; p != nil && (p.Enabled || p.awaitingRecovery()) {
			return problem(409, "请先解除关机授权或核实上次电源操作")
		}
	}
	return nil
}

func (s *Server) recoveryReceipt(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 {
		write(w, nil, problem(403, "需要已验证的执行节点证书"))
		return
	}
	peer := r.TLS.VerifiedChains[0][0]
	var q hostguard.Poll
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if e := decode(r, &q); e != nil {
		write(w, nil, e)
		return
	}
	s.apps.gate.RLock()
	defer s.apps.gate.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	var out hostguard.Claim
	err := s.db.Update(func(tx *sql.Tx) error {
		now := time.Now().UTC()
		if !s.appEnabled("observe") || !now.Before(peer.NotAfter) || now.Before(peer.NotBefore) || authorized(tx, peer) != nil {
			return problem(403, "执行节点的身份授权已失效")
		}
		var e error
		out, e = claimAddress(tx, peer.Subject.CommonName, identity.Fingerprint(peer), q, now)
		return e
	})
	write(w, out, err)
}

func claimAddress(tx *sql.Tx, id, fp string, q hostguard.Poll, now time.Time) (out hostguard.Claim, err error) {
	book, e := recoveryPolicies(tx)
	if e != nil {
		return out, e
	}
	adapters, e := addressProviders(tx)
	if e != nil {
		return out, problem(409, "控制器授权不可用")
	}
	p, a := book[q.Node], adapters[q.Node]
	if p == nil || a.Executor != id || q.Permit == "" || q.Permit != a.Permit || p.Adapter != memberHash(a) || p.Rule.Executor != id || p.ExecutorKey != fp || p.Rule.Node != q.Node {
		return out, problem(403, "未授权此执行节点")
	}
	order := hostguard.Order{Operation: "replace_public_ip", Instance: a.Instance, Previous: p.Previous, RequestID: p.Request}
	action := "address_claimed"
	if q.Result != nil {
		ans := *q.Result
		if p.ClaimedAt == 0 || ans.RequestID == "" || ans.RequestID != p.Request {
			return out, problem(409, "换址回执与申请不符")
		}
		out.Received = p.Request
		if p.Received || p.Phase != "claimed" && p.Phase != "unknown" {
			return out, nil
		}
		if !ans.Valid(order) {
			return hostguard.Claim{}, problem(422, "无效的换址结果")
		}
		p.Received = true
		if p.Phase == "unknown" || now.Unix() >= p.ClaimedAt+60 || p.Rule.Mode != "auto" {
			p.Replacement = ans.Address
			p.Charged = ans.Charged
			p.mark("unknown", "回执到达时已停止或超时，请人工核实费用和地址", now.Unix())
		} else {
			p.response(addressAnswer(ans), now.Unix())
			if p.Phase == "rejected" {
				p.Rule.Mode = "off"
				p.Reason = "供应商拒绝本次申请，需重新授权"
			}
		}
		action = "address_result_" + p.Phase
	} else {
		if p.Phase != "queued" || p.Rule.Mode != "auto" || p.Request == "" || p.ClaimedAt != 0 || now.Unix() < p.Trigger || now.Unix() >= p.Trigger+120 {
			return out, nil
		}
		if key, err := executorReady(tx, id); err != nil || key != fp {
			return out, problem(409, "执行节点身份或本机授权已变更")
		}
		if e = guardHostOperation(tx, id, q.Node); e != nil {
			return out, e
		}
		_, st, e := p.approved(tx, now)
		if e != nil {
			return out, e
		}
		pub, _ := interfaceIPs(st.Resources)
		if !slices.Contains(pub, netip.MustParseAddr(p.Previous)) {
			return out, problem(409, "旧地址已变动，拒绝领取")
		}
		deployment, e := active(tx)
		if e != nil {
			return out, e
		}
		if deployment.Job.ID != "" {
			return out, problem(409, "正在部署线路，暂缓领取")
		}
		pending, e := pendingMaintenance(tx)
		if e != nil {
			return out, e
		}
		if pending[id] || pending[q.Node] {
			return out, problem(409, "维护中的节点不能执行换址")
		}
		p.ClaimedAt = now.Unix()
		p.mark("claimed", "执行节点已领取，等待本机适配器回执", now.Unix())
		out = hostguard.Claim{Node: q.Node, Executor: id, Permit: q.Permit, Order: &order, Expires: now.Unix() + 20}
	}
	p.Version++
	if e = persist.Save(tx, addressGuardKey, book); e != nil {
		return hostguard.Claim{}, e
	}
	return out, audit(tx, id, action, q.Node+"/"+p.Request)
}
