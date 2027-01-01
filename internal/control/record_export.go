package control

import (
	"archive/zip"
	"bytes"
	"crypto"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/evidence"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

func auditCSVField(v string) string {
	if s := strings.TrimSpace(v); s != "" && strings.ContainsAny(s[:1], "=+-@") {
		return "'" + v
	}
	return v
}
func (s *Server) exportRecords(a *evidence.Archive, cmd recordCommand, object string) (any, error) {
	rows, err := a.Search(cmd.Filter, 5001)
	if err != nil {
		return nil, err
	}
	return s.exportRecordRows(rows, cmd, object)
}
func (s *Server) exportRecordRows(rows []evidence.Row, cmd recordCommand, object string) (any, error) {
	if len(rows) == 0 || len(rows) > 5000 {
		return nil, problem(422, "单个导出包可含 1–5000 条记录，请调整筛选范围")
	}
	now := time.Now().UTC()
	query, _ := json.MarshalIndent(map[string]any{"filter": cmd.Filter, "case": cmd.Ref, "reason": cmd.Reason, "created": now, "operator": "admin", "count": len(rows), "fingerprint": s.Fingerprint(), "time_zone": "UTC", "limits": "仅含所选范围的已接收观测。端口或账户归属不能确认实际操作者。未命中不代表未访问。请另行核对缺口、共享中转、时钟误差和 NAT。"}, "", "  ")
	var raw, connections, paths, ops, report bytes.Buffer
	con, route, actions := csv.NewWriter(&connections), csv.NewWriter(&paths), csv.NewWriter(&ops)
	con.Write([]string{"seq", "node", "role", "session", "phase", "start_ms", "at_ms", "last_ms", "protocol", "socket_peer", "trusted_proxy_source", "local", "outbound", "remote", "up", "down", "revision", "note"})
	route.Write([]string{"seq", "type", "from_ms", "until_ms", "entry", "public", "account", "subscription", "plan", "service", "template", "protocol", "ix", "ix_endpoint", "mapping", "target", "fronts"})
	actions.Write([]string{"seq", "at_ms", "category", "actor", "action", "object", "lost", "note"})
	num := func(v int64) string { return strconv.FormatInt(v, 10) }
	for _, r := range rows {
		if err := json.NewEncoder(&raw).Encode(r); err != nil {
			return nil, err
		}
		if raw.Len() > 24<<20 {
			return nil, problem(422, "导出包过大，请缩小范围")
		}
		id := num(r.Seq)
		if v := r.Event; v != nil {
			con.Write([]string{id, r.Node, r.Role, auditCSVField(v.Session), v.Phase, num(v.Start), num(v.At), num(v.Last), v.Protocol, v.Peer, v.Declared, v.Local, v.Outbound, v.Remote, fmt.Sprint(v.Up), fmt.Sprint(v.Down), num(v.Revision), r.Note})
		}
		for _, p := range r.Paths {
			route.Write([]string{id, r.Kind, num(r.At), num(r.Until), p.Entry, auditCSVField(p.Public), p.Account, p.Subscription, p.Plan, p.Service, p.Template, p.Protocol, auditCSVField(p.IX), auditCSVField(p.IXEndpoint), p.Mapping, auditCSVField(p.Target), strings.Join(p.Fronts, " ")})
		}
		if r.Kind != "connection" && r.Kind != "lease" {
			actions.Write([]string{id, num(r.At), r.Kind, auditCSVField(r.Actor), auditCSVField(r.Action), auditCSVField(r.Object), fmt.Sprint(r.Lost), r.Note})
		}
	}
	con.Flush()
	route.Flush()
	actions.Flush()
	z := zip.NewWriter(&report)
	put := func(file string, b []byte) error {
		f, e := z.Create(file)
		if e != nil {
			return e
		}
		_, e = f.Write(b)
		return e
	}
	var sums bytes.Buffer
	for _, v := range []struct {
		k string
		b []byte
	}{{"scope.json", query}, {"records.jsonl", raw.Bytes()}, {"connections.csv", connections.Bytes()}, {"allocations.csv", paths.Bytes()}, {"events.csv", ops.Bytes()}} {
		if e := put(v.k, v.b); e != nil {
			return nil, e
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(v.b), v.k)
	}
	signer, ok := s.tls.Certificates[0].PrivateKey.(crypto.Signer)
	if !ok {
		return nil, problem(409, "当前管理身份无法签名")
	}
	message := append([]byte("HopAxis audit manifest v1\n"), sums.Bytes()...)
	pub, sig, e := identity.SignProof(signer, message)
	if e != nil {
		return nil, e
	}
	for _, f := range []struct {
		k string
		b []byte
	}{{"SHA256SUMS", sums.Bytes()}, {"manifest.signed", message}, {"manifest.sig", sig}, {"signer.pem", pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub})}} {
		if e = put(f.k, f.b); e != nil {
			return nil, e
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(report.Bytes()))
	if err := audit(s.db, "admin", "records_export", object+fmt.Sprintf(" rows=%d sha256=%s", len(rows), digest)); err != nil {
		return nil, err
	}
	return map[string]any{"file": report.Bytes(), "sha256": digest, "count": len(rows)}, nil
}
