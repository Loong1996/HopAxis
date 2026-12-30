package control

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/planner"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// A short-lived bootstrap key may only allocate new identities; it can never
// reclaim an existing ID, configure a listener or override a registered host.
type discovery struct {
	Digest    string            `json:"digest,omitempty"`
	Remaining int               `json:"remaining"`
	Expires   time.Time         `json:"expires"`
	Members   map[string]string `json:"members,omitempty"`
}

// A consumed slot does not rotate the discovery key. An old tab may not
// replace or revoke a newly issued one. Keep the key digest private.
func (d discovery) review() string {
	return identity.Hash("discovery/" + d.Expires.UTC().Format(time.RFC3339Nano) + "/" + d.Digest)
}

func currentDiscovery(db persist.DB) (discovery, error) {
	var d discovery
	e := persist.Load(db, "discovery", &d)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return d, e
}

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /discovery", func(r *http.Request) (any, error) {
			d, e := currentDiscovery(s.db)
			out := map[string]any{"review": d.review(), "remaining": d.Remaining, "expires": d.Expires}
			if id := r.URL.Query().Get("node"); id != "" && d.Members[id] != "" {
				out["node_key"] = d.Members[id]
			}
			return out, e
		})
		s.adminRoute(mux, "POST /discovery", func(r *http.Request) (any, error) {
			var req struct {
				Count  int    `json:"count"`
				Review string `json:"review,omitempty"`
			}
			if e := decode(r, &req); e != nil {
				return nil, e
			}
			if req.Count < 0 || req.Count > 100 {
				return nil, problem(422, "允许接入 1–100 台新设备，填 0 撤销")
			}
			secret := ""
			if req.Count > 0 {
				secret = "join_" + identity.Random() + identity.Random()
			}
			d := discovery{Digest: identity.Hash(secret), Remaining: req.Count, Expires: time.Now().UTC().Add(10 * time.Minute)}
			e := s.db.Update(func(tx *sql.Tx) error {
				// Earlier clients send just count. The new wizard always binds
				// replacement and revocation to the key the operator reviewed.
				if req.Review != "" {
					old, err := currentDiscovery(tx)
					if err != nil {
						return err
					}
					if !identity.Matches(old.review(), req.Review) {
						return problem(409, "批量发现密钥已更改，请重新打开向导核对。")
					}
				}
				if err := persist.Save(tx, "discovery", d); err != nil {
					return err
				}
				return audit(tx, "admin", "discovery_key", "nodes")
			})
			return map[string]any{"token": secret, "review": d.review(), "remaining": d.Remaining, "expires": d.Expires, "fingerprint": s.fingerprint}, e
		})
	}})
}
func (s *Server) discover(tx *sql.Tx, request spec.Enrollment) (string, error) {
	fail := problem(403, "发现密钥无效或节点 ID 已存在")
	var d discovery
	if request.Address == "" || len(request.Token) < 30 || persist.Load(tx, "discovery", &d) != nil ||
		time.Now().After(d.Expires) || d.Remaining <= 0 || !identity.Matches(identity.Hash(request.Token), d.Digest) {
		return "", fail
	}
	cur, e := current(tx)
	if e != nil {
		return "", e
	}
	if _, exists := getNode(cur.Catalog, request.ID); exists || len(cur.Catalog.Nodes) >= 1000 {
		return "", fail
	}
	activeJob, e := active(tx)
	if e != nil {
		return "", e
	}
	if activeJob.Job.ID != "" {
		return "", problem(409, "请等待目录作业完成后重试")
	}
	// Validate the name and address in isolation to avoid changing existing rules.
	n := spec.Node{ID: request.ID, Address: request.Address, Name: request.Name}
	if n.Name == "" {
		n.Name = n.ID
	}
	if _, e := planner.Build(spec.Catalog{Nodes: []spec.Node{n}}, spec.Plan{}); e != nil {
		return "", problem(422, e.Error())
	}
	cert, e := s.auth.Root.Client(request.ID, request.CSR)
	if e != nil {
		return "", fail
	}
	job := spec.Job{ID: identity.Random(), Actor: "discovery", Status: "pending", CreatedAt: time.Now().UTC(), Changes: []string{"接入新节点 " + n.ID + " · 未分配业务"}}
	row, e := tx.Exec("INSERT INTO jobs(id,body) VALUES(?,?)", job.ID, "{}")
	if e != nil {
		return "", e
	}
	job.Revision, e = row.LastInsertId()
	if e != nil {
		return "", e
	}
	next := cur
	next.Revision = job.Revision
	next.Catalog.Nodes = append(next.Catalog.Nodes, n)
	next.Plan.Changes = job.Changes
	next.Plan.Order = nil
	dep := deployment{Job: job, Previous: cur, Next: next}
	if e = dep.advance(tx); e != nil {
		return "", e
	}
	if _, e = tx.Exec("INSERT INTO nodes(id,token,expires) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET token=excluded.token,expires=excluded.expires", request.ID, identity.Hash(request.Token), d.Expires.Unix()); e != nil {
		return "", e
	}
	if _, e = tx.Exec("UPDATE nodes SET cert=? WHERE id=?", cert, request.ID); e != nil {
		return "", e
	}
	leaf, err := parse(cert)
	if err != nil {
		return "", err
	}
	if d.Members == nil {
		d.Members = make(map[string]string)
	}
	d.Members[request.ID] = identity.Fingerprint(leaf)
	d.Remaining--
	if e = persist.Save(tx, "discovery", d); e != nil {
		return "", e
	}
	return cert, audit(tx, n.ID, "enrolled", n.ID)
}
