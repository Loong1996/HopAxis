package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

func (s *Server) registration(id string, revoke bool) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token, expiry := identity.Random(), time.Now().UTC().Add(10*time.Minute)
	e := s.db.Update(func(tx *sql.Tx) error {
		cur, err := current(tx)
		if err != nil {
			return err
		}
		if _, ok := getNode(cur.Catalog, id); !ok {
			return problem(404, "未找到节点")
		}
		if err := requireNoSSH(tx, id); err != nil {
			return err
		}
		if revoke {
			if _, err = tx.Exec("UPDATE maintenance SET request=NULL,status='revoked' WHERE node=? AND status='pending'", id); err != nil {
				return err
			}
			if err = s.revokeHealth(tx, id); err != nil {
				return err
			}
			if err = revokeIngress(tx, id); err != nil {
				return err
			}
			if err = s.revokeManagementRelays(tx, id); err != nil {
				return err
			}
			if _, err = tx.Exec("DELETE FROM nodes WHERE id=?", id); err != nil {
				return err
			}
			if err = persist.Save(tx, escrowPrefix+id, recoveryReceipt{}); err != nil {
				return err
			}
			persist.Notify(tx, "identity", id)
			return audit(tx, "admin", "revoke", id)
		}
		n, err := status(tx, id)
		if err != nil {
			return err
		}
		if n.Enrolled {
			return problem(409, "该节点已登记，请核实原设备并先撤销旧身份")
		}
		if _, err = tx.Exec("INSERT INTO nodes(id,token,expires) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET token=excluded.token,expires=excluded.expires", id, identity.Hash(token), expiry.Unix()); err != nil {
			return err
		}
		return audit(tx, "admin", "enroll_token", id)
	})
	if revoke {
		return map[string]any{"ok": e == nil}, e
	}
	return map[string]any{"token": token, "expires_at": expiry, "fingerprint": s.fingerprint}, e
}

// Certs are bound to both an inventory ID and the exact locally generated key.
// A dropped registration response may be retried only by the same signing key.
func (s *Server) enroll(req spec.Enrollment) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var issued string
	fail := problem(403, "登记凭据无效或已过期")
	if len(req.CSR) > 4096 || req.Token == "" {
		return "", fail
	}
	err := s.db.Update(func(tx *sql.Tx) error {
		var digest, cert string
		var expires int64
		err := tx.QueryRow("SELECT token,expires,cert FROM nodes WHERE id=?", req.ID).Scan(&digest, &expires, &cert)
		if errors.Is(err, sql.ErrNoRows) && req.Address != "" {
			issued, err = s.discover(tx, req)
			return err
		}
		if err != nil || !identity.Matches(digest, identity.Hash(req.Token)) || expires <= time.Now().Unix() {
			return fail
		}
		if cert != "" {
			csr, e := x509.ParseCertificateRequest(req.CSR)
			if e != nil || csr.CheckSignature() != nil {
				return fail
			}
			leaf, e := parse(cert)
			if e != nil || !identity.Matches(identity.Fingerprint(leaf), identity.Hash(string(csr.RawSubjectPublicKeyInfo))) {
				return fail
			}
			issued = cert
			return nil
		}
		issued, err = s.auth.Root.Client(req.ID, req.CSR)
		if err != nil {
			return fail
		}
		if _, err = tx.Exec("UPDATE nodes SET cert=? WHERE id=?", issued, req.ID); err != nil {
			return err
		}
		if err := bindSSHKey(tx, req.ID, digest, issued); err != nil {
			return err
		}
		return audit(tx, req.ID, "enrolled", req.ID)
	})
	return issued, err
}
func parse(cert string) (*x509.Certificate, error) {
	b, _ := pem.Decode([]byte(cert))
	if b == nil {
		return nil, errors.New("无有效证书")
	}
	return x509.ParseCertificate(b.Bytes)
}
func authorized(tx persist.DB, peer *x509.Certificate) error {
	var cert string
	e := tx.QueryRow("SELECT cert FROM nodes WHERE id=?", peer.Subject.CommonName).Scan(&cert)
	if e == nil && cert != "" {
		if c, e := parse(cert); e == nil && identity.Matches(identity.Fingerprint(c), identity.Fingerprint(peer)) {
			return nil
		}
	}
	return problem(403, "节点身份已撤销或未登记")
}

func (s *Server) renew(peer *x509.Certificate, csr []byte) (string, error) {
	var cert string
	err := s.db.Update(func(tx *sql.Tx) error {
		if e := authorized(tx, peer); e != nil {
			return e
		}
		req, e := x509.ParseCertificateRequest(csr)
		if e != nil || !identity.Matches(identity.Fingerprint(peer), identity.Hash(string(req.RawSubjectPublicKeyInfo))) {
			return problem(400, "密钥无效")
		}
		id := peer.Subject.CommonName
		cert, e = s.auth.Root.Client(id, csr)
		if e != nil {
			return e
		}
		if _, e = tx.Exec("UPDATE nodes SET cert=? WHERE id=?", cert, id); e != nil {
			return e
		}
		persist.Notify(tx, "identity", id)
		return audit(tx, id, "renew", id)
	})
	return cert, err
}
func saveBatch(tx *sql.Tx, id string, b spec.Batch) error {
	_, err := recordUsageBatch(tx, id, b)
	return err
}

func vendorGrantKey(front, pool string) string {
	return "vendor-meter/" + identity.Hash(front+"/"+pool)
}

// A replay is acknowledged but must not advance live account totals twice.
func recordUsageBatch(tx *sql.Tx, id string, b spec.Batch) (bool, error) {
	if len(b.ID) < 8 || len(b.ID) > 96 || len(b.Usage) > 20000 {
		return false, problem(400, "统计批次格式错误")
	}
	data, err := json.Marshal(b)
	if err != nil {
		return false, err
	}
	digest := identity.Hash(string(data))
	res, e := tx.Exec("INSERT OR IGNORE INTO batches VALUES(?,?,?,?)", id, b.ID, digest, time.Now().Unix())
	if e != nil {
		return false, e
	}
	n, e := res.RowsAffected()
	if e != nil {
		return false, e
	}
	if n == 0 {
		var prev string
		if e = tx.QueryRow("SELECT digest FROM batches WHERE node=? AND id=?", id, b.ID).Scan(&prev); e != nil {
			return false, e
		}
		if prev != digest {
			return false, problem(409, "重复批次内容冲突")
		}
		return false, nil
	}
	checked := map[string]bool{}
	for _, u := range b.Usage {
		if strings.HasPrefix(u.ListenerID, spec.VendorMeterPrefix+"@") {
			key := vendorGrantKey(id, strings.TrimPrefix(u.ListenerID, spec.VendorMeterPrefix))
			if !checked[key] {
				var authorized bool
				if e := persist.Load(tx, key, &authorized); e != nil && !errors.Is(e, sql.ErrNoRows) {
					return false, e
				}
				if !authorized {
					return false, problem(400, "前置未获授权上报此商家池")
				}
				checked[key] = true
			}
			if u.Role != "transit" || u.ServiceID != "" {
				return false, problem(400, "商家池流量不能作为入口或主机用量")
			}
		}
		_, e := time.Parse(time.DateOnly, u.Day)
		if e != nil || u.NodeID != id || len(u.ServiceID) > 80 || len(u.ListenerID) > 256 || u.RX > 1<<60 || u.TX > 1<<60 ||
			(u.Role != "host" && u.Role != "entry" && u.Role != "transit") {
			return false, problem(400, "统计记录无效")
		}
		if _, e = tx.Exec(`INSERT INTO usage VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(day,node,role,service,listener)
  DO UPDATE SET rx=rx+excluded.rx,tx=tx+excluded.tx,incomplete=max(incomplete,excluded.incomplete)`, u.Day, id, u.Role, u.ServiceID, u.ListenerID, u.RX, u.TX, u.Incomplete); e != nil {
			return false, e
		}
	}
	return true, nil
}
func (s *Server) exchange(peer *x509.Certificate, r spec.Report) (spec.Reply, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureCommunication(); err != nil {
		return spec.Reply{}, err
	}
	reply, err := s.exchangeLocked(peer, r, nil)
	if err == nil {
		delete(s.traffic.nodes, peer.Subject.CommonName)
	}
	return reply, err
}

func (s *Server) exchangeLocked(peer *x509.Certificate, r spec.Report, pulse *spec.Pulse) (spec.Reply, error) {
	var reply spec.Reply
	id := peer.Subject.CommonName
	if len(r.AccessDigest) > 64 || id != r.Status.ID || len(r.Status.Error) > 4096 || len(r.Status.MeterError) > 4096 || len(r.Operation) > 80 || len(r.Status.Drivers) > spec.MaxNodeCapabilities || len(r.Status.Interfaces) > 1024 || len(r.Status.Version) > 128 {
		return reply, problem(400, "节点上报格式错误")
	}
	if u := r.Status.Update; u != nil && (!slices.Contains(r.Status.Drivers, "updates-v1") ||
		u.Previous != "" && (!updatecenter.ValidVersion(u.Previous) || u.Previous == r.Status.Version && !u.Busy)) {
		return reply, problem(400, "无效的受管版本记录")
	}
	if !r.Status.ValidGOSTWGGrants() {
		return reply, problem(400, "GOST WireGuard 授权摘要无效")
	}
	var accountCacheTouched, diverged, fresh, flowCurrent bool
	var relayUpdate *managementCacheEntry
	e := s.db.Update(func(tx *sql.Tx) error {
		if e := authorized(tx, peer); e != nil {
			return e
		}
		now := time.Now().UTC()
		st := r.Status
		for _, v := range append(st.Drivers, st.Interfaces...) {
			if len(v) > 64 {
				return problem(400, "无效节点设备名")
			}
		}
		st.LastSeen = &now
		a, dynamic, e := heartbeatAssignment(tx, id, r.Applied)
		if e != nil {
			return e
		}
		st.Diverged = r.Applied > a.Generation || (r.Applied == a.Generation && r.Operation != a.Operation)
		if pulse != nil && pulse.Reconcile && pulse.Configuration != "" && !st.Diverged && a.Generation == r.Applied && a.Generation > 0 {
			full, err := read[spec.Assignment](tx, "SELECT body FROM assignments WHERE id=?", id)
			if err != nil {
				return err
			}
			// The stored Stream assignment deliberately contains references
			// only. Reconstruct what was actually delivered to this authenticated
			// peer before comparing it with its live configuration. Never drop
			// the material from the comparison or save it back to assignments.
			if err = s.issueStreamMaterial(tx, &full, identity.Fingerprint(peer)); err != nil {
				var denied *fail
				if !errors.As(err, &denied) || denied.code != 409 {
					return err
				}
				st.Diverged = true
			} else {
				st.Diverged = spec.ConfigurationDigest(full) != pulse.Configuration
			}
		}
		diverged = st.Diverged
		if st.Diverged {
			st.Error = "控制器与节点版本分歧，暂停下发和用量确认，请核对控制器备份与节点"
		}
		b, err := json.Marshal(storedNodeStatus{NodeStatus: &st, Channel: st.ViaWSS})
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE nodes SET status=?, token='', expires=0 WHERE id=?", b, id); err != nil {
			return err
		}
		if st.Diverged {
			// An older or unrelated snapshot cannot consume the node's only
			// durable copy of its usage, maintenance and plugin receipts.
			// Keep liveness visible while protecting the original outbox.
			reply.Diverged = true
			return nil
		}
		if r.Batch != nil {
			if fresh, err = recordUsageBatch(tx, id, *r.Batch); err != nil {
				return err
			}
			reply.Ack = r.Batch.ID
		}
		catalog, err := s.heartbeatCatalog(tx)
		if err != nil {
			return err
		}
		reply.Interfaces = slices.Clone(catalog.interfaces[id])
		if pulse != nil && pulse.Traffic != nil {
			if err := persist.Save(tx, communicationMeter+id, pulse.Traffic); err != nil {
				return err
			}
		}
		d, err := loadDeployment(tx, &s.inflight)
		if err != nil {
			return err
		}
		if d.Job.ID != "" && d.Job.Nodes[d.Job.Completed] == id && a.Generation > 0 {
			reason, err := targetRestoreConflict(tx, d)
			if err == nil && reason == "" {
				reason = ixConflict(tx, d)
			}
			if err == nil && reason == "" {
				reason, err = addressSyncConflict(tx, d, now)
			}
			if err == nil && reason == "" {
				reason, err = gostWGConflict(tx, d, id)
			}
			if err != nil {
				return err
			}
			switch {
			case reason != "" || d.expired(time.Now()):
				// A delayed acknowledgement must never settle an expired purchase.
				// Compensate even when the Node applied before losing connectivity.
				if reason == "" {
					reason = d.deadlineMessage()
				}
				d.rollback(reason)
				if err = d.advance(tx); err != nil {
					return err
				}
				a, err = read[spec.Assignment](tx, "SELECT body FROM assignments WHERE id=?", id)
				if err != nil {
					return err
				}
			case a.Generation == r.Applied && r.Status.Error == "":
				d.Job.Completed++
				if err = d.advance(tx); err != nil {
					return err
				}
			case r.Rejected == a.Generation && d.Job.Status == "pending":
				d.rollback(fmt.Sprintf("%s 应用失败，%s", id, strings.TrimSpace(r.Status.Error)))
				if err = d.advance(tx); err != nil {
					return err
				}
				a, err = read[spec.Assignment](tx, "SELECT body FROM assignments WHERE id=?", id)
				if err != nil {
					return err
				}
			}
		}
		if a.Generation > r.Applied {
			ok, err := canReplayGOSTWG(tx, id, a, d)
			if err != nil {
				return err
			}
			if ok && canReplay24(a, st.Drivers) && (!s.traffic.config.offline(id).Restricted() || slices.Contains(st.Drivers, spec.ContinuityFeature) || len(a.Listeners) == 0) {
				if slices.ContainsFunc(a.Listeners, func(l spec.Listener) bool { return l.Stream != nil }) {
					if !slices.Contains(st.Drivers, spec.StreamFeature) {
						return problem(409, "请核对授权的 Nginx 运行时")
					}
					if err = s.issueStreamMaterial(tx, &a, identity.Fingerprint(peer)); err != nil {
						return err
					}
				}
				reply.Target = &a
			}
		}
		flowCurrent = a.Generation == r.Applied && r.Operation == a.Operation && r.Status.Error == ""
		reply.Features = []string{spec.ExtendedCapabilities, "limits-v1", "maint-v1", spec.UpdateStateFeature, spec.PluginFeature, spec.NICLimitFeature, spec.PluginBBRFeature}
		for _, feature := range []string{spec.PluginBBRAdvanced, spec.EntryGateFeature, spec.SharedFeature, spec.AccountSessionFeature, spec.BonusFeature, spec.FilterFeature, spec.ResponseFilterFeature, spec.SelfTargetFeature} {
			if slices.Contains(st.Drivers, feature) {
				reply.Features = append(reply.Features, feature)
			}
		}
		if slices.Contains(st.Drivers, spec.SecureFeature) {
			if choice, ok := s.links.policy[id]; ok && choice.Pin == identity.Fingerprint(peer) {
				reply.Secure = &choice.SecureSelection
			}
		}
		s.sendAuditPolicy(&reply, id, st.Drivers)
		if hint := s.communicationHint(id, st.Drivers, catalog.billing[id]); hint != nil {
			reply.Communication = hint
			reply.Features = append(reply.Features, spec.CommunicationFeature)
		}
		if slices.Contains(st.Drivers, spec.GOSTWireGuardFeature) {
			reply.Features = append(reply.Features, spec.GOSTWireGuardFeature)
		}
		if s.appEnabled("observe") {
			reply.Features = append(reply.Features, "observe-v1")
		}
		if slices.Contains(st.Drivers, "dispatch-v1") {
			reply.Features = append(reply.Features, "dispatch-v1")
			// A Node may still be running the previous dynamic program until it
			// has acknowledged a replacement. An unsuccessful static replacement
			// must not accidentally lift the previous quota policy.
			if dynamic || len(catalog.candidates[id]) > 0 || (reply.Target != nil && d.Job.Status == "rolling_back") {
				excluded, stopped, err := dispatchMasks(tx, now)
				if err != nil {
					return err
				}
				plans := []spec.Plan{{Routes: catalog.candidates[id]}, d.Next.Plan, d.Previous.Plan}
				reply.BlockedRelays = blockedForEntry(id, excluded, plans...)
				if slices.Contains(st.Drivers, spec.NativeExitFeature) {
					reply.StopNative = blockedForEntry(id, stopped, plans...)
				}
			}
		}
		if err := s.accessExchange(tx, id, a, r, &reply); err != nil {
			return err
		}
		if err := maintenanceExchange(tx, id, r, &reply); err != nil {
			return err
		}
		if err := s.kernelExchange(tx, id, r, &reply); err != nil {
			return err
		}
		relayUpdate, err = s.managementRelayExchange(tx, peer, catalog, r, &reply)
		if err != nil {
			return err
		}
		if s.appEnabled("observe") {
			if err := publicExitExchange(tx, id, identity.Fingerprint(peer), r.PublicExit, &reply, now); err != nil {
				return err
			}
			if err := s.observeExchangeCurrent(tx, id, r, &reply, sampleForPulse(pulse)); err != nil {
				return err
			}
			if err := s.healthExchange(tx, id, r, &reply); err != nil {
				return err
			}
		}
		eligible := slices.Contains(st.Drivers, spec.PluginFeature) && reply.Kernels == nil && reply.Maintenance == nil && reply.Target == nil && reply.Probe == nil && (reply.HealthChecks == nil || reply.HealthChecks.Task == nil)
		reply.Plugin, err = pluginExchange(tx, id, r.Plugin, eligible)
		if err != nil {
			return err
		}
		if err := s.ingressExchange(tx, r, &reply); err != nil {
			return err
		}
		if err := s.permitFirewall(id, identity.Fingerprint(peer), r, &reply, now); err != nil {
			return err
		}
		if err := managedWGExchange(tx, r, &reply); err != nil {
			return err
		}
		if err := s.entryExchange(tx, r, &reply, now, d, catalog); err != nil {
			return err
		}
		if err = s.reportContinuity(tx, r, &reply); err != nil {
			return err
		}
		if err = s.sharedExchange(tx, r, &reply, st.Diverged, now, d); err != nil {
			return err
		}
		if slices.Contains(st.Drivers, spec.PowerFeature) {
			if err = s.powerExchange(tx, r, &reply, identity.Fingerprint(peer), now, fresh, d.Job.ID != ""); err != nil {
				return err
			}
		}
		accountCacheTouched = true
		return s.accountLimitExchange(tx, r, &reply, st.Diverged, now, d, fresh)
	})
	if e == nil && relayUpdate != nil {
		s.commitManagementCache(id, relayUpdate)
	}
	if e == nil && fresh && r.Batch != nil {
		s.dashboard.changed(r.Batch.Usage)
	}
	if e == nil && !diverged {
		s.commitQueue(r)
		s.exchangeSettings(r, &reply, identity.Fingerprint(peer))
		s.externalServiceExchange(r, &reply)
		s.deliveryExchange(r, &reply)
		s.ixExchange(r, &reply, identity.Fingerprint(peer), time.Now().UTC())
		if flowCurrent {
			if s.heartbeat != nil && slices.Contains(r.Status.Drivers, spec.NativeExitFeature) {
				reply.NativeTCPDown = s.heartbeat.nativeHealth(r.Status, time.Now())
			}
			s.flowExchange(r, &reply, identity.Fingerprint(peer), time.Now().UTC())
		}
		if s.carrier.active != nil {
			s.carrierExchange(r, &reply, identity.Fingerprint(peer), time.Now().UTC())
		}
		if slices.Contains(r.Status.Drivers, spec.SupportFeature) {
			s.captureSupport(r, &reply, identity.Fingerprint(peer), time.Now())
		}
	}
	if e == nil && !diverged && s.appEnabled("sources") {
		s.sourceExchange(r, &reply)
	}
	if e != nil && accountCacheTouched {
		// Never retain uncommitted usage or shaping state.
		s.accountLimits = nil
	}
	return reply, e
}

// Include pending and reverting plans so no dispatched assignment can select
// an excluded relay while a multi-Node change is still being acknowledged.
func blockedForEntry(entry string, excluded map[string]bool, plans ...spec.Plan) []string {
	if len(excluded) == 0 {
		return nil
	}
	var ids []string
	for _, p := range plans {
		for _, route := range p.Routes {
			if route.Entry != entry || len(route.Exits) < 2 {
				continue
			}
			for _, branch := range route.Exits {
				if excluded[branch.NodeID] {
					ids = append(ids, branch.ListenerID)
				}
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}
