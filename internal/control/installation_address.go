package control

import (
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/sshinstall"
)

// This is a hint for newly generated enrollment commands. It must never
// change a bound listener, a download mirror, a trusted origin or a live Node.
const installAddressKey = "installation-address/v1"

type installAddress struct {
	Revision int64  `json:"revision"`
	Origin   string `json:"origin"`
}

type installAddressView struct {
	installAddress
	Advertised string `json:"advertised,omitempty"`
}

// Accept direct origins only. Loopback tunnels and relays require a separate
// per-installation decision. Never resolve a submitted name from the panel.
func directInstallOrigin(raw string) string {
	v := strings.TrimSuffix(strings.TrimSpace(raw), "/")
	if len(v) > 280 || !sshinstall.ValidOrigin(v, false) || !spec.ValidManagementEndpoint(v) {
		return ""
	}
	u, _ := url.Parse(v)
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.String()
	} else {
		// A numeric last label can be interpreted as an IPv4 literal by
		// browsers, including non-standard loopback forms such as 0x7f000001.
		last := host[strings.LastIndexByte(host, '.')+1:]
		if strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x") && strings.Trim(last[2:], "0123456789abcdef") == "" {
			return ""
		}
	}
	port, _ := strconv.Atoi(u.Port())
	if port != 0 && port != 443 {
		host = net.JoinHostPort(host, strconv.Itoa(port))
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return "https://" + host
}

func readInstallAddress(db persist.DB) (installAddress, error) {
	var v installAddress
	err := persist.Load(db, installAddressKey, &v)
	if errors.Is(err, sql.ErrNoRows) {
		return installAddress{}, nil
	}
	return v, err
}

func (s *Server) installAddressView() (installAddressView, error) {
	v, err := readInstallAddress(s.db)
	return installAddressView{installAddress: v, Advertised: directInstallOrigin(s.options.Advertise)}, err
}

func (s *Server) installAddressRoutes(mux *http.ServeMux) {
	s.adminRoute(mux, "GET /installation-address", func(r *http.Request) (any, error) {
		return s.installAddressView()
	})
	s.adminRoute(mux, "POST /installation-address", func(r *http.Request) (any, error) {
		var req struct {
			Revision *int64  `json:"revision"`
			Origin   *string `json:"origin"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if req.Revision == nil || req.Origin == nil {
			return nil, problem(422, "请核对节点接入地址和设置版本。")
		}
		origin := directInstallOrigin(*req.Origin)
		if *req.Origin != "" && origin == "" {
			return nil, problem(422, "请填写非回环的 HTTPS 根地址，不含路径、凭据或查询参数。")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		var v installAddress
		err := s.db.Update(func(tx *sql.Tx) error {
			current, err := readInstallAddress(tx)
			if err != nil {
				return err
			}
			if current.Revision != *req.Revision {
				return problem(409, "节点接入地址已更新，请重新打开设置。")
			}
			v = current
			if current.Origin == origin {
				return nil
			}
			v.Revision++
			v.Origin = origin
			if err := persist.Save(tx, installAddressKey, v); err != nil {
				return err
			}
			target := origin
			if target == "" {
				target = "auto"
			}
			return audit(tx, "admin", "installation_address", target)
		})
		return v, err
	})
}
