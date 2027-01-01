package control

import (
	"database/sql"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/access"
	"github.com/Loong1996/HopAxis/v2/internal/geodata"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

func init() {
	register(module{Run: runAccess, Routes: func(s *Server, mux *http.ServeMux) {
		s.adminRoute(mux, "GET /access", s.accessStatus)
		s.adminRoute(mux, "POST /access/check", s.accessCheck)
		s.adminRoute(mux, "POST /access/refresh", s.accessRefresh)
	}})
}

func (s *Server) accessStatus(_ *http.Request) (any, error) {
	db, err := geodata.Builtin()
	if err != nil {
		return nil, err
	}
	countries, err := geodata.Countries()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.access.load(s.db); err != nil {
		return nil, err
	}
	out := s.access.status()
	out["operators"] = access.Operators()
	out["countries"] = countries
	out["provinces"] = geodata.Provinces()
	out["database"] = db.Metadata()
	return out, nil
}

// Preview uses the same matcher as Node. In particular, it never triggers a
// lookup of an unsaved host and never feeds source analytics into admission.
func (s *Server) accessCheck(r *http.Request) (any, error) {
	var cmd struct {
		Group spec.AccessGroup `json:"group"`
		IP    string           `json:"ip"`
	}
	if err := decode(r, &cmd); err != nil {
		return nil, err
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(cmd.IP))
	ip = ip.Unmap()
	if err != nil || !access.GoodIP(ip) {
		return nil, problem(422, "请输入单个 IPv4 或 IPv6 地址")
	}
	groups, err := access.Normalize([]spec.AccessGroup{cmd.Group})
	if err != nil {
		return nil, problem(422, err.Error())
	}
	names := access.Domains(groups)
	s.mu.Lock()
	if err = s.access.load(s.db); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	dns := s.access.records.For(names, 0)
	s.mu.Unlock()
	rt, err := access.New(groups, dns)
	if err != nil {
		return nil, problem(422, err.Error())
	}
	db, err := geodata.Builtin()
	if err != nil {
		return nil, err
	}
	geo := db.Lookup(ip)
	return map[string]any{"result": rt.Match(cmd.Group.ID, ip), "ip": ip.String(), "location": geo, "detail": db.Details(ip), "operator": access.OperatorID(geo.ASN)}, nil
}

func (s *Server) accessRefresh(r *http.Request) (any, error) {
	var cmd struct {
		Name     string `json:"name"`
		Revision int64  `json:"revision"`
		Forget   string `json:"forget"`
		Checked  int64  `json:"checked"`
		Confirm  bool   `json:"confirm"`
	}
	if err := decode(r, &cmd); err != nil {
		return nil, err
	}
	session := sshSession(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	a := &s.access
	if !now.Before(s.sessions[session]) {
		return nil, problem(401, "登录已过期")
	}
	if err := a.load(s.db); err != nil {
		return nil, err
	}
	record, ok := a.records[cmd.Name]
	if !ok {
		return nil, problem(404, "该域名未在当前访问规则中")
	}
	if cmd.Forget != "" {
		if !cmd.Confirm || !slices.Contains([]string{"ipv4", "ipv6"}, cmd.Forget) {
			return nil, problem(422, "请确认要清除的地址族")
		}
		if record.Checked != cmd.Checked || a.running[cmd.Name] {
			return nil, problem(409, "解析状态已改变，请刷新后核对")
		}
		family := &record.IPv4
		if cmd.Forget == "ipv6" {
			family = &record.IPv6
		}
		if len(family.IPs) == 0 || family.Error == "" {
			return nil, problem(409, "仅能清除解析失败后保留的旧地址")
		}
		*family = access.Family{Error: "cleared"}
	} else if a.running[cmd.Name] || a.force[cmd.Name] || now.Unix()-record.Checked < 5 {
		return nil, problem(429, "正在解析或刚刚完成，请稍后刷新")
	}
	err := s.db.Update(func(tx *sql.Tx) error {
		var revision int64
		if err := tx.QueryRow("SELECT revision FROM versions ORDER BY revision DESC LIMIT 1").Scan(&revision); err != nil {
			return err
		}
		if cmd.Revision != revision {
			return problem(409, "访问规则已更新，请刷新后重试")
		}
		action := "access_refresh"
		if cmd.Forget != "" {
			action = "access_clear_" + cmd.Forget
			if err := persist.Save(tx, accessPrefix+cmd.Name, record); err != nil {
				return err
			}
			persist.Notify(tx, "access", "clear")
		}
		return audit(tx, "admin", action, identity.Hash(cmd.Name))
	})
	if err != nil {
		return nil, err
	}
	if cmd.Forget != "" {
		for id, d := range a.deliveries {
			if _, ok := d.value.Answers[cmd.Name]; ok {
				s.wakeNode(id)
			}
		}
		return map[string]bool{"cleared": true}, nil
	}
	a.force[cmd.Name] = true
	a.notify()
	return map[string]bool{"queued": true}, nil
}
