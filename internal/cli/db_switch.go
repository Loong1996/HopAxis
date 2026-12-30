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
	for {
		ctl, err := control.Open(o)
		if err != nil {
			return err
		}
		o.Password = ""
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			ctl.Close()
			return err
		}
		addr = listener.Addr().String()
		again, err := runDatabaseController(ctx, o, ctl, listener)
		err = errors.Join(err, ctl.Close())
		if err != nil || !again || ctx.Err() != nil {
			return err
		}
	}
}

func runDatabaseController(ctx context.Context, o control.Options, ctl *control.Server, listener net.Listener) (bool, error) {
	restart := ctl.DatabaseRestart()
	srv := &http.Server{Handler: ctl.Handler(), TLSConfig: ctl.TLSConfig(), ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 45 * time.Second, IdleTimeout: 75 * time.Second, WriteTimeout: 2 * time.Minute, MaxHeaderBytes: 32768}
	srv.RegisterOnShutdown(ctl.CloseManagementEvents)
	closed := make(chan error, 1)
	go func() { closed <- srv.ServeTLS(listener, "", "") }()
	if o.UpdateBridge != "" {
		defer watchController(ctx, ctl, listener.Addr())()
	}
	log.Printf("HopAxis %s Controller https://%s  公钥指纹 %s", o.Version, listener.Addr(), ctl.Fingerprint())
	again := false
	select {
	case <-ctx.Done():
	case <-restart:
		again = true
	case err := <-closed:
		return false, err
	}
	stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return again, srv.Shutdown(stop)
}
