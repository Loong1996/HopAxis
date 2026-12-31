package control

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/base32"
	"encoding/pem"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/bootstrap"
	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
	"golang.org/x/mod/semver"
)

const pasteKey = "installation/claim/v1/"
const pasteMin = nodechannel.MinimumVersion

type joinPlan struct {
	nodechannel.Binding
	OtherArch     bool     `json:"other_arch,omitempty"`
	Architectures []string `json:"architectures"`
	Source        string   `json:"source"`
	Roots         []string `json:"roots,omitempty"`
	Official      bool     `json:"official,omitempty"`
}
type pasteDecision struct {
	Action   string   `json:"action"`
	Review   string   `json:"review"`
	Packages string   `json:"packages"`
	Plan     joinPlan `json:"plan"`
}
type pasteProgress struct {
	OtherArch     bool      `json:"other_arch,omitempty"`
	Controller    string    `json:"controller"`
	Grants        string    `json:"grants"`
	Architectures []string  `json:"architectures"`
	Source        string    `json:"source"`
	Roots         []string  `json:"roots,omitempty"`
	Digest        string    `json:"digest"`
	Official      bool      `json:"official,omitempty"`
	Serial        string    `json:"serial"`
	Expires       time.Time `json:"expires"`
	Claimed       time.Time `json:"claimed,omitzero"`
	Until         time.Time `json:"until,omitzero"`
	Activated     time.Time `json:"activated,omitzero"`
	Deploy        string    `json:"deploy"`
	Mode          string    `json:"mode"`
	Version       string    `json:"version"`
	Drivers       bool      `json:"drivers"`
	Recovery      bool      `json:"recovery"`
}
type pasteGrant struct {
	Cancelled        string `json:",omitempty"`
	Progress         pasteProgress
	Marker           string // opaque DB marker, not a usable registration token
	TicketHash       string
	Scope            string
	Catalog          int64
	Packages         string
	Plan             joinPlan
	ClaimCertificate string // public, only valid for this grant
	ActivatedCert    string
	ClaimedArch      string
}
type pasteResult struct {
	ReleaseKey string          `json:"release_key,omitempty"`
	Signature  string          `json:"signature,omitempty"`
	Ticket     string          `json:"ticket,omitempty"`
	Digest     string          `json:"digest,omitempty"`
	Scope      string          `json:"scope,omitempty"`
	State      onboardingState `json:"state"`
}

func readPaste(db persist.DB, id, marker string) (pasteGrant, error) {
	var g pasteGrant
	if marker == "" {
		return g, nil
	}
	err := persist.Load(db, pasteKey+id, &g)
	if errors.Is(err, sql.ErrNoRows) || err == nil && g.Cancelled == "" && !identity.Matches(marker, g.Marker) {
		return pasteGrant{}, nil
	}
	return g, err
}
func init() {
	register(module{Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "POST /onboarding/{id}/one-paste", s.pasteRoute)
		mux.HandleFunc("GET "+bootstrap.LoaderPath, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.RawQuery != "" || r.URL.RawPath != "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=86400, immutable")
			_, _ = w.Write([]byte(bootstrap.Loader))
		})
		for _, name := range []string{"claim", "activate"} {
			mux.HandleFunc("POST /api/v2/node/"+name, func(w http.ResponseWriter, r *http.Request) {
				typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if r.TLS == nil || r.TLS.Version < tls.VersionTLS13 || typ != "application/json" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					write(w, nil, problem(403, "节点引导需要独立 TLS 会话"))
					return
				}
				r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
				var issued string
				var err error
				if name == "claim" {
					var req nodechannel.Claim
					if len(r.TLS.PeerCertificates) != 0 {
						write(w, nil, problem(403, "请使用首次认领通道"))
						return
					}
					if err = decode(r, &req); err == nil {
						issued, err = s.claimPaste(req)
					}
				} else {
					if len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 {
						write(w, nil, problem(403, "未验证续办证书"))
						return
					}
					var req nodechannel.Activation
					if err = decode(r, &req); err == nil {
						issued, err = s.activatePaste(r.TLS.VerifiedChains[0][0], req)
					}
				}
				write(w, map[string]string{"cert": issued}, err)
			})
		}
	}})
}

func (s *Server) pasteRoute(r *http.Request) (any, error) {
	p, _ := r.Context().Value(principalKey{}).(principal)
	if p.scope != "admin" || p.staff != nil || r.Header.Get("Authorization") != "" {
		return nil, problem(403, "仅主管理员可签发接入命令")
	}
	id := r.PathValue("id")
	var req pasteDecision
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	var result pasteResult
	if req.Action != "cancel" {
		if req.Action != "issue" && req.Action != "recover" && req.Action != "reissue" {
			return nil, problem(422, "无效的接入操作")
		}
		if req.Plan.ID != id || req.Plan.Fingerprint != s.fingerprint || req.Plan.Recovery != (req.Action == "recover") {
			return nil, problem(409, "接入身份或用途已变化")
		}
		if err := s.preparePaste(r.Context(), &req); err != nil {
			return nil, err
		}
		result.ReleaseKey = os.Getenv("HOPAXIS_RELEASE_KEY")
		signature, e := distribution.JoinSignature(s.options.ReleaseDir, req.Plan.Version, req.Plan.Digest, result.ReleaseKey)
		if e != nil {
			return nil, problem(422, e.Error())
		}
		result.Signature = signature
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Recheck the session after a possible release manifest lookup.
	if !time.Now().Before(s.sessions[browserHash(r, cookieName)]) {
		return nil, problem(401, "请重新登录")
	}
	if req.Action != "cancel" {
		s.nodePackages.mu.Lock()
		defer s.nodePackages.mu.Unlock()
		if s.nodePackages.review() != req.Packages {
			return nil, problem(409, "分发设置已更新，请重新核对")
		}
	}
	err := s.db.Update(func(tx *sql.Tx) error {
		now := time.Now().UTC()
		st, err := s.onboardingSnapshot(tx, id)
		if err != nil {
			return err
		}
		if !identity.Matches(st.Review, req.Review) {
			return problem(409, "节点身份、授权或目录已变化，请重新打开向导")
		}
		if err = requireNoSSH(tx, id); err != nil {
			return err
		}
		if req.Action == "cancel" {
			if st.Install == nil || !st.Install.Activated.IsZero() {
				return problem(409, "该命令已失效或完成登记")
			}
			if st.NodeKey == "" {
				if _, err = tx.Exec("DELETE FROM nodes WHERE id=?", id); err != nil {
					return err
				}
			}
			// Change the review even if deletion produces the same empty row
			// as before issuance. A stale copy click must not undo a cancel.
			if err = persist.Save(tx, pasteKey+id, pasteGrant{Cancelled: identity.Random()}); err != nil {
				return err
			}
			if err = audit(tx, "admin", "join_cancel", id); err != nil {
				return err
			}
		} else {
			if st.Online || st.LastSeen != nil || st.Phase == "revoked" {
				return problem(409, "已运行或已撤销的节点须使用原有维护或换机确认")
			}
			if req.Action == "issue" && st.Phase != "new" || req.Action == "reissue" && (st.ExpiresAt == nil || st.NodeKey != "") ||
				req.Plan.Recovery && st.ExpiresAt == nil && st.NodeKey == "" || st.NodeKey != "" && !req.Plan.Recovery {
				return problem(409, "已有身份或接入授权，请明确选择恢复或重新生成")
			}
			a, err := active(tx)
			if err != nil {
				return err
			}
			if a.Job.ID != "" {
				return problem(409, "目录正在变更，请稍后重试")
			}
			plan := req.Plan
			plan.ExpectedKey = st.NodeKey
			g := pasteGrant{Plan: plan, Catalog: st.Catalog, Packages: req.Packages, Progress: pasteProgress{
				Serial: identity.Random(), Expires: now.Add(nodechannel.FirstWindow), Mode: plan.Mode, Version: plan.Version, Drivers: plan.Drivers, Deploy: plan.Deploy, Recovery: plan.Recovery,
			}}
			// A legacy enrollment request can never use the paste credential. The
			// token column binds this row to the grant and invalidates it on rotation.
			if st.NodeKey == "" {
				g.Marker = identity.Hash(identity.Random())
				if _, err = tx.Exec("INSERT INTO nodes(id,token,expires) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET token=excluded.token,expires=excluded.expires", id, g.Marker, g.Progress.Expires.Unix()); err != nil {
					return err
				}
			} else {
				var cert string
				var expiry int64
				if err = tx.QueryRow("SELECT token,expires,cert FROM nodes WHERE id=?", id).Scan(&g.Marker, &expiry, &cert); err != nil {
					return err
				}
				g.ActivatedCert = identity.Hash(cert)
				if g.Marker == "" {
					return problem(409, "已有节点身份，请使用原证书恢复")
				}
			}
			// Fixed-width 256-bit ticket. crypto/rand.Text may change length
			// between Go releases, while the terminal protocol is versioned.
			var nonce [32]byte
			rand.Read(nonce[:])
			result.Ticket = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(nonce[:])
			g.TicketHash = identity.Hash(result.Ticket)
			g.Scope = packageHash([]any{g.Progress.Serial, g.Catalog, g.Plan, g.Packages, req.Action})
			if err = persist.Save(tx, pasteKey+id, g); err != nil {
				return err
			}
			if err = audit(tx, "admin", "join_"+req.Action, id+" "+plan.Version+" "+plan.Deploy+" "+plan.Mode); err != nil {
				return err
			}
			result.Digest, result.Scope = plan.Digest, g.Scope
		}
		result.State, err = s.onboardingSnapshot(tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Server) preparePaste(ctx context.Context, req *pasteDecision) error {
	plan := &req.Plan
	if !nodechannel.Valid(plan.Mode) || directInstallOrigin(plan.Controller) != plan.Controller || plan.Controller == "" ||
		plan.Deploy != "native" && plan.Deploy != "docker" && plan.Deploy != "compose" ||
		len(plan.Grants) != 15 || strings.Trim(plan.Grants, "01") != "" || len(plan.Roots) > 16 {
		return problem(422, "请核对新节点可达的 HTTPS 管理地址、安装方式和本机授权")
	}
	sel := distribution.Selection{Native: plan.Deploy == "native", Docker: plan.Deploy != "native", Architectures: plan.Architectures, Drivers: plan.Drivers}
	if err := sel.Validate(); err != nil {
		return problem(422, err.Error())
	}
	if plan.Version != "dev" && (!updatecenter.ValidVersion(plan.Version) || semver.Compare(plan.Version, pasteMin) < 0) {
		return problem(422, "一次粘贴需要 v2.7.0 或更新的节点与同版接入脚本")
	}
	view := s.packageView()
	if req.Packages == "" || req.Packages != view.Review {
		return problem(409, "分发设置已更新，请重新核对")
	}
	cfg := view.Settings
	for _, base := range plan.Roots {
		if normal, e := distribution.MirrorURL(base); e != nil || normal != base {
			return problem(422, "无效的公开下载地址")
		}
	}
	pin := view.KnownPins[plan.Version]
	if plan.Version == cfg.Version && cfg.Digest != "" {
		pin = cfg.Digest
	}
	if (plan.Official || plan.OtherArch) && (!view.Capabilities["official"] || !cfg.AllowOfficial || cfg.MirrorOnly || plan.Version == "dev") {
		return problem(403, "本机不允许官方直连")
	}
	if plan.OtherArch {
		if (plan.Source != "cache" && plan.Source != "local") || plan.Version != cfg.Version || plan.Digest == "" || plan.Digest != cfg.Digest || len(cfg.Mirrors) > 0 {
			return problem(403, "当前来源不允许未缓存的架构从 GitHub 直连")
		}
		if err := s.verifyOtherArch(*plan, sel); err != nil {
			return err
		}
	}
	var m distribution.Snapshot
	switch plan.Source {
	case "official":
		if !plan.Official || len(plan.Roots) > 0 {
			return problem(422, "官方来源和下载地址不匹配")
		}
		if pin == "" {
			var err error
			pin, err = distribution.OfficialDigest(ctx, plan.Version)
			if err != nil {
				return problem(422, "无法取得对应正式版的可信清单，请先准备同版缓存")
			}
		}
		if plan.Digest != "" && plan.Digest != pin {
			return problem(409, "版本与清单不符，请刷新安装向导")
		}
		var err error
		m, err = distribution.OfficialManifest(ctx, plan.Version, pin)
		if err != nil {
			return problem(422, "无法取得同版发布清单，请检查 GitHub 或使用已核验的面板缓存")
		}
		plan.Digest = pin
	case "local", "cache", "remote", "mirror", "offline":
		if plan.Source != "offline" && len(plan.Roots) == 0 || plan.Source == "offline" && (len(plan.Roots) != 0 || plan.Official) {
			return problem(422, "请核对安装来源")
		}
		if plan.Version == cfg.Version && cfg.Digest != "" && plan.Digest != cfg.Digest {
			return problem(409, "发布清单已变更")
		}
		for _, release := range view.Releases {
			if release.Version != plan.Version || release.Digest != plan.Digest || (plan.Source != "mirror" && plan.Source != "offline" && release.Kind != plan.Source) {
				continue
			}
			if _, err := release.Required(sel); err != nil {
				continue
			}
			if !slices.ContainsFunc(sel.Architectures, func(a string) bool { return release.Files["hopaxis-claim-linux-"+a] == "" }) {
				m = release.Snapshot
				break
			}
		}
	default:
		return problem(422, "不支持的安装包来源")
	}
	if m.Digest == "" || m.Files["join-node.sh"] == "" || m.Files["setup-bbr.sh"] == "" {
		return problem(422, "请在节点安装包准备同版接入脚本、认领程序和所选架构的 Node")
	}
	if _, err := m.Required(sel); err != nil {
		return problem(422, err.Error())
	}
	for _, a := range sel.Architectures {
		if !distribution.ValidDigest(m.Files["hopaxis-claim-linux-"+a]) {
			return problem(422, "发布包缺少同版认领程序，请先升级节点安装包")
		}
	}
	return nil
}

var pasteArchitectures = []string{"amd64", "arm64", "armv7"}

// A partial cache can be used by all architectures only if the original
// independently pinned manifest also covers the missing architectures.
// Never make an outbound call or fall back after an integrity error here.
func (s *Server) verifyOtherArch(plan joinPlan, sel distribution.Selection) error {
	denied := problem(422, "同版清单未覆盖全部架构，请在向导选择已缓存的目标架构")
	var f *os.File
	var err error
	if plan.Source == "cache" && s.nodePackages.cache != nil {
		f, err = s.nodePackages.cache.OpenFile(plan.Version, plan.Digest, distribution.ManifestName)
	} else if plan.Source == "local" {
		root, e := os.OpenRoot(s.options.ReleaseDir)
		if e != nil {
			return denied
		}
		defer root.Close()
		f, err = distribution.OpenNodeFile(root, plan.Version, plan.Digest, distribution.ManifestName)
	}
	if err != nil || f == nil {
		return denied
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, distribution.MaxManifest+1))
	if err != nil {
		return denied
	}
	snapshot, err := distribution.ParseManifest(plan.Version, plan.Digest, raw)
	if err != nil {
		return denied
	}
	sel.Architectures = pasteArchitectures
	if _, err = snapshot.Required(sel); err != nil {
		return denied
	}
	for _, arch := range pasteArchitectures {
		if !distribution.ValidDigest(snapshot.Files["hopaxis-claim-linux-"+arch]) {
			return denied
		}
	}
	return nil
}

// Re-reading the marker in the same transaction handles both the old
// revoke/replace APIs and the new single-use flow. A deleted or rotated
// node never inherits an unexpired credential from an earlier installation.
func pasteForTask(tx *sql.Tx, id, scope string) (pasteGrant, string, error) {
	var marker, cert string
	var exp int64
	denied := problem(403, "接入授权无效或已撤销，请在面板重新复制")
	if len(id) == 0 || len(id) > 64 || len(scope) != 64 {
		return pasteGrant{}, "", denied
	}
	if err := tx.QueryRow("SELECT token,expires,cert FROM nodes WHERE id=?", id).Scan(&marker, &exp, &cert); err != nil {
		return pasteGrant{}, "", denied
	}
	g, err := readPaste(tx, id, marker)
	if err != nil {
		return g, "", err
	}
	if g.Plan.ID != id || !identity.Matches(g.Scope, scope) {
		return g, "", denied
	}
	return g, cert, nil
}

// Limit the public signing request to the same key type used for local
// identities. Never run an unbounded public-key operation on a guest CSR.
func joinCSR(raw []byte, name string) (*x509.CertificateRequest, bool) {
	if len(raw) == 0 || len(raw) > 4096 {
		return nil, false
	}
	req, err := x509.ParseCertificateRequest(raw)
	if err != nil || req.Subject.CommonName != name {
		return nil, false
	}
	key, ok := req.PublicKey.(*ecdsa.PublicKey)
	return req, ok && key.Curve == elliptic.P256() && req.CheckSignature() == nil
}

func (s *Server) claimPaste(req nodechannel.Claim) (string, error) {
	if len(req.ID) == 0 || len(req.ID) > 64 || len(req.Scope) != 64 || len(req.Ticket) != 52 {
		return "", problem(403, "接入票据格式错误")
	}
	csr, valid := joinCSR(req.CSR, nodechannel.ClaimPrefix+req.ID)
	if !valid {
		return "", problem(403, "认领签名无效")
	}
	var issued string
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nodePackages.mu.Lock()
	defer s.nodePackages.mu.Unlock()
	err := s.db.Update(func(tx *sql.Tx) error {
		g, _, err := pasteForTask(tx, req.ID, req.Scope)
		if err != nil {
			return err
		}
		if !identity.Matches(g.TicketHash, identity.Hash(req.Ticket)) || req.Binding != g.Plan.Binding ||
			!(slices.Contains(g.Plan.Architectures, req.Arch) || g.Plan.OtherArch && slices.Contains(pasteArchitectures, req.Arch)) || g.Plan.Fingerprint != s.fingerprint {
			return problem(403, "票据、节点或安装参数不符")
		}
		now := time.Now().UTC()
		if g.ClaimCertificate != "" {
			stored, e := parse(g.ClaimCertificate)
			if e != nil || !identity.Matches(identity.Fingerprint(stored), identity.Hash(string(csr.RawSubjectPublicKeyInfo))) || g.ClaimedArch != req.Arch {
				return problem(409, "接入命令已由其他本机密钥认领")
			}
			if !now.Before(g.Progress.Until) {
				return problem(410, "本机续办期限已过")
			}
			issued = g.ClaimCertificate
			return nil
		}
		if !now.Before(g.Progress.Expires) {
			return problem(410, "接入票据已过期，请在面板重新复制")
		}
		cur, err := s.heartbeatCatalog(tx)
		if err != nil {
			return err
		}
		if cur.revision != g.Catalog || s.nodePackages.review() != g.Packages {
			return problem(409, "目录或安装源已变化，请重新复制")
		}
		if err = requireNoSSH(tx, req.ID); err != nil {
			return err
		}
		issued, err = s.auth.Root.EnrollmentClient(req.ID, req.CSR)
		if err != nil {
			return problem(403, "不接受此认领公钥")
		}
		g.ClaimedArch, g.ClaimCertificate = req.Arch, issued
		g.Progress.Claimed, g.Progress.Until = now, now.Add(nodechannel.ResumeWindow)
		if err = persist.Save(tx, pasteKey+req.ID, g); err != nil {
			return err
		}
		return audit(tx, req.ID, "join_claim", req.ID)
	})
	return issued, err
}

func (s *Server) activatePaste(peer *x509.Certificate, req nodechannel.Activation) (string, error) {
	denied := problem(403, "续办凭据无效、已撤销或安装配置不符")
	if peer == nil || peer.Subject.CommonName != nodechannel.ClaimPrefix+req.ID || len(req.CSR) > 4096 {
		return "", denied
	}
	csr, valid := joinCSR(req.CSR, req.ID)
	if !valid {
		return "", denied
	}
	var issued string
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.db.Update(func(tx *sql.Tx) error {
		g, cert, err := pasteForTask(tx, req.ID, req.Scope)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if g.Plan.Controller != req.Controller || g.Plan.Mode != req.Mode || g.Plan.Version != req.Version || s.fingerprint != g.Plan.Fingerprint ||
			g.Progress.Claimed.IsZero() || !now.Before(g.Progress.Until) || now.Before(peer.NotBefore) || !now.Before(peer.NotAfter) ||
			!identity.Matches(g.ClaimCertificate, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: peer.Raw}))) {
			return denied
		}
		if err = requireNoSSH(tx, req.ID); err != nil {
			return err
		}
		if cert != "" {
			leaf, e := parse(cert)
			if e != nil || !identity.Matches(identity.Fingerprint(leaf), identity.Hash(string(csr.RawSubjectPublicKeyInfo))) ||
				g.Plan.ExpectedKey != "" && !identity.Matches(identity.Fingerprint(leaf), g.Plan.ExpectedKey) {
				return problem(409, "该节点已绑定其他密钥，未替换身份")
			}
			issued = cert
			if !g.Progress.Activated.IsZero() {
				return nil
			}
		} else {
			if g.Plan.ExpectedKey != "" {
				return denied
			}
			cur, e := s.heartbeatCatalog(tx)
			if e != nil {
				return e
			}
			if cur.revision != g.Catalog {
				return problem(409, "目录已变化，请重新核对后接入")
			}
			issued, err = s.auth.Root.Client(req.ID, req.CSR)
			if err != nil {
				return denied
			}
			if _, err = tx.Exec("UPDATE nodes SET cert=? WHERE id=?", issued, req.ID); err != nil {
				return err
			}
		}
		g.Progress.Activated = now
		g.ActivatedCert = identity.Hash(issued)
		g.TicketHash = "" // No further ticket claims. An identical TLS client may recover a lost response.
		if err = persist.Save(tx, pasteKey+req.ID, g); err != nil {
			return err
		}
		return audit(tx, req.ID, "enrolled", req.ID)
	})
	return issued, err
}

func channelRollbackBlocked(id string) error {
	return problem(409, "节点 "+id+" 正通过 HTTPS 反代接入。目标版本不支持此通道，请先切换并验证直连双向 TLS")
}

// Use the authenticated transport, never a forwarded header, an inferred
// hostname or the requested mode. Auto mode over direct TLS remains compatible.
func guardChannelRollback(db persist.DB) error {
	rows, err := db.Query("SELECT id,cert<>'',status FROM nodes")
	if err != nil {
		return err
	}
	defer rows.Close()
	var pending []string
	for rows.Next() {
		var id string
		var raw []byte
		var enrolled bool
		if err = rows.Scan(&id, &enrolled, &raw); err != nil {
			return err
		}
		var st spec.NodeStatus
		if err = decodeNodeStatus(&st, enrolled, raw); err != nil {
			return err
		}
		if st.ViaWSS {
			return channelRollbackBlocked(id)
		}
		if st.LastSeen == nil {
			pending = append(pending, id)
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if err = rows.Close(); err != nil {
		return err
	}
	for _, id := range pending {
		var marker, cert string
		var expires int64
		if err = db.QueryRow("SELECT token,expires,cert FROM nodes WHERE id=?", id).Scan(&marker, &expires, &cert); err != nil {
			return err
		}
		g, e := readPaste(db, id, marker)
		if e != nil {
			return e
		}
		if time.Now().Before(g.Progress.Expires) || time.Now().Before(g.Progress.Until) {
			return problem(409, "节点 "+id+" 有未完成的一次粘贴授权，请先完成接入或撤销命令")
		}
	}
	return nil
}
