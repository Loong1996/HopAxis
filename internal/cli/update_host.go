package cli

import (
	"context"
	"errors"
	"flag"
	"net"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/control"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
)

func dockerUpdateHost(ctx context.Context, fs *flag.FlagSet, args []string, version string) error {
	var cfg updatecenter.DockerConfig
	cfg.Supervisor = version
	fs.BoolVar(&cfg.CheckSetup, "check-setup", false, "首次接入前，只核对运行服务与合并后的 Compose 配置，不修改服务或创建日志")
	fs.StringVar(&cfg.Project, "project", "", "允许更新的本机 Compose 项目")
	fs.StringVar(&cfg.Service, "service", "", "允许重建的单一服务")
	fs.StringVar(&cfg.Role, "role", "", "服务角色 controller 或 node，默认同服务名")
	fs.StringVar(&cfg.Bridge, "bridge", "", "服务专用通信目录，对应容器 /run/hopaxis-update")
	fs.StringVar(&cfg.StateDir, "state", "", "仅供宿主机更新程序访问的 0700 目录")
	fs.StringVar(&cfg.Packages, "package-dir", env("PACKAGE_DIR", ""), "仅从本机可信目录加载经过校验的离线镜像")
	fs.Func("file", "可信 Compose 配置的绝对路径，可重复指定", func(p string) error {
		cfg.Files = append(cfg.Files, p)
		return nil
	})
	if err := parse(fs, args); err != nil {
		return err
	}
	if cfg.Role == "" {
		cfg.Role = cfg.Service
	}
	if cfg.Role != "controller" && cfg.Role != "node" {
		return errors.New("只允许 controller 或 node 服务")
	}
	// A fresh installer starts the supervisor just before installing the
	// standalone command. Revalidate both receipts at the actual upgrade.
	if site := newSupervisorSite("", cfg.Role, ""); cfg.Role == updatecenter.Controller && cfg.Project == site.project && supervisorSameFile(site.program, "/proc/self/exe") {
		cfg.SyncHost = syncHostCommand
	}
	return updatecenter.RunDocker(ctx, cfg)
}

// Check the actual TLS endpoint and database after a switch. Signing in to
// the dashboard is not required. This probe never traverses an HTTP proxy.
func watchController(ctx context.Context, s *control.Server, addr net.Addr) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.WatchUpdates(ctx, func() bool {
			bound, ok := addr.(*net.TCPAddr)
			if !ok {
				return false
			}
			target := *bound
			if target.IP.IsUnspecified() {
				if target.IP.To4() != nil {
					target.IP = net.IPv4(127, 0, 0, 1)
				} else {
					target.IP = net.IPv6loopback
				}
			}
			tls, err := identity.Pin(s.Fingerprint())
			if err != nil {
				return false
			}
			request, err := http.NewRequestWithContext(ctx, "GET", "https://"+target.String()+"/healthz", nil)
			if err != nil {
				return false
			}
			tr := &http.Transport{TLSClientConfig: tls, DisableKeepAlives: true}
			client := &http.Client{Timeout: 3 * time.Second, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			response, err := client.Do(request)
			if err != nil {
				return false
			}
			response.Body.Close()
			return response.StatusCode == http.StatusOK
		})
	}()
	return func() { cancel(); <-done }
}
