package control

import (
	"errors"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/nativepack"
)

// Configuration and installation are separate. Only the packaged component
// matching the controller's compile-time pin may back a linked application.
func (s *Server) nativeChange(r *http.Request) (any, error) {
	var q nativepack.PackageRequest
	if err := decode(r, &q); err != nil {
		return nil, err
	}
	session := browserHash(r, cookieName)
	if session == "" || r.Header.Get("Authorization") != "" {
		return nil, problem(403, "仅限主管理员会话")
	}
	check := func() error {
		if r.Context().Err() != nil || !time.Now().Before(s.sessions[session]) {
			return problem(401, "请重新登录")
		}
		cfg := s.apps.value.Load()
		if cfg.Revision != q.Revision {
			return problem(409, "应用配置已变化，请刷新")
		}
		if q.Action == "remove" && cfg.Status[q.ID] == "enabled" {
			return problem(409, "请先停用相应应用")
		}
		return nil
	}
	// No server or database lock may be held during a download.
	s.mu.Lock()
	err := check()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	item, err := nativepack.Prepare(r.Context(), q)
	if err != nil {
		return nil, problem(409, err.Error())
	}
	defer item.Close()
	s.apps.gate.Lock()
	defer s.apps.gate.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = check(); err != nil {
		return nil, err
	}
	ref := q.ID + "/" + q.Digest
	if err = audit(s.db, "admin", "component_"+q.Action+"_pending", ref); err != nil {
		return nil, err
	}
	if err = item.Commit(); err != nil {
		if e := audit(s.db, "admin", "component_"+q.Action+"_failed", ref); e != nil {
			return nil, e
		}
		if errors.Is(err, nativepack.Missing) {
			return nil, problem(409, nativepack.Missing.Error())
		}
		return nil, problem(409, "组件文件已改变或无法保存，请刷新后核对")
	}
	if err = audit(s.db, "admin", "component_"+q.Action, ref); err != nil {
		return nil, problem(500, "组件文件已变更，写入回执失败，请重新检查")
	}
	return nativepack.Inventory(), nil
}
