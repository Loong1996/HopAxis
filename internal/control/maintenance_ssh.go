package control

import (
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

//go:embed upgrade-node.sh
var upgradeSSH string

type upgradeTicket struct {
	session, node, key, version, current string
	accelerate                           bool
	until                                time.Time
}

var upgradeNodeID = regexp.MustCompile("^[A-Za-z0-9._-]{1,96}$")

func (s *Server) sshUpgradeCommand(r *http.Request) (any, error) {
	var in struct {
		Node       string `json:"node"`
		Current    string `json:"current"`
		Version    string `json:"version"`
		Origin     string `json:"origin"`
		Accelerate bool   `json:"accelerate"`
		Confirm    bool   `json:"confirm"`
	}
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	origin := directInstallOrigin(in.Origin)
	if origin == "" || strings.ContainsAny(origin, "'\\\n\r") {
		return nil, problem(422, "请填写节点可达的管理面板 HTTPS 根地址")
	}
	if !in.Confirm || !upgradeNodeID.MatchString(in.Node) || !updatecenter.ValidVersion(in.Current) || !updatecenter.ValidVersion(in.Version) || !updatecenter.Newer(in.Version, in.Current) {
		return nil, problem(422, "请核对当前节点和目标正式版本，确认升级窗口")
	}
	now := time.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := status(s.db, in.Node)
	if err != nil {
		return nil, err
	}
	if !st.Online || st.Version != in.Current || st.Diverged || st.Update != nil && st.Update.Busy || !slices.Contains(st.Drivers, "maint-v1") || !slices.Contains(st.Drivers, "updates-v1") {
		return nil, problem(409, "节点版本、在线状态或升级授权已变化")
	}
	key, err := streamPeerID(s.db, in.Node)
	if err != nil || key == "" {
		return nil, problem(409, "节点身份尚未确认")
	}
	if s.sshUpgrade == nil {
		s.sshUpgrade = map[string]upgradeTicket{}
	}
	for k, x := range s.sshUpgrade {
		if !now.Before(x.until) || x.node == in.Node || !now.Before(s.sessions[x.session]) {
			delete(s.sshUpgrade, k)
		}
	}
	if len(s.sshUpgrade) >= 128 {
		return nil, problem(429, "未使用的升级指令过多，请稍后重试")
	}
	if err = audit(s.db, "admin", "maintenance.ssh.issue", in.Node+" "+in.Version); err != nil {
		return nil, err
	}
	token := identity.Random()
	grant := upgradeTicket{browserHash(r, cookieName), in.Node, key, in.Version, in.Current, in.Accelerate, now.Add(5 * time.Minute)}
	s.sshUpgrade[identity.Hash(token)] = grant
	public, _ := hex.DecodeString(s.fingerprint)
	cmd := strings.NewReplacer("@NODE@", in.Node, "@PIN@", s.fingerprint, "@CURLPIN@", base64.StdEncoding.EncodeToString(public), "@FROM@", in.Current, "@TO@", in.Version, "@TOKEN@", token, "@PANEL@", origin).Replace(upgradeSSH)
	return map[string]any{"command": cmd, "expires": grant.until}, nil
}

func (s *Server) runSSHTicket(w http.ResponseWriter, r *http.Request) {
	// This handler can only consume a pre-approved single-use request. It
	// cannot accept targets, addresses, download sources or new actions.
	w.Header().Set("Cache-Control", "no-store")
	if r.TLS == nil || r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/json" {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 512)
	var in struct {
		Ticket string `json:"ticket"`
	}
	if decode(r, &in) != nil || len(in.Ticket) < 24 || len(in.Ticket) > 64 {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := identity.Hash(in.Ticket)
	grant, ok := s.sshUpgrade[k]
	delete(s.sshUpgrade, k)
	if !ok || !time.Now().Before(grant.until) || !time.Now().Before(s.sessions[grant.session]) {
		http.NotFound(w, r)
		return
	}
	err := s.db.Update(func(tx *sql.Tx) error {
		key, e := streamPeerID(tx, grant.node)
		if e != nil || key != grant.key {
			return problem(409, "节点身份已变化")
		}
		return queueMaintenanceTx(tx, maintRequest{Nodes: []string{grant.node}, Action: "upgrade", Version: grant.version, Accelerate: grant.accelerate, Expected: map[string]maintenanceSelection{grant.node: {Current: grant.current}}}, "admin/ssh")
	})
	if err != nil {
		http.Error(w, "升级条件已变化，请重新签发", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
