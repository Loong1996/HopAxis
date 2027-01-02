package control

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"golang.org/x/crypto/argon2"
)

const recoveryRootKey = "recovery/master/v1"
const escrowPrefix = "recovery/ack/"

type recoveryMaster struct{ Salt, Sealed, Credential string }
type recoveryArchive struct {
	Format string `json:"format"`
	Salt   string `json:"salt"`
	Body   string `json:"body"`
}
type recoveryAnchor struct {
	// A random secret for MFA recoveries. It never goes to any Node.
	Epoch  string
	Secret string
}
type recoveryIdentity struct {
	Node     spec.Node
	Pin, Key string
}
type recoveryReceipt struct {
	Pending string               `json:"pending,omitempty"`
	Version string               `json:"version"`
	Held    bool                 `json:"held"`
	Ports   []spec.RecoveredPort `json:"ports,omitempty"`
}

const archiveFormat = "HopAxis recovery 1"
const envelopeScope = "node-membership/v1"

func recoveryPasswordKey(password, salt string) string {
	key := argon2.IDKey([]byte(password), []byte("HopAxis/recovery/v1/"+salt), 3, 64*1024, 2, 32)
	defer clear(key)
	return base64.RawStdEncoding.EncodeToString(key)
}

// Use the management CA only as the local at-rest protector. Neither its
// private key nor the master key belongs inside a disaster recovery file.
func resetRecovery(db persist.DB, c credentials, password string) error {
	m := recoveryMaster{Salt: identity.Random(), Credential: identity.Hash(string(c.PasswordHash))}
	var e error
	m.Sealed, e = identity.SealMaterial(c.Root.Key, recoveryRootKey, recoveryPasswordKey(password, m.Salt))
	if e != nil {
		return e
	}
	return persist.Save(db, recoveryRootKey, m)
}
func (s *Server) ensureRecovery(tx *sql.Tx, password string) error {
	var m recoveryMaster
	e := persist.Load(tx, recoveryRootKey, &m)
	if errors.Is(e, sql.ErrNoRows) || e == nil && m.Credential != identity.Hash(string(s.auth.PasswordHash)) {
		if password == "" {
			return problem(409, "请重新登录后同步恢复材料")
		}
		return resetRecovery(tx, s.auth, password)
	}
	return e
}
func (s *Server) recoveryKeys(db persist.DB) (m recoveryMaster, key string, a recoveryAnchor, err error) {
	if err = persist.Load(db, recoveryRootKey, &m); err != nil {
		return
	}
	if m.Credential != identity.Hash(string(s.auth.PasswordHash)) {
		err = problem(409, "请重新登录后同步恢复材料")
		return
	}
	if key, err = identity.OpenMaterial(s.auth.Root.Key, recoveryRootKey, m.Sealed); err != nil {
		return
	}
	var f adminFactor
	f, err = readAdminFactor(db)
	if err == nil && f.Mode == "enabled" {
		a.Secret = f.Secret
		a.Epoch = identity.Hash("recovery/mfa/v1/" + f.Secret + "/" + m.Salt + "/" + s.auth.Root.Key)
	}
	return
}
func memberKey(key string, a recoveryAnchor) string {
	return identity.Hash("recovery/membership/v1/" + key + "/" + a.Epoch)
}
func recoveryVersion(m recoveryMaster, a recoveryAnchor, n spec.Node, pin string) string {
	b, _ := json.Marshal(n)
	return identity.Hash(m.Salt + a.Epoch + pin + string(b))
}
func (s *Server) exportRecovery(r *http.Request) (any, error) {
	var q lifecycleApproval
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	var out recoveryArchive
	err := s.approveLifecycle(r, q, func(tx *sql.Tx) error {
		if e := s.ensureRecovery(tx, q.Password); e != nil {
			return e
		}
		m, k, a, e := s.recoveryKeys(tx)
		if e != nil {
			return e
		}
		raw, e := json.Marshal(a)
		if e != nil {
			return e
		}
		out = recoveryArchive{Format: archiveFormat, Salt: m.Salt}
		out.Body, e = identity.SealMaterial(k, archiveFormat, string(raw))
		if e != nil {
			return e
		}
		return audit(tx, "admin", "recovery_export", m.Salt[:8])
	})
	return out, err
}
func unpackRecovery(key string, f recoveryArchive) (recoveryAnchor, error) {
	var a recoveryAnchor
	v, e := identity.OpenMaterial(key, archiveFormat, f.Body)
	if e != nil || f.Format != archiveFormat || len(f.Salt) != 26 || json.Unmarshal([]byte(v), &a) != nil || (a.Secret == "") != (a.Epoch == "") {
		return a, problem(403, "原密码或灾备包无效")
	}
	return a, nil
}
func (s *Server) checkRecovery(r *http.Request) (any, error) {
	var q recoveryInput
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	if !s.primaryAdmin(r) || r.TLS == nil || q.File == nil || len(q.File.Salt) != 26 || len(q.File.Body) > 4096 || len(q.Password) > 72 || !s.factorAttempt("recovery-import") {
		return nil, problem(403, "请核对灾备文件或稍后重试")
	}
	if !s.rejoin.kdf.TryLock() {
		return nil, problem(429, "请稍后重试")
	}
	defer s.rejoin.kdf.Unlock()
	a, e := unpackRecovery(recoveryPasswordKey(q.Password, q.File.Salt), *q.File)
	if e != nil {
		return nil, e
	}
	return map[string]bool{"otp": a.Secret != ""}, nil
}
func (s *Server) syncEscrow(w http.ResponseWriter, r *http.Request) {
	peer := nodePeer(r)
	if peer == nil {
		write(w, nil, problem(403, "需要节点身份"))
		return
	}
	var q spec.EscrowSync
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if e := decode(r, &q); e != nil || len(q.Version) > 64 || !validPorts(q.Ports) {
		write(w, nil, problem(400, "恢复状态无效"))
		return
	}
	var v spec.Escrow
	e := s.db.Update(func(tx *sql.Tx) error {
		if e := authorized(tx, peer); e != nil {
			return e
		}
		m, key, a, e := s.recoveryKeys(tx)
		if errors.Is(e, sql.ErrNoRows) {
			return problem(409, "请主管理员登录后同步恢复材料")
		}
		if e != nil {
			return e
		}
		id := peer.Subject.CommonName
		cur, e := current(tx)
		if e != nil {
			return e
		}
		n, ok := getNode(cur.Catalog, id)
		if !ok {
			return problem(409, "找不到节点")
		}
		pin := identity.Fingerprint(peer)
		v.Version = recoveryVersion(m, a, n, pin)
		if v.Version != q.Version {
			v.Key = identity.Random() + identity.Random()
			raw, err := json.Marshal(recoveryIdentity{n, pin, v.Key})
			if err != nil {
				return err
			}
			v.Salt = m.Salt
			v.Ticket, err = identity.SealMaterial(memberKey(key, a), envelopeScope, string(raw))
			return err
		}
		receipt := recoveryReceipt{Version: q.Version, Held: q.Held, Ports: q.Ports}
		var prev recoveryReceipt
		if err := persist.Load(tx, escrowPrefix+id, &prev); err == nil && prev.Version == q.Version && prev.Held == q.Held {
			return nil
		}
		if prev.Pending != "" {
			if err := audit(tx, id, "recovery_connected", remoteSource(r)); err != nil {
				return err
			}
		}
		return persist.Save(tx, escrowPrefix+id, receipt)
	})
	if e == nil {
		s.rejoin.mu.Lock()
		if win := s.rejoin.w; win != nil && win.closing && q.Version != "" && q.Version == v.Version {
			for h, o := range win.pending {
				if o.ID == peer.Subject.CommonName && o.member.Pin == identity.Fingerprint(peer) {
					delete(win.pending, h)
				}
			}
			s.expireWindow(time.Now())
		}
		s.rejoin.mu.Unlock()
	}
	w.Header().Set("Cache-Control", "no-store")
	write(w, v, e)
}
func validPorts(ports []spec.RecoveredPort) bool {
	if len(ports) > 512 {
		return false
	}
	for _, p := range ports {
		if p.Port < 1 || p.Port > 65535 || len(p.Role) > 32 || len(p.Protocol) > 24 {
			return false
		}
	}
	return true
}
func (s *Server) escrowStatus(r *http.Request) (any, error) {
	if !s.primaryAdmin(r) {
		return nil, problem(403, "仅主管理员可查看恢复状态")
	}
	m, _, a, e := s.recoveryKeys(s.db)
	if e != nil {
		return nil, e
	}
	cur, e := current(s.db)
	if e != nil {
		return nil, e
	}
	type row struct {
		ID    string               `json:"id"`
		Name  string               `json:"name"`
		Ready bool                 `json:"ready"`
		Held  bool                 `json:"held"`
		Ports []spec.RecoveredPort `json:"ports,omitempty"`
	}
	rows := []row{}
	for _, n := range cur.Catalog.Nodes {
		var receipt recoveryReceipt
		var cert string
		ready := false
		if persist.Load(s.db, escrowPrefix+n.ID, &receipt) == nil && s.db.QueryRow("SELECT cert FROM nodes WHERE id=?", n.ID).Scan(&cert) == nil {
			if c, e := parse(cert); e == nil {
				ready = receipt.Version == recoveryVersion(m, a, n, identity.Fingerprint(c))
			}
		}
		rows = append(rows, row{n.ID, n.Name, ready, receipt.Held, receipt.Ports})
	}
	return map[string]any{"nodes": rows, "otp": a.Secret != "", "time": time.Now().Unix()}, nil
}
