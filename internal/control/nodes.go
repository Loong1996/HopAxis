package control

import (
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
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
		if revoke {
			if _, err = tx.Exec("DELETE FROM nodes WHERE id=?", id); err != nil {
				return err
			}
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
func authorized(tx *sql.Tx, peer *x509.Certificate) error {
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
		return audit(tx, id, "renew", id)
	})
	return cert, err
}
func saveBatch(tx *sql.Tx, id string, b spec.Batch) error {
	if len(b.ID) < 8 || len(b.ID) > 96 || len(b.Usage) > 20000 {
		return problem(400, "统计批次格式错误")
	}
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	digest := identity.Hash(string(data))
	res, e := tx.Exec("INSERT OR IGNORE INTO batches VALUES(?,?,?,?)", id, b.ID, digest, time.Now().Unix())
	if e != nil {
		return e
	}
	n, e := res.RowsAffected()
	if e != nil {
		return e
	}
	if n == 0 {
		var prev string
		if e = tx.QueryRow("SELECT digest FROM batches WHERE node=? AND id=?", id, b.ID).Scan(&prev); e != nil {
			return e
		}
		if prev != digest {
			return problem(409, "重复批次内容冲突")
		}
		return nil
	}
	for _, u := range b.Usage {
		_, e := time.Parse(time.DateOnly, u.Day)
		if e != nil || u.NodeID != id || len(u.ServiceID) > 80 || len(u.ListenerID) > 256 || u.RX > 1<<60 || u.TX > 1<<60 ||
			(u.Role != "host" && u.Role != "entry" && u.Role != "transit") {
			return problem(400, "统计记录无效")
		}
		if _, e = tx.Exec(`INSERT INTO usage VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(day,node,role,service,listener)
  DO UPDATE SET rx=rx+excluded.rx,tx=tx+excluded.tx,incomplete=max(incomplete,excluded.incomplete)`, u.Day, id, u.Role, u.ServiceID, u.ListenerID, u.RX, u.TX, u.Incomplete); e != nil {
			return e
		}
	}
	return nil
}
func (s *Server) exchange(peer *x509.Certificate, r spec.Report) (spec.Reply, error) {
	var reply spec.Reply
	s.mu.Lock()
	defer s.mu.Unlock()
	id := peer.Subject.CommonName
	if id != r.Status.ID || len(r.Status.Error) > 4096 || len(r.Status.MeterError) > 4096 || len(r.Operation) > 80 || len(r.Status.Drivers) > 16 || len(r.Status.Interfaces) > 1024 || len(r.Status.Version) > 128 {
		return reply, problem(400, "节点上报格式错误")
	}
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
		a, e := read[spec.Assignment](tx, "SELECT body FROM assignments WHERE id=?", id)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		st.Diverged = r.Applied > a.Generation || (r.Applied == a.Generation && r.Operation != a.Operation)
		if st.Diverged {
			st.Error = "控制器版本落后于本机，暂停覆盖，请核对备份与节点"
		}
		b, err := json.Marshal(st)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE nodes SET status=?, token='', expires=0 WHERE id=?", b, id); err != nil {
			return err
		}
		if r.Batch != nil {
			if err = saveBatch(tx, id, *r.Batch); err != nil {
				return err
			}
			reply.Ack = r.Batch.ID
		}
		cur, err := current(tx)
		if err != nil {
			return err
		}
		item, _ := getNode(cur.Catalog, id)
		reply.Interfaces = item.Interfaces
		d, err := active(tx)
		if err != nil {
			return err
		}
		if !st.Diverged && d.Job.ID != "" && d.Job.Nodes[d.Job.Completed] == id && a.Generation > 0 {
			switch {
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
			reply.Target = &a
		}
		return nil
	})
	return reply, e
}
