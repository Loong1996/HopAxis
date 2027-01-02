package control

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

// A retained installation is offered only after an explicit reinstall. A
// routine restart or upgrade must never put the dashboard back into setup.
const activePanel = "active-installation"

func installationDir(root string) (string, error) {
	path := filepath.Join(root, activePanel)
	fi, e := os.Lstat(path)
	if errors.Is(e, os.ErrNotExist) {
		return root, nil
	}
	invalid := errors.New("请检查 active-installation 和原数据目录，未创建新控制器")
	if e != nil || !fi.Mode().IsRegular() || fi.Size() != 26 || fi.Mode().Perm()&0077 != 0 {
		return "", invalid
	}
	b, e := os.ReadFile(path)
	if e != nil || !panelUploadID.Match(b) {
		return "", invalid
	}
	dir := filepath.Join(root, "installations", string(b))
	if !panelPrivate(filepath.Dir(dir), true) || !panelPrivate(dir, true) {
		return "", invalid
	}
	if _, e = os.Lstat(filepath.Join(dir, "controller.db")); e != nil && !persist.ExternalController(dir) {
		return "", invalid
	}
	return dir, nil
}
func (s *Server) offerReuse() bool {
	if s.startup.Required || s.options.UpdateBridge == "" {
		return false
	}
	st, e := os.Lstat(filepath.Join(s.options.UpdateBridge, "reinstalled"))
	return e == nil && st.Mode().IsRegular() && st.Size() == 0
}

func (p *PanelSession) source(r *http.Request) (any, error) {
	var q struct {
		Mode    string `json:"mode"`
		Confirm bool   `json:"confirm"`
	}
	if err := decode(r, &q); err != nil {
		return nil, err
	}
	s := p.s
	p.mu.Lock()
	defer p.mu.Unlock()
	if s.startup.Required || p.trial != nil {
		return nil, problem(409, "当前安装状态已变化，请重新载入")
	}
	if q.Mode == "reuse" {
		if s.offerReuse() {
			if e := os.Remove(filepath.Join(s.options.UpdateBridge, "reinstalled")); e != nil && !os.IsNotExist(e) {
				return nil, e
			}
		}
		return nil, nil
	}
	if q.Mode != "new" || !q.Confirm || !s.offerReuse() || s.options.HAEnabled() || os.Getenv("HOPAXIS_DB_DRIVER") != "" || os.Getenv("HOPAXIS_DB_DSN_FILE") != "" {
		return nil, problem(409, "仅在保留数据重装后可新建独立面板")
	}
	if err := s.requireRecent(r); err != nil {
		return nil, err
	}
	d := &s.database
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := p.available(); err != nil {
		return nil, err
	}
	cur, e := current(s.db)
	if e != nil {
		return nil, e
	}
	base := p.host.root
	parent := filepath.Join(base, "installations")
	if e = os.MkdirAll(parent, 0700); e != nil || !panelPrivate(parent, true) {
		return nil, problem(409, "请检查独立数据目录")
	}
	id := identity.Random()
	dir := filepath.Join(parent, id)
	if e = os.Mkdir(dir, 0700); e != nil {
		return nil, e
	}
	committed := false
	defer func() {
		if !committed {
			os.RemoveAll(dir)
		}
	}()
	local, e := persist.Open(dir, "controller", primarySchema())
	if e != nil {
		return nil, e
	}
	// Seed only the administrator's sign-in proof. The independent panel gets
	// a new management CA and no accounts, tokens, nodes, jobs or credentials.
	fresh := &Server{db: local, options: p.host.base}
	fresh.options.DataDir = dir
	fresh.options.UnattendedSetup = false
	fresh.options.Password = identity.Random()
	origin, _ := url.Parse(fresh.options.Advertise)
	name := ""
	if origin != nil {
		name = origin.Hostname()
	}
	if e = fresh.init(name); e != nil {
		local.Close()
		return nil, e
	}
	temp, e := os.CreateTemp(base, ".installation-")
	if e != nil {
		local.Close()
		return nil, e
	}
	defer os.Remove(temp.Name())
	_, e = temp.WriteString(id)
	if e = errors.Join(e, temp.Sync(), temp.Close()); e != nil {
		local.Close()
		return nil, e
	}
	closed := false
	defer func() {
		if !closed {
			local.Close()
		}
	}()
	e = s.approveLifecycle(r, lifecycleApproval{Confirm: true}, func(tx *sql.Tx) error {
		if err := s.panelReady(tx, cur.Revision); err != nil {
			return err
		}
		factor, e := readAdminFactor(tx)
		if e != nil {
			return e
		}
		fresh.auth.PasswordHash = s.auth.PasswordHash
		if e = local.Update(func(next *sql.Tx) error {
			if err := persist.Save(next, "auth", fresh.auth); err != nil {
				return err
			}
			return persist.Save(next, adminFactorKey, factor)
		}); e != nil {
			return e
		}
		closed = true
		if e = local.Close(); e != nil {
			return e
		}
		if e = syncDirectory(parent); e != nil {
			return e
		}
		return audit(tx, "admin", "setup_isolate", id)
	})
	if e != nil {
		return nil, e
	}
	if e = os.Rename(temp.Name(), filepath.Join(base, activePanel)); e != nil {
		return nil, e
	}
	committed = true
	_ = syncDirectory(base)
	_ = os.Remove(filepath.Join(s.options.UpdateBridge, "reinstalled"))
	p.host.base.DataDir = dir
	p.host.saved = panelBinding{}
	p.restart()
	return map[string]bool{"relogin": true}, nil
}
