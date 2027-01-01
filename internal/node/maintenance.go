package node

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

func managementProxyURL(origin, address string) (*url.URL, error) {
	u, err := spec.ProxyAddress(address)
	if err != nil {
		return nil, err
	}
	if u == nil && address != "direct" {
		request, err := http.NewRequest(http.MethodGet, origin, nil)
		if err != nil {
			return nil, err
		}
		u, err = http.ProxyFromEnvironment(request)
		if err != nil {
			return nil, errors.New("系统代理配置无效")
		}
	}
	return u, nil
}
func managementUsesProxy(origin, address string) bool {
	u, e := managementProxyURL(origin, address)
	return e != nil || u != nil
}

// A management client has exactly one destination. Freeze its proxy choice
// before creating the pool. An HTTPS proxy needs normal hostname verification
// and must never receive the controller's client certificate or SPKI pin.
func proxyTransport(t *http.Transport, origin, address string, roots *x509.CertPool) error {
	u, err := managementProxyURL(origin, address)
	if err != nil {
		return err
	}
	t.Proxy, t.DialTLSContext = nil, nil
	if u != nil {
		t.Proxy = http.ProxyURL(u)
		if u.Scheme == "https" {
			// net/http uses this dialer for the outer connection. After CONNECT
			// it negotiates a separate tunnel using t.TLSClientConfig.
			outer := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 8 * time.Second},
				Config: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}}
			t.DialTLSContext = outer.DialContext
			if underlying := t.DialContext; underlying != nil {
				// Preserve transport accounting below TLS without giving
				// the outer HTTPS proxy the Node certificate or SPKI pin.
				t.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
					raw, err := underlying(ctx, network, addr)
					if err != nil {
						return nil, err
					}
					cfg := outer.Config.Clone()
					cfg.ServerName = u.Hostname()
					conn := tls.Client(raw, cfg)
					if err = conn.HandshakeContext(ctx); err != nil {
						raw.Close()
						return nil, err
					}
					return conn, nil
				}
			}
		}
	}
	return nil
}
func (n *Node) loadProxy() error {
	e := persist.Load(n.db, "proxy", &n.proxy)
	if errors.Is(e, sql.ErrNoRows) {
		if n.o.ProxyFile == "" {
			return nil
		}
		b, e := os.ReadFile(n.o.ProxyFile)
		if e != nil {
			return e
		}
		n.proxy = strings.TrimSpace(string(b))
		return nil
	}
	return e
}

// Stage a management-only transport. Prove a complete mTLS round trip to
// this controller using the existing key pin before changing persistence.
func (n *Node) changeProxy(ctx context.Context, addr string) error {
	if len(n.managementRelay.client.Paths) != 0 {
		return errors.New("请先在管理中继中切回直连并确认 IX 心跳，已保留当前中继")
	}
	origin := n.managementOrigin()
	old := n.client.Transport.(*http.Transport)
	candidate := old.Clone()
	if err := n.routeTransport(candidate, origin, addr, n.channel); err != nil {
		return err
	}
	client := *n.client
	client.Transport = candidate
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/healthz", nil)
	if e != nil {
		return e
	}
	response, err := client.Do(req)
	if err != nil {
		candidate.CloseIdleConnections()
		return errors.New("管理连接检查失败，已保留原代理")
	}
	response.Body.Close()
	if response.StatusCode != 200 {
		candidate.CloseIdleConnections()
		return errors.New("控制器未就绪，已保留原代理")
	}
	if e = persist.Save(n.db, "proxy", addr); e != nil {
		candidate.CloseIdleConnections()
		return errors.New("无法保存新管理代理")
	}
	old.CloseIdleConnections()
	n.client = &client
	n.proxy = addr
	return nil
}
func (n *Node) maintenanceReport(r *spec.Report) {
	r.Status.Drivers = append(r.Status.Drivers, "maint-v1", spec.LifecycleFeature)
	n.downloadReport(r)
	showVersions := slices.Contains(n.features, spec.UpdateStateFeature)
	if h, ok := n.updateService(); ok && h.Phase != "starting" {
		r.Status.Drivers = append(r.Status.Drivers, "updates-v1", "docker-updates-v1")
		if showVersions {
			r.Status.Update = &spec.UpdateState{Previous: h.Previous, Busy: h.Phase != "idle" || h.Version != n.o.Version}
		}
	}
	if n.o.Updates {
		r.Status.Drivers = append(r.Status.Drivers, "updates-v1")
		if showVersions {
			r.Status.Update = updater.Versions(n.o.Driver.DataDir)
		}
		// Report configuration only. Mirror addresses and trust settings
		// stay on the node and cannot be supplied by maintenance requests.
		if n.o.PackageDir == "" && strings.TrimSpace(os.Getenv("HOPAXIS_MIRRORS")) != "" {
			r.Status.Drivers = append(r.Status.Drivers, "update-mirrors-v1")
		}
	}
	if !slices.Contains(n.features, "maint-v1") {
		return
	}
	var receipt spec.MaintenanceReceipt
	if persist.Load(n.db, "maint.receipt", &receipt) == nil && receipt.ID != "" {
		r.Maintenance = &receipt
	}
}
func (n *Node) maintain(ctx context.Context, reply spec.Reply) error {
	var last spec.MaintenanceReceipt
	if err := persist.Load(n.db, "maint.receipt", &last); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if reply.MaintenanceAck != "" && reply.MaintenanceAck == last.ID {
		if err := persist.Save(n.db, "maint.receipt", spec.MaintenanceReceipt{}); err != nil {
			return err
		}
	}
	task := reply.Maintenance
	if task == nil || task.ID == last.ID || task.Node != n.o.ID || time.Now().After(task.Expires) || reply.Target != nil {
		n.download.close()
		return nil
	}
	result := spec.MaintenanceReceipt{ID: task.ID, Version: n.o.Version}
	switch task.Action {
	case "cleanup":
		if e := n.cleanInactive(ctx, *task, reply); e != nil {
			result.Error = e.Error()
		} else {
			result.Cleaned = true
		}
	case "proxy":
		if err := n.changeProxy(ctx, task.Proxy); err != nil {
			result.Error = err.Error()
		} else {
			result.ProxyMode = task.Proxy
			if addr, e := spec.ProxyAddress(task.Proxy); e == nil && addr != nil {
				result.ProxyMode = addr.Scheme
			}
		}
	case "upgrade", "rollback", "downgrade":
		if n.o.UpdateBridge != "" {
			n.offerImage(ctx, *task)
			if !n.dockerUpdate(task, &result) {
				return nil
			}
			break
		}
		if !n.o.Updates {
			result.Error = "本机未授权升级"
			break
		}
		if outcome, ok := updater.Outcome(n.o.Driver.DataDir, task.ID); ok {
			result.Error = outcome
		} else if (task.Action == "upgrade" || task.Action == "downgrade") && task.Version == n.o.Version {
			// A restart can race the controller's first acknowledgement.
		} else {
			ready, err := n.applyUpdate(ctx, *task, reply)
			if !ready {
				return nil
			}
			n.download.close()
			if err == nil {
				return updater.ErrRestart
			}
			result.Error = err.Error()
		}
	default:
		result.Error = "不支持该维护类型"
	}
	return persist.Save(n.db, "maint.receipt", result)
}
