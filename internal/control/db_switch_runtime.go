package control

import (
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

type databaseRuntime struct {
	mu        sync.Mutex
	closing   bool
	busy      bool
	uploading bool
	cleanup   *time.Timer
	restart   chan struct{}
	wg        sync.WaitGroup
	job       databaseJob
	ticket    databaseTicket
	owner     string
}

type databaseJob struct {
	ID          string    `json:"id"`
	Action      string    `json:"action"`
	Driver      string    `json:"driver"`
	Phase       string    `json:"phase"`
	At          time.Time `json:"at"`
	Tables      int       `json:"tables"`
	Total       int       `json:"total"`
	Rows        int64     `json:"rows"`
	Message     string    `json:"message,omitempty"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	SHA256      string    `json:"sha256,omitempty"`
}

type databaseTicket struct {
	panel                                                        *PanelSession
	pin                                                          string
	reviewed, includeAudit                                       bool
	profilesRevision                                             int64
	token, session, target, digest, action, backup, file, driver string
	revision                                                     int64
	expires                                                      time.Time
}

// DatabaseRestart is subscribed to by the controller host before serving.
// A standalone Handler without a restart supervisor cannot authorize a switch.
func (s *Server) DatabaseRestart() <-chan struct{} {
	d := &s.database
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.restart == nil {
		d.restart = make(chan struct{})
	}
	return d.restart
}

func (d *databaseRuntime) close() {
	d.mu.Lock()
	d.closing = true
	d.clearTicket()
	d.mu.Unlock()
	d.wg.Wait()
}

// The ordinary request gate is held exclusively during a switch. Authenticate
// the primary browser cookie against RAM only. Do not query a staff/API token
// or touch either database while the writer is drained.
func (s *Server) databaseProgress(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != "GET" || r.URL.Path != "/api/v2/database/job" {
		return false
	}
	if !s.primaryAdmin(r) {
		write(w, nil, problem(401, "请以主管理员身份重新登录"))
		return true
	}
	s.database.mu.Lock()
	j := s.database.job
	s.database.mu.Unlock()
	write(w, j, nil)
	return true
}

func (s *Server) primaryAdmin(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	if err != nil || strings.HasPrefix(c.Value, "staff.") || r.Header.Get("Authorization") != "" {
		return false
	}
	session := browserHash(r, cookieName)
	s.mu.Lock()
	defer s.mu.Unlock()
	return session != "" && time.Now().Before(s.sessions[session])
}

func (d *databaseRuntime) clearTicket() {
	if d.cleanup != nil {
		d.cleanup.Stop()
		d.cleanup = nil
	}
	if file := d.ticket.file; file != "" {
		os.Remove(file)
	}
	d.ticket = databaseTicket{}
}
