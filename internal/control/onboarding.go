package control

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// review binds an administrator's decision to the catalog and the credential
// actually inspected. A heartbeat must not invalidate an otherwise valid review.
type onboardingReview struct {
	Minutes   int    `json:"minutes,omitempty"`
	Action    string `json:"action"`
	Review    string `json:"review"`
	ConfirmID string `json:"confirm_id"`
	Revoke    bool   `json:"revoke"`
	Reuse     bool   `json:"reuse"`
}

type onboardingState struct {
	Install     *pasteProgress `json:"install,omitempty"`
	Drivers     []string       `json:"drivers,omitempty"`
	ID          string         `json:"id"`
	Review      string         `json:"review"`
	Catalog     int64          `json:"catalog"`
	Fingerprint string         `json:"fingerprint"`
	NodeKey     string         `json:"node_key,omitempty"`
	Phase       string         `json:"phase"`
	Token       string         `json:"token,omitempty"`
	ExpiresAt   *time.Time     `json:"expires_at,omitempty"`
	LastSeen    *time.Time     `json:"last_seen,omitempty"`
	Online      bool           `json:"online"`
	Version     string         `json:"version,omitempty"`
	Revision    int64          `json:"revision,omitempty"`
	Issue       bool           `json:"issue,omitempty"`
}

func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /onboarding/{id}", func(r *http.Request) (any, error) {
			id := r.PathValue("id")
			result, err := s.onboarding(id, nil)
			// A discovery ID does not exist in the catalog until enrollment.
			// Ordinary lookups still return 404, and no row is created here.
			var issue *fail
			if r.URL.Query().Get("discovery") == "1" && len(id) <= 64 && errors.As(err, &issue) && issue.code == 404 {
				return map[string]any{"id": id, "phase": "new"}, nil
			}
			return result, err
		})
		s.adminRoute(mux, "POST /onboarding/{id}", func(r *http.Request) (any, error) {
			var req onboardingReview
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			return s.onboarding(r.PathValue("id"), &req)
		})
	}})
}

func (s *Server) onboardingSnapshot(tx *sql.Tx, id string) (onboardingState, error) {
	out := onboardingState{ID: id, Fingerprint: s.fingerprint, Phase: "new"}
	catalog, err := s.heartbeatCatalog(tx)
	if err != nil {
		return out, err
	}
	if _, ok := catalog.interfaces[id]; !ok {
		return out, problem(404, "未找到节点")
	}
	var digest, cert string
	var expires int64
	err = tx.QueryRow("SELECT token,expires,cert FROM nodes WHERE id=?", id).Scan(&digest, &expires, &cert)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	out.Catalog = catalog.revision
	// A revoked ID can still carry live assignments. Keep it distinct from a
	// newly created node even if the user closes the wizard between steps.
	var revocation string
	if cert == "" && digest == "" {
		err = persist.Load(tx, "onboarding-revoked/"+id, &revocation)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
		if revocation == "" {
			var assignment []byte
			err = tx.QueryRow("SELECT body FROM assignments WHERE id=?", id).Scan(&assignment)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return out, err
			}
			if err == nil {
				revocation = "assignment"
			}
		}
		if revocation != "" {
			out.Phase = "revoked"
		}
	}
	out.Review = identity.Hash(fmt.Sprintf("onboarding/%d/%s/%s/%s/%s", catalog.revision, id, digest, cert, revocation))
	grant, e := readPaste(tx, id, digest)
	if e != nil {
		return out, e
	}
	// A confirmed exchange clears the enrollment token. Keep its progress
	// visible for this exact certificate without restoring any authority.
	if digest == "" {
		if err := persist.Load(tx, pasteKey+id, &grant); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
		if grant.Cancelled != "" {
			out.Review = identity.Hash(out.Review + "/" + grant.Cancelled)
		}
		if cert == "" || grant.ActivatedCert != identity.Hash(cert) {
			grant = pasteGrant{}
		}
	}
	if grant.Cancelled != "" && digest != "" {
		out.Review = identity.Hash(out.Review + "/" + grant.Cancelled)
	}
	if grant.Progress.Serial != "" {
		// The administrator may have re-opened the wizard. Report the
		// original public settings, never the ticket, local key or scope.
		p := &grant.Progress
		p.Grants, p.Controller = grant.Plan.Grants, grant.Plan.Controller
		p.Source, p.Architectures, p.Digest = grant.Plan.Source, grant.Plan.Architectures, grant.Plan.Digest
		p.Roots, p.Official, p.OtherArch = grant.Plan.Roots, grant.Plan.Official, grant.Plan.OtherArch
		out.Install = &grant.Progress
		out.Review = identity.Hash(out.Review + "/" + grant.Progress.Serial)
	}
	if cert == "" {
		if digest != "" {
			t := time.Unix(expires, 0).UTC()
			if out.Install != nil && !out.Install.Until.IsZero() {
				t = out.Install.Until
			}
			out.Phase, out.ExpiresAt = "pending", &t
			if !time.Now().Before(t) {
				out.Phase = "expired"
			}
		}
		return out, nil
	}
	leaf, err := parse(cert)
	if err != nil {
		return out, err
	}
	n, err := status(tx, id)
	if err != nil {
		return out, err
	}
	out.Drivers = append([]string(nil), n.Drivers...)
	out.NodeKey = identity.Fingerprint(leaf)
	out.Online, out.LastSeen, out.Version, out.Revision = n.Online, n.LastSeen, n.Version, n.Revision
	out.Issue = n.Diverged || n.Error != "" || n.MeterError != ""
	switch {
	case n.Online:
		out.Phase = "online"
	case n.LastSeen != nil:
		out.Phase = "offline"
	default:
		out.Phase = "registered"
	}
	return out, nil
}

func (s *Server) onboarding(id string, req *onboardingReview) (onboardingState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out onboardingState
	err := s.db.Update(func(tx *sql.Tx) error {
		var err error
		out, err = s.onboardingSnapshot(tx, id)
		if err != nil || req == nil {
			return err
		}
		if err := requireNoSSH(tx, id); err != nil {
			return err
		}
		if !identity.Matches(req.Review, out.Review) {
			return problem(409, "节点身份、凭据或目录已变化，请重新打开向导核对")
		}
		if req.Action == "restore" || req.Action == "replace" {
			activeJob, err := active(tx)
			if err != nil {
				return err
			}
			if activeJob.Job.ID != "" {
				return problem(409, "请等目录作业结束后再换机")
			}
		}
		switch req.Action {
		case "issue":
			if out.Phase != "new" || req.Revoke || req.Reuse {
				return problem(409, "该节点已有凭据，请先核对接入状态")
			}
		case "rotate":
			if out.ExpiresAt == nil || !req.Revoke || req.Reuse || req.ConfirmID != id {
				return problem(422, "请确认作废该节点的旧令牌")
			}
		case "restore":
			if out.Phase != "revoked" || req.Revoke || !req.Reuse || req.ConfirmID != id {
				return problem(422, "请确认复用已撤销身份的节点 ID 和配置")
			}
		case "revoke", "replace":
			replace := req.Action == "replace"
			if out.Phase == "new" || out.Phase == "revoked" || (replace && out.NodeKey == "") || req.ConfirmID != id || !req.Revoke || req.Reuse != replace {
				return problem(422, "请核对节点 ID，明确确认身份撤销和是否复用目录配置")
			}
			// Revoke and issue in the same transaction. Deleting the row also
			// clears the old heartbeat and cancels pending plugin requests.
			if _, err = tx.Exec("UPDATE maintenance SET request=NULL,status='revoked' WHERE node=? AND status='pending'", id); err != nil {
				return err
			}
			if err = s.revokeManagementRelays(tx, id); err != nil {
				return err
			}
			if _, err = tx.Exec("DELETE FROM nodes WHERE id=?", id); err != nil {
				return err
			}
			if err = audit(tx, "admin", "revoke", id); err != nil {
				return err
			}
			if !replace {
				if err = persist.Save(tx, "onboarding-revoked/"+id, identity.Random()); err != nil {
					return err
				}
				out, err = s.onboardingSnapshot(tx, id)
				return err
			}
		default:
			return problem(422, "未知接入操作")
		}
		minutes := req.Minutes
		if minutes == 0 {
			minutes = 10
		}
		if minutes < 1 || minutes > 10 || (req.Minutes != 0 && req.Action != "replace" && req.Action != "restore" && req.Action != "rotate") {
			return problem(422, "恢复或重签凭据有效期须为 1 至 10 分钟")
		}
		token := identity.Random()
		if _, err = tx.Exec("INSERT INTO nodes(id,token,expires) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET token=excluded.token,expires=excluded.expires", id, identity.Hash(token), time.Now().Add(time.Duration(minutes)*time.Minute).Unix()); err != nil {
			return err
		}
		if err = audit(tx, "admin", "enroll_token", id); err != nil {
			return err
		}
		out, err = s.onboardingSnapshot(tx, id)
		if err == nil {
			out.Token = token
		}
		return err
	})
	if err != nil {
		return onboardingState{}, err
	}
	return out, nil
}
