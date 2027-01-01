package cli

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/control"
)

// Re-open every controller subsystem, including in-memory security state, after
// a committed primary change. Never leave the old HTTP handler on the new DB.
func serveDatabaseController(ctx context.Context, o control.Options, addr string) error {
	h, err := newObserver(o)
	if err != nil {
		return err
	}
	defer h.close()
	host, err := control.NewPanelHost(o, addr)
	if err != nil {
		return err
	}
	defer host.Close()
	o.Password = ""
	for ctx.Err() == nil {
		ctl, listener, panel, err := host.Open()
		if err != nil {
			if h.retry(ctx, err) {
				continue
			}
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		again, serveErr := runDatabaseController(ctx, o, ctl, listener, panel, h)
		closeErr := ctl.Close()
		if errors.Is(serveErr, errWriterLost) && h.retry(ctx, serveErr) {
			continue
		}
		if err = errors.Join(serveErr, closeErr); err != nil || !again {
			return err
		}
	}
	return nil
}

func runDatabaseController(ctx context.Context, o control.Options, ctl *control.Server, listener net.Listener, panel *control.PanelSession, h *haObserver) (bool, error) {
	stopListeners, e := ctl.StartNodeListeners(listener.Addr().(*net.TCPAddr).Port)
	if e != nil {
		listener.Close()
		return false, e
	}
	defer stopListeners()
	restart := ctl.DatabaseRestart()
	defer panel.WatchExpiry()()
	srv := &http.Server{Handler: panel.Handler(), TLSConfig: panel.TLSConfig(), ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 45 * time.Second, IdleTimeout: 75 * time.Second, WriteTimeout: 2 * time.Minute, MaxHeaderBytes: 32768}
	srv.RegisterOnShutdown(ctl.CloseManagementEvents)
	closed := make(chan error, 1)
	go func() { closed <- srv.ServeTLS(listener, "", "") }()
	if o.UpdateBridge != "" {
		defer watchController(ctx, ctl, listener.Addr())()
	}
	log.Printf("HopAxis %s Controller https://%s  公钥指纹 %s", o.Version, listener.Addr(), ctl.Fingerprint())
	log.Printf("管理员登录 https://%s/admin", listener.Addr())
	var tick <-chan time.Time
	if h != nil {
		h.record("active")
		timer := time.NewTicker(haPeriod)
		defer timer.Stop()
		tick = timer.C
	}
	again := false
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-restart:
			again = true
			break loop
		case <-tick:
			if checkHAWriter(ctx, ctl) {
				h.record("active")
				continue
			}
			if ctx.Err() != nil {
				break loop
			}
			h.record("fenced")
			ctl.CloseManagementEvents()
			_ = srv.Close()
			return false, errWriterLost
		case err := <-closed:
			return false, err
		}
	}
	stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return again, srv.Shutdown(stop)
}
