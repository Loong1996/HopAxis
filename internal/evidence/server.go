package evidence

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// InitializeServer provisions one store and its sole authorized controller.
// No existing files are overwritten. The ephemeral CA private key is never
// exported or persisted. Only the client directory belongs on the panel.
func InitializeServer(dir, clientDir, host string) error {
	name := host
	isIP := net.ParseIP(host) != nil
	if isIP && strings.Contains(host, ":") {
		name = "[" + host + "]"
	}
	if !spec.ValidManagementEndpoint("https://"+name) || !isIP && strings.ContainsAny(host, ":[]") {
		return errors.New("请提供控制器实际访问的审计服务器域名或单一 IP")
	}
	if dir == "" || clientDir == "" {
		return errors.New("服务端和控制器需要各自独立的新目录")
	}
	a, e := filepath.Abs(dir)
	if e != nil {
		return e
	}
	b, e := filepath.Abs(clientDir)
	if e != nil {
		return e
	}
	if a == b || strings.HasPrefix(a, b+string(os.PathSeparator)) || strings.HasPrefix(b, a+string(os.PathSeparator)) {
		return errors.New("服务端与控制器证书目录不可相同或相互包含")
	}
	ca, e := identity.Authority("HopAxis private archive")
	if e != nil {
		return e
	}
	server, e := ca.Server("HopAxis archive", host)
	if e != nil {
		return e
	}
	csr, key, e := identity.CSR(clientName, "")
	if e != nil {
		return e
	}
	client, e := ca.Client(clientName, csr)
	if e != nil {
		return e
	}
	files := []struct{ dir, name, value string }{
		{a, "ca.pem", ca.Cert}, {a, "server.pem", server.Cert}, {a, "server.key", server.Key}, {a, "archive.key", rand.Text() + rand.Text()},
		{b, "ca.pem", ca.Cert}, {b, "client.pem", client}, {b, "client.key", key},
	}
	var created []string
	success := false
	defer func() {
		if !success {
			for i := len(created) - 1; i >= 0; i-- {
				_ = os.Remove(created[i])
			}
		}
	}()
	for _, root := range []string{a, b} {
		if e = os.Mkdir(root, 0700); e != nil {
			return e
		}
		created = append(created, root)
	}
	for _, f := range files {
		path := filepath.Join(f.dir, f.name)
		file, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		created = append(created, path)
		_, writeErr := file.WriteString(f.value)
		if e = errors.Join(writeErr, file.Close()); e != nil {
			return e
		}
	}
	success = true
	return nil
}

func serverConfig(dir string) (*tls.Config, error) {
	cert, ca, e := credentials(dir, "server")
	if e != nil {
		return nil, e
	}
	return &tls.Config{Certificates: []tls.Certificate{cert}, ClientCAs: ca, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13}, nil
}

// Serve owns l and drains requests before it releases the archive's writer
// lock. The command exposes no administrative UI or unauthenticated endpoint.
func Serve(ctx context.Context, l net.Listener, dir string) error {
	defer l.Close()
	cfg, e := serverConfig(dir)
	if e != nil {
		return e
	}
	keyFile := filepath.Join(dir, "archive.key")
	if e = checkKey(keyFile); e != nil {
		return e
	}
	key, e := os.ReadFile(keyFile)
	if e != nil {
		return e
	}
	if len(key) < 32 {
		return errors.New("审计存储密钥无效")
	}
	a, e := Open(dir, string(key))
	if e != nil {
		return e
	}
	defer a.Close()
	// Bound aggregate deserialization buffers even when a controller has
	// several high-volume uploads and exports in flight simultaneously.
	slots := make(chan struct{}, 8)
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
			a.serveRPC(w, r)
		case <-r.Context().Done():
		}
	})
	srv := &http.Server{
		TLSConfig: cfg, Handler: serve, ReadHeaderTimeout: 6 * time.Second,
		ReadTimeout: 20 * time.Second, WriteTimeout: 25 * time.Second, IdleTimeout: 75 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	drained := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() {
		quit, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		drained <- srv.Shutdown(quit)
	})
	e = srv.ServeTLS(l, "", "")
	if !stop() {
		if err := <-drained; err != nil {
			_ = srv.Close()
			return err
		}
	}
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}
