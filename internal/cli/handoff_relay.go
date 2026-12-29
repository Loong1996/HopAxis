package cli

import (
	"context"
	"errors"
	"fmt"
	"github.com/Loong1996/HopAxis/v2/internal/control"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// The target is an immutable numeric socket selected at local startup. There
// is no CONNECT service, DNS re-resolution, TLS termination or HTTP routing.
func relayHandoff(ctx context.Context, dir, listen, target string) error {
	src, e := netip.ParseAddrPort(listen)
	dst, dErr := netip.ParseAddrPort(target)
	if e != nil || dErr != nil || !src.IsValid() || !dst.IsValid() || src.Port() == 0 || dst.Port() == 0 || dst.Addr().IsMulticast() || dst.Addr().IsUnspecified() || src == dst {
		return errors.New("交接仅支持两个不同的固定 IP:端口")
	}
	rec, e := control.RetiredSource(dir)
	if e != nil {
		return fmt.Errorf("请指定已完成交接的原目录: %w", e)
	}
	client, e := handoffClient(rec.Fingerprint)
	if e != nil {
		return e
	}
	client.Timeout = 10 * time.Second
	defer client.CloseIdleConnections()
	req, e := http.NewRequestWithContext(ctx, "GET", "https://"+dst.String()+"/healthz", nil)
	if e != nil {
		return e
	}
	resp, e := client.Do(req)
	if e != nil {
		return fmt.Errorf("无法确认接管端指纹和就绪状态: %w", e)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return errors.New("接管控制器尚未就绪")
	}
	listener, e := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(src))
	if e != nil {
		return e
	}
	defer listener.Close()
	stop := context.AfterFunc(ctx, func() { listener.Close() })
	defer stop()
	fmt.Printf("已核对接管端，原地址 %s 仅转交 TLS 至 %s。\n", src, dst)
	var workers sync.WaitGroup
	slots := make(chan struct{}, 512)
	for {
		incoming, e := listener.AcceptTCP()
		if e != nil {
			if ctx.Err() != nil {
				workers.Wait()
				return nil
			}
			return e
		}
		select {
		case slots <- struct{}{}:
			workers.Go(func() { defer func() { <-slots }(); bridge(ctx, incoming, dst) })
		default:
			incoming.Close()
		}
	}
}
func bridge(ctx context.Context, src *net.TCPConn, dst netip.AddrPort) {
	defer src.Close()
	stop := context.AfterFunc(ctx, func() { src.Close() })
	defer stop()
	var head [5]byte
	_ = src.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, e := io.ReadFull(src, head[:]); e != nil || head[0] != 22 || head[1] != 3 || head[2] > 3 {
		return
	}
	upstream, e := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", dst.String())
	if e != nil {
		return
	}
	defer upstream.Close()
	cancel := context.AfterFunc(ctx, func() { upstream.Close() })
	defer cancel()
	// Bound idle and half-open sessions. Clients reconnect through ordinary TLS.
	deadline := time.Now().Add(15 * time.Minute)
	_ = src.SetDeadline(deadline)
	_ = upstream.SetDeadline(deadline)
	if _, e = upstream.Write(head[:]); e != nil {
		return
	}
	done := make(chan struct{})
	go func() { _, _ = io.Copy(upstream, src); upstream.(*net.TCPConn).CloseWrite(); close(done) }()
	_, _ = io.Copy(src, upstream)
	_ = src.Close()
	_ = upstream.Close()
	<-done
}
