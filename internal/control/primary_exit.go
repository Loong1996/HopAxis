package control

import (
	"database/sql"
	"errors"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type publicExitGrant struct {
	Revision   int64
	Key, Grant string
	Sample     *spec.PublicExitSample
}
type publicExitView struct {
	Revision  int64  `json:"revision"`
	Identity  string `json:"identity"`
	IPv4      bool   `json:"ipv4"`
	IPv6      bool   `json:"ipv6"`
	At        int64  `json:"at,omitempty"`
	Fallback4 string `json:"fallback4,omitempty"`
	Fallback6 string `json:"fallback6,omitempty"`
}

func exitKey(id string) string { return "operator/exit-v1/" + id }
func exitValue(raw string, v4 bool) string {
	ip, err := netip.ParseAddr(raw)
	if err != nil || ip.Is4() != v4 || ip.Is4In6() || !spec.PublicSelfIP(ip) {
		return ""
	}
	return ip.String()
}

// A fresh observation can only fill the public display slot for its own
// family. Never promote a NAT observation into interfaceIPs or DDNS.
func (g publicExitGrant) view(key string, st spec.NodeStatus, now time.Time) publicExitView {
	v := publicExitView{Revision: g.Revision, Identity: key}
	if key == "" || g.Key != key || g.Grant == "" {
		return v
	}
	family, _, _ := strings.Cut(g.Grant, "/")
	v.IPv4 = strings.Contains(family, "4")
	v.IPv6 = strings.Contains(family, "6")
	m := g.Sample
	if m == nil || m.Grant != g.Grant || m.At > now.Unix() || now.Unix()-m.At >= 180 || !st.Enrolled || !st.Online || st.Diverged || st.Error != "" || !recentInterfaces(st.Resources, now) {
		return v
	}
	v.At = m.At
	if v.IPv4 {
		v.Fallback4 = exitValue(m.IPv4, true)
	}
	if v.IPv6 {
		v.Fallback6 = exitValue(m.IPv6, false)
	}
	ips, _ := interfaceIPs(st.Resources)
	for _, ip := range ips {
		if ip.Is4() {
			v.Fallback4 = ""
		} else {
			v.Fallback6 = ""
		}
	}
	return v
}
func publicExitExchange(tx *sql.Tx, id, key string, m *spec.PublicExitSample, reply *spec.Reply, now time.Time) error {
	var g publicExitGrant
	if e := tgLoad(tx, exitKey(id), &g); e != nil {
		return e
	}
	if g.Key != key || g.Grant == "" {
		return nil
	}
	reply.Features = append(reply.Features, spec.PublicExitFeature+g.Grant)
	if m == nil || m.Grant != g.Grant || m.At > now.Unix() || now.Unix()-m.At >= 180 || g.Sample != nil && g.Sample.At >= m.At {
		return nil
	}
	family, _, _ := strings.Cut(g.Grant, "/")
	g.Sample = &spec.PublicExitSample{Grant: g.Grant, At: m.At}
	if strings.Contains(family, "4") {
		g.Sample.IPv4 = exitValue(m.IPv4, true)
	}
	if strings.Contains(family, "6") {
		g.Sample.IPv6 = exitValue(m.IPv6, false)
	}
	return persist.Save(tx, exitKey(id), g)
}
func (s *Server) publicExit(r *http.Request) (any, error) {
	id := r.PathValue("id")
	var in struct {
		Revision int64  `json:"revision"`
		Identity string `json:"identity"`
		IPv4     bool   `json:"ipv4"`
		IPv6     bool   `json:"ipv6"`
		Confirm  bool   `json:"confirm"`
	}
	if r.Method == http.MethodPost {
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if !in.Confirm && (in.IPv4 || in.IPv6) {
			return nil, problem(422, "请确认向固定 ipify 服务发送查询")
		}
	}
	var out publicExitView
	err := s.db.Update(func(tx *sql.Tx) error {
		cur, e := current(tx)
		if e != nil {
			return e
		}
		if _, ok := getNode(cur.Catalog, id); !ok {
			return problem(404, "主机不存在")
		}
		var cert string
		e = tx.QueryRow("SELECT cert FROM nodes WHERE id=?", id).Scan(&cert)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		c, e := parse(cert)
		if e != nil {
			return problem(409, "请先接入节点")
		}
		key := identity.Fingerprint(c)
		var g publicExitGrant
		if e = tgLoad(tx, exitKey(id), &g); e != nil {
			return e
		}
		if r.Method == http.MethodPost {
			if g.Revision != in.Revision || key != in.Identity {
				return problem(409, "节点身份或授权已变化，请刷新")
			}
			g = publicExitGrant{Revision: g.Revision + 1, Key: key}
			family := ""
			if in.IPv4 {
				family += "4"
			}
			if in.IPv6 {
				family += "6"
			}
			if family != "" {
				g.Grant = family + "/" + identity.Random()
			}
			if e = persist.Save(tx, exitKey(id), g); e != nil {
				return e
			}
			if e = audit(tx, "admin", "hosts.public-exit", id+"/"+family); e != nil {
				return e
			}
		}
		st, e := status(tx, id)
		if e != nil {
			return e
		}
		out = g.view(key, st, time.Now())
		return nil
	})
	return out, err
}
func init() {
	register(module{App: "observe", Routes: func(s *Server, mux *http.ServeMux) {
		for _, method := range []string{"GET", "POST"} {
			s.adminRoute(mux, method+" /hosts/{id}/public-exit", s.publicExit)
		}
	}})
}
