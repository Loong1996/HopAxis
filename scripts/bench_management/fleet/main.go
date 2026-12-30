// A capacity fixture restricted to the isolated management benchmark.
// Each real Node has a separate database, private key and enrollment.
// The simulated clients exercise only mTLS, SSE and pulse reconciliation.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var latency [10001]atomic.Uint64
var requests, retries, errorsHTTP, timedOut, connections, stopped atomic.Uint64
var origin, pin string

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func main() {
	if len(os.Args) != 4 || !regexp.MustCompile(`^https://hx-m-[a-f0-9]{12}-cp:9443$`).MatchString(os.Args[1]) || os.Args[3] != "real" && os.Args[3] != "simulated" {
		log.Fatal("invalid local fixture arguments")
	}
	origin, pin = os.Args[1], os.Args[2]
	var tokens []string
	check(json.NewDecoder(io.LimitReader(os.Stdin, 1<<20)).Decode(&tokens))
	if len(tokens) < 1 || len(tokens) > 1000 {
		log.Fatal("invalid fleet size")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	var wg sync.WaitGroup
	for i, token := range tokens {
		id := "n" + strconv.Itoa(i)
		dir := "/tmp/node-" + id
		check(os.MkdirAll(dir, 0700))
		check(os.WriteFile(dir+"/join", []byte(token), 0600))
		wg.Go(func() {
			if os.Args[3] == "real" {
				if e := node.Run(ctx, node.Options{ID: id, Controller: origin, Fingerprint: pin, TokenFile: dir + "/join", Version: "dev", LocalStatus: true, Driver: driver.Options{DataDir: dir}}); e != nil {
					stopped.Add(1)
				}
			} else {
				simulate(ctx, id, token)
			}
		})
	}
	for ctx.Err() == nil {
		writeStats()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	wg.Wait()
	writeStats()
}
func writeStats() {
	total := uint64(0)
	for i := range latency {
		total += latency[i].Load()
	}
	p95 := 0
	sum := uint64(0)
	for i := range latency {
		sum += latency[i].Load()
		if sum*100 >= 95*total {
			p95 = i
			break
		}
	}
	report := map[string]any{"requests": requests.Load(), "errors_http": errorsHTTP.Load(), "timeouts": timedOut.Load(), "retry": retries.Load(), "stopped": stopped.Load(), "streams_opened": connections.Load(), "completed": total, "p95_ms": p95}
	b, _ := json.Marshal(report)
	check(os.WriteFile("/tmp/report.tmp", b, 0600))
	check(os.Rename("/tmp/report.tmp", "/tmp/report"))
}
func post(ctx context.Context, client *http.Client, path string, v, dst any) error {
	body, e := json.Marshal(v)
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", origin+"/api/v2/node/"+path, bytes.NewReader(body))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(spec.HoldHeader, "1")
	requests.Add(1)
	start := time.Now()
	resp, e := client.Do(req)
	if e != nil {
		if errors.Is(e, context.DeadlineExceeded) {
			timedOut.Add(1)
		}
		return e
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
		e = json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(dst)
	case 204:
	default:
		errorsHTTP.Add(1)
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	if e == nil && path == "pulse" {
		latency[min(time.Since(start).Milliseconds(), 10000)].Add(1)
	}
	return e
}
func client(cert *tls.Certificate) *http.Client {
	cfg, e := identity.Pin(pin)
	check(e)
	if cert != nil {
		cfg.Certificates = []tls.Certificate{*cert}
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: cfg, ForceAttemptHTTP2: true, MaxConnsPerHost: 2, IdleConnTimeout: 60 * time.Second}, Timeout: 10 * time.Second}
}
func simulate(ctx context.Context, id, token string) {
	csr, k, e := identity.CSR(id, "")
	check(e)
	var reg struct {
		Cert string `json:"cert"`
	}
	first := client(nil)
	for ctx.Err() == nil {
		if e := post(ctx, first, "enroll", spec.Enrollment{ID: id, Token: token, CSR: csr}, &reg); e == nil {
			break
		}
		retries.Add(1)
		time.Sleep(time.Second)
	}
	first.CloseIdleConnections()
	if ctx.Err() != nil {
		return
	}
	cert, e := (identity.Pair{Key: k, Cert: reg.Cert}).TLS()
	check(e)
	cl := client(&cert)
	defer cl.CloseIdleConnections()
	status := spec.NodeStatus{ID: id, Drivers: []string{"native", spec.CommunicationFeature}, Version: "simulated"}
	boot := identity.Random()
	for ctx.Err() == nil {
		if connect(ctx, cl, status, boot) == nil || ctx.Err() != nil {
			return
		}
		retries.Add(1)
		time.Sleep(time.Second + time.Duration(rand.IntN(500))*time.Millisecond)
	}
}
func connect(parent context.Context, c *http.Client, status spec.NodeStatus, boot string) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var negotiated spec.Reply
	if e := post(ctx, c, "exchange", spec.Report{Status: status}, &negotiated); e != nil {
		return e
	}
	if negotiated.Communication == nil {
		return errors.New("missing policy")
	}
	req, e := http.NewRequestWithContext(ctx, "GET", origin+"/api/v2/node/events", nil)
	if e != nil {
		return e
	}
	req.Header.Set("Accept", "text/event-stream")
	stream := *c
	stream.Timeout = 0
	guard := time.AfterFunc(10*time.Second, cancel)
	resp, e := stream.Do(req)
	guard.Stop()
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return errors.New("stream rejected")
	}
	connections.Add(1)
	wake := make(chan struct{}, 1)
	go func() {
		defer cancel()
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if len(line) > 6 && line[:6] == "data: " && line != "data: ready" {
				select {
				case wake <- struct{}{}:
				default:
				}
			}
		}
	}()
	p := spec.Pulse{Boot: boot, Base: &spec.PulseBase{Status: status}}
	timer := time.NewTicker(10 * time.Second)
	defer timer.Stop()
	for {
		var out spec.PulseReply
		if e = post(ctx, c, "pulse", p, &out); e != nil {
			return e
		}
		p.Base = nil
		if out.Changed != nil {
			p.Known = out.Changed.Digest()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		case <-wake:
		}
	}
}
