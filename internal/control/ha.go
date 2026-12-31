package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sync/atomic"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
)

var memberID = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,47}$")

const haMaintenance = "自动接管运行中，请先停止所有备用面板并以单机模式执行此操作"

// Use the original installation, root and node-facing public key together.
// Neither the administrator password nor a secret used to log in is part of
// the pin. The same address must work on every member through the TCP proxy.
func clusterPin(p persist.PrimaryProfile, root, fp, origin string) string {
	return identity.Hash("hopaxis/ha/1\x00" + p.Driver + "\x00" + p.ID + "\x00" + root + "\x00" + fp + "\x00" + origin)
}

type haRuntime struct {
	started time.Time
	checked atomic.Int64
}

func (o Options) HAEnabled() bool { return o.HAID != "" || o.HAPin != "" }
func (o Options) ValidateHA() error {
	if !o.HAEnabled() {
		return nil
	}
	if !memberID.MatchString(o.HAID) || !databaseSHA.MatchString(o.HAPin) || o.Advertise == "" {
		return errors.New("自动接管须设置独立的实例名、已有主库的 64 位小写接管指纹和固定 HTTPS 管理地址")
	}
	if o.UpdateBridge != "" || o.Password != "" {
		return errors.New("自动接管不接受首次管理员密码或单机自动升级，请先完成初始化并统一维护各实例")
	}
	return nil
}

func (o Options) haCheck(host string) persist.ControllerCheck {
	return func(p persist.PrimaryProfile, raw []byte) error {
		var c credentials
		if json.Unmarshal(raw, &c) != nil || c.Root.Cert == "" || c.Root.Key == "" || len(c.PasswordHash) == 0 {
			return errors.New("自动接管缺少原控制器身份")
		}
		cert, err := c.Server.TLS()
		if o.CertFile != "" || o.KeyFile != "" {
			cert, err = identity.LoadTLS(o.CertFile, o.KeyFile)
		}
		if err != nil || cert.Leaf == nil || cert.Leaf.VerifyHostname(host) != nil {
			return errors.New("自动接管的证书与固定管理地址不匹配")
		}
		if !identity.Matches(o.HAPin, clusterPin(p, c.Root.Cert, identity.Fingerprint(cert.Leaf), o.Advertise)) {
			return errors.New("自动接管指纹与主库、管理身份或固定入口不符")
		}
		return nil
	}
}

func (s *Server) CheckWriter(ctx context.Context) error {
	if !s.options.HAEnabled() {
		return s.db.PingContext(ctx)
	}
	if err := s.db.VerifyPrimary(ctx); err != nil {
		return err
	}
	s.ha.checked.Store(time.Now().UnixMilli())
	return nil
}

func (s *Server) haInfo(p persist.PrimaryProfile) map[string]any {
	if !s.db.External() || p.ID == "" {
		return nil
	}
	o := s.options
	out := map[string]any{"active": o.HAEnabled()}
	if o.Advertise != "" {
		out["pin"] = clusterPin(p, s.auth.Root.Cert, s.fingerprint, o.Advertise)
		out["origin"] = o.Advertise
	}
	if o.HAEnabled() {
		out["member"] = o.HAID
		out["since"] = s.ha.started.UnixMilli()
		out["checked"] = s.ha.checked.Load()
	}
	return out
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if err := s.CheckWriter(ctx); err != nil {
		write(w, nil, problem(http.StatusServiceUnavailable, "控制器主库暂不可用"))
		return
	}
	write(w, nil, nil)
}
