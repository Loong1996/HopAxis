package control

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const takeoverKey = "handoff/takeover-v1"
const HandoffProof = "handoff-receiver"

// Only the receiver knows the random proof. Source approval compares the
// independent verification string displayed on the target terminal.
type MigrationClaim struct {
	Code        string `json:"code"`
	Receiver    string `json:"receiver"`
	Address     string `json:"address"`
	Version     string `json:"version"`
	Fingerprint string `json:"fingerprint"`
	Revision    int64  `json:"revision"`
	Driver      string `json:"driver"`
	Schema      string `json:"schema"`
}
type MigrationStatus struct {
	ID        string    `json:"id"`
	Address   string    `json:"address"`
	Challenge string    `json:"challenge"`
	Phase     string    `json:"phase"`
	Expires   time.Time `json:"expires"`
	CustomTLS bool      `json:"custom_tls"`
	Revision  int64     `json:"revision"`
	Version   string    `json:"version"`
	Driver    string    `json:"driver"`
}
type takeoverRecord struct {
	MigrationStatus
	Fingerprint  string            `json:"fingerprint"`
	ReceiverHash string            `json:"receiver_hash"`
	Nodes        map[string]string `json:"nodes"`
	Activated    time.Time         `json:"activated"`
}
type migrationOffer struct {
	CodeHash string
	Record   takeoverRecord
}

func (o migrationOffer) matches(c MigrationClaim) bool {
	v := o.Record
	schema := ""
	if v.Driver != "sqlite" {
		schema = persist.ExternalArchiveSchema()
	}
	return time.Now().Before(v.Expires) && identity.Matches(o.CodeHash, identity.Hash(c.Code)) &&
		spec.ValidManagementRelayID(c.Receiver) && c.Receiver != c.Code &&
		(v.ReceiverHash == "" || identity.Matches(v.ReceiverHash, identity.Hash(c.Receiver))) &&
		c.Driver == v.Driver && c.Schema == schema && c.Version == v.Version && c.Fingerprint == v.Fingerprint && c.Revision == v.Revision && c.Address == v.Address
}
func (s *Server) validReceiver(req HandoffRequest) bool {
	if req.Claim == nil || req.Revision == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	o, c := s.handoff.offer, *req.Claim
	driver := req.Driver
	if driver == "" {
		driver = "sqlite"
	}
	return o.Record.Phase == "approved" && o.matches(c) && req.Passphrase != c.Code && req.Passphrase != c.Receiver &&
		c.Revision == *req.Revision && driver == c.Driver && req.Schema == c.Schema && c.Version == s.options.Version && c.Fingerprint == s.fingerprint
}

func init() {
	register(module{Routes: func(s *Server, m *http.ServeMux) {
		s.adminRoute(m, "GET /handoff/pair", s.pairStatus)
		s.adminRoute(m, "POST /handoff/pair", s.pairDecision)
		m.HandleFunc("POST /api/v2/handoff/claim", func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 4096)
			var c MigrationClaim
			if e := decode(r, &c); e != nil {
				write(w, nil, e)
				return
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			o := &s.handoff.offer
			if !o.matches(c) || o.Record.Phase == "rejected" {
				write(w, nil, problem(403, "迁移码、版本、引擎、身份或目标不匹配，或审批已失效"))
				return
			}
			if o.Record.Phase == "issued" {
				if e := audit(s.db, "receiver", "handoff_requested", o.Record.ID); e != nil {
					write(w, nil, e)
					return
				}
				o.Record.ReceiverHash = identity.Hash(c.Receiver)
				o.Record.Challenge = o.Record.ReceiverHash[:16]
				o.Record.Phase = "requested"
			}
			write(w, o.Record.MigrationStatus, nil)
		})
	}, Run: func(ctx context.Context, s *Server) {
		if ctx.Err() == nil {
			if err := s.activateTakeover(); err != nil {
				log.Printf("接管改派未执行，请核对接管凭据、目标地址与身份: %v", err)
			}
		}
	}})
}

func (s *Server) pairDecision(r *http.Request) (any, error) {
	if s.options.HAEnabled() {
		return nil, problem(409, haMaintenance)
	}
	var q struct {
		lifecycleApproval
		Action    string   `json:"action"`
		ID        string   `json:"id"`
		Address   string   `json:"address"`
		Challenge string   `json:"challenge"`
		Nodes     []string `json:"nodes"`
		Revision  *int64   `json:"revision"`
	}
	if e := decode(r, &q); e != nil {
		return nil, e
	}
	var next migrationOffer
	var code string
	// Keep durable audit and the in-memory offer ordered, including when
	// two administrators race to issue or answer a request.
	driver := "sqlite"
	if s.db.External() {
		var e error
		driver, e = s.db.ExternalDriver()
		if e != nil {
			return nil, e
		}
	}
	e := s.approveLifecycle(r, q.lifecycleApproval, func(tx *sql.Tx) error {
		next = s.handoff.offer
		if q.ID != next.Record.ID {
			return problem(409, "迁移审批已变化，请刷新")
		}
		switch q.Action {
		case "issue":
			if q.Revision == nil || !slices.Contains(s.trustedOrigins(), q.Address) || s.options.Version == "" {
				return problem(422, "请核实目标入口、程序和目录版本")
			}
			if e := s.readyToUpdate(tx, *q.Revision); e != nil {
				return e
			}

			code = identity.Random()
			next = migrationOffer{CodeHash: identity.Hash(code), Record: takeoverRecord{Fingerprint: s.fingerprint,
				MigrationStatus: MigrationStatus{ID: identity.Random(), Address: q.Address, Version: s.options.Version, Revision: *q.Revision, Driver: driver,
					CustomTLS: s.options.CertFile != "", Phase: "issued", Expires: time.Now().UTC().Add(10 * time.Minute)}}}
		case "approve":
			if next.Record.Phase != "requested" || !time.Now().Before(next.Record.Expires) || q.Challenge != next.Record.Challenge || len(q.Nodes) > 1000 {
				return problem(409, "接管申请、核对码或时限无效")
			}
			if e := s.readyToUpdate(tx, next.Record.Revision); e != nil {
				return e
			}
			next.Record.Nodes = map[string]string{}
			for _, id := range q.Nodes {
				st, e := s.onboardingSnapshot(tx, id)
				if e != nil {
					return e
				}
				if st.NodeKey == "" || !slices.Contains(st.Drivers, spec.LifecycleFeature) || !slices.Contains(st.Drivers, spec.ManagementRelayFeature) {
					return problem(409, id+" 未登记或不支持安全改派")
				}
				next.Record.Nodes[id] = st.NodeKey
			}
			if e := s.validateClaimScope(tx, next); e != nil {
				return e
			}
			next.Record.Phase = "approved"
		case "reject":
			if next.Record.ID == "" {
				return problem(409, "没有待撤销的审批")
			}
			next.CodeHash = ""
			next.Record.Phase = "rejected"
		default:
			return problem(422, "未知交接操作")
		}
		return audit(tx, "admin", "handoff_"+q.Action, next.Record.ID+" / "+next.Record.Address)
	}, func() { s.handoff.offer = next })
	if e != nil {
		return nil, e
	}
	return map[string]any{"code": code, "offer": next.Record.MigrationStatus}, nil
}

func (s *Server) validateClaimScope(db persist.DB, o migrationOffer) error {
	p, e := managementPolicies(db)
	if e != nil {
		return e
	}
	if !slices.Contains(s.trustedOrigins(), o.Record.Address) {
		return problem(409, "管理入口信任范围已改变")
	}
	for id, key := range o.Record.Nodes {
		actual, err := managementNodeKey(db, id)
		if err != nil || actual == "" || actual != key || slices.ContainsFunc(p.Routes, func(r spec.ManagementRelayRoute) bool { return r.Front == id || r.Node == id }) {
			return problem(409, id+" 身份或中继授权已变化，请重新核实")
		}
	}
	return nil
}

// The restored database alone cannot trigger a redirect. Only the CLI
// receiver holding the separate proof can activate this exact takeover.
func (s *Server) activateTakeover() error {
	file := filepath.Join(s.options.DataDir, HandoffProof)
	stat, e := os.Lstat(file)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil || !stat.Mode().IsRegular() || stat.Size() != 26 || stat.Mode().Perm()&0077 != 0 {
		return errors.New("接管凭据文件无效")
	}
	data, e := os.ReadFile(file)
	if e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e = s.db.Update(func(tx *sql.Tx) error {
		var v takeoverRecord
		if e := persist.Load(tx, takeoverKey, &v); e != nil {
			return e
		}
		if v.Phase != "approved" || !v.Activated.IsZero() || !identity.Matches(v.ReceiverHash, identity.Hash(string(data))) || v.Version != s.options.Version || v.Address != s.options.Advertise || v.Fingerprint != s.fingerprint {
			return problem(409, "接管身份或目标入口不匹配")
		}
		if e := s.readyToUpdate(tx, v.Revision); e != nil {
			return e
		}
		if e := s.validateClaimScope(tx, migrationOffer{Record: v}); e != nil {
			return e
		}
		for id, key := range v.Nodes {
			if e := s.assignDirect(tx, id, key, v.Address); e != nil {
				return e
			}
		}
		v.Phase = "active"
		v.Activated = time.Now().UTC()
		v.ReceiverHash = ""
		if e := persist.Save(tx, takeoverKey, v); e != nil {
			return e
		}
		return audit(tx, "receiver", "handoff_activated", v.ID)
	})
	if e == nil {
		return os.Remove(file)
	}
	return e
}
func (s *Server) pairStatus(r *http.Request) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	offer := s.handoff.offer.Record.MigrationStatus
	offer.Challenge = "" // enter the value shown only on the receiver terminal
	if offer.ID != "" && !time.Now().Before(offer.Expires) {
		offer.Phase = "expired"
	}
	var v takeoverRecord
	if e := tgLoad(s.db, takeoverKey, &v); e != nil {
		return nil, e
	}
	nodes := map[string]string{}
	for id, key := range v.Nodes {
		state := "等待回连与规则确认"
		if actual, e := managementNodeKey(s.db, id); e != nil || actual != key {
			state = "身份已变化"
		} else if n, e := status(s.db, id); e == nil && n.Online && !n.Diverged && n.Error == "" && n.LastSeen != nil && n.LastSeen.After(v.Activated) {
			a, e := read[spec.Assignment](s.db, "SELECT body FROM assignments WHERE id=?", id)
			receipt, current, err := currentManagementReceipt(s.db, id)
			if err != nil {
				return nil, err
			}
			var cfg managementAssignment
			if err = tgLoad(s.db, managementConfigKey+id, &cfg); err != nil {
				return nil, err
			}
			if current && receipt.Report.Error != "" {
				state = "探测失败，保留原入口"
			}
			if current && receipt.Report.Error == "" && receipt.At.After(v.Activated) && (errors.Is(e, sql.ErrNoRows) || e == nil && a.Revision == n.Revision) {
				state = "已回连并确认规则"
				if !strings.EqualFold(cfg.Config.Direct, v.Address) {
					state = "已回切或改派其他地址"
				}
			}
		}
		nodes[id] = state
	}
	v.Challenge = ""
	return map[string]any{"offer": offer, "addresses": s.trustedOrigins(), "takeover": v.MigrationStatus, "nodes": nodes}, nil
}
