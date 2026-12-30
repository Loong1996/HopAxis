// Command agent is an isolated Linux fixture for scripts/bench_management/run.py.
// Its only network targets are the disposable controller and echo service on lo.
// It deliberately does not import any production HopAxis implementation.
package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type object = map[string]any

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func number(v string) int { n, e := strconv.Atoi(v); check(e); return n }
func emit(v any)          { check(json.NewEncoder(os.Stdout).Encode(v)) }
func file(path string) string {
	b, e := os.ReadFile(path)
	check(e)
	return strings.TrimSpace(string(b))
}
func deadline(start time.Time) {
	if time.Since(start) > 120*time.Second {
		log.Fatal("fixture deadline")
	}
	time.Sleep(200 * time.Millisecond)
}

func admin() func(string, any) object {
	start := time.Now()
	for {
		if _, e := os.Stat("/state/admin-password"); e == nil {
			if c, e := net.DialTimeout("tcp", "127.0.0.1:9443", time.Second); e == nil {
				c.Close()
				break
			}
		}
		deadline(start)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(file("/state/controller-ca.pem"))) {
		log.Fatal("fixture CA")
	}
	jar, e := cookiejar.New(nil)
	check(e)
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}, Jar: jar, Timeout: 15 * time.Second}
	call := func(path string, payload any) object {
		var body io.Reader
		method := "GET"
		if payload != nil {
			data, e := json.Marshal(payload)
			check(e)
			body = bytes.NewReader(data)
			method = "POST"
		}
		req, e := http.NewRequest(method, "https://127.0.0.1:9443/api/v2/"+path, body)
		check(e)
		req.Header.Set("Content-Type", "application/json")
		resp, e := c.Do(req)
		check(e)
		defer resp.Body.Close()
		var result object
		check(json.NewDecoder(resp.Body).Decode(&result))
		if resp.StatusCode != 200 {
			log.Fatalf("fixture API %s %d: %s", path, resp.StatusCode, result["error"])
		}
		return result
	}
	call("login", object{"password": file("/state/admin-password")})
	return call
}

func catalog(count int) object {
	c := object{"nodes": []object{{"id": "edge", "address": "127.0.0.1", "bind": "127.0.0.1", "pool": "22000-22999"}}}
	if count > 0 {
		c["templates"] = []object{{"id": "forward", "protocol": "tcp", "driver": "native", "paths": []object{{"entry": "edge"}}, "meter": true, "allow": []string{"127.0.0.1"}}}
		var services []object
		for i := 0; i < count; i++ {
			services = append(services, object{"id": fmt.Sprintf("s%04d", i), "template_id": "forward", "port": 22000 + i, "target": "127.0.0.1:23000"})
		}
		c["services"] = services
	}
	return c
}

func configure(count int) {
	call := admin()
	defer call("logout", object{})
	start := time.Now()
	var st object
	for {
		st = call("state", nil)
		if count < 0 || st["nodes"].([]any)[0].(object)["online"] == true {
			break
		}
		deadline(start)
	}
	if count != 0 {
		plan := call("plans", object{"catalog": catalog(count), "revision": st["revision"]})
		job := call("plans/"+plan["id"].(string)+"/apply", object{})["job"].(object)
		for job["status"] != "succeeded" {
			if job["status"] == "failed" {
				log.Fatal("fixture assignment failed")
			}
			deadline(start)
			job = call("jobs/"+job["id"].(string), nil)
		}
	}
	if count < 0 {
		data := call("nodes/edge/enroll", object{})
		// Piped directly into a private tmpfs inside the disposable node.
		fmt.Println(data["fingerprint"])
		fmt.Println(data["token"])
	}
}

func echo() {
	port := 23000
	if len(os.Args) == 3 {
		port = number(os.Args[2])
	}
	if port != 23000 && port != 23001 {
		log.Fatal("fixture target")
	}
	l, e := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	check(e)
	for {
		c, e := l.Accept()
		check(e)
		go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
	}
}
func load(count int, reconnect bool) {
	var ok, bad atomic.Uint64
	var ready, running sync.WaitGroup
	stop := make(chan struct{})
	byPort := make([]uint64, count)
	running.Add(count)
	ready.Add(count)
	for i := 0; i < count; i++ {
		go func() {
			defer running.Done()
			msg := bytes.Repeat([]byte{byte(i + 1)}, 512)
			buf := make([]byte, len(msg))
			address := fmt.Sprintf("127.0.0.1:%d", 22000+i)
			c, e := net.DialTimeout("tcp", address, time.Second)
			check(e)
			defer c.Close()
			ticker := time.NewTicker(time.Second)
			for first := true; ; first = false {
				if reconnect && !first {
					c.Close()
					c, e = net.DialTimeout("tcp", address, time.Second)
					check(e)
				}
				check(c.SetDeadline(time.Now().Add(3 * time.Second)))
				_, e = c.Write(msg)
				if e == nil {
					_, e = io.ReadFull(c, buf)
				}
				if e != nil || !bytes.Equal(msg, buf) {
					bad.Add(1)
					return
				}
				ok.Add(1)
				if reconnect {
					byPort[i] += uint64(len(msg))
				}
				if first {
					ready.Done()
				}
				select {
				case <-ticker.C:
				case <-stop:
					c.Close()
					return
				}
			}
		}()
	}
	ready.Wait()
	for {
		if reconnect {
			if _, e := os.Stat("/tmp/churn.stop"); e == nil {
				close(stop)
				running.Wait()
				data, _ := json.Marshal(object{"failed": bad.Load(), "bytes": byPort})
				check(os.WriteFile("/tmp/churn.final.new", data, 0600))
				check(os.Rename("/tmp/churn.final.new", "/tmp/churn.final"))
				return
			}
		}
		data, _ := json.Marshal(object{"roundtrips": ok.Load(), "failed": bad.Load(), "per_direction_bytes": ok.Load() * 512})
		check(os.WriteFile("/tmp/stats.new", data, 0600))
		check(os.Rename("/tmp/stats.new", "/tmp/stats"))
		time.Sleep(time.Second)
	}
}

func nic(field string) int { return number(file("/sys/class/net/eth0/statistics/" + field)) }
func sample() object {
	r := object{"unix_ms": time.Now().UnixMilli(), "rx": nic("rx_bytes"), "tx": nic("tx_bytes"), "rx_packets": nic("rx_packets"), "tx_packets": nic("tx_packets")}
	r["lo_rx"] = number(file("/sys/class/net/lo/statistics/rx_bytes"))
	r["lo_tx"] = number(file("/sys/class/net/lo/statistics/tx_bytes"))
	st := strings.Fields(file("/proc/1/stat"))
	r["cpu_centisec"] = number(st[13]) + number(st[14])
	r["rss_kib"] = number(st[23]) * os.Getpagesize() / 1024
	for _, line := range strings.Split(file("/proc/1/io"), "\n") {
		parts := strings.Fields(line)
		if len(parts) == 2 && (parts[0] == "write_bytes:" || parts[0] == "wchar:" || parts[0] == "syscw:") {
			r[strings.TrimSuffix(parts[0], ":")] = number(parts[1])
		}
	}
	tcp := 0
	for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, e := os.ReadFile(path)
		if e != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) > 4 && fields[3] == "01" && (strings.HasSuffix(fields[1], ":24E3") || strings.HasSuffix(fields[2], ":24E3")) {
				tcp++
			}
		}
	}
	r["management_tcp"] = tcp
	fds, _ := os.ReadDir("/proc/1/fd")
	r["fds"] = len(fds)
	var db int64
	files, _ := os.ReadDir("/state")
	for _, entry := range files {
		if strings.Contains(entry.Name(), ".db") || strings.Contains(entry.Name(), ".sqlite") {
			if stat, e := os.Stat(filepath.Join("/state", entry.Name())); e == nil {
				db += stat.Size()
			}
		}
	}
	// The real in-process capacity runner uses one private database per
	// Node. Do not mistake a missing /state directory for zero database use.
	if _, e := os.Stat("/tmp/node-n0/node.db"); e == nil {
		var nodes int
		for i := 0; i < 1000; i++ {
			base := fmt.Sprintf("/tmp/node-n%d/node.db", i)
			info, e := os.Stat(base)
			if e != nil {
				break
			}
			nodes++
			db += info.Size()
			for _, suffix := range []string{"-wal", "-shm"} {
				if extra, e := os.Stat(base + suffix); e == nil {
					db += extra.Size()
				}
			}
		}
		r["node_databases"] = nodes
	}
	r["db_with_wal"] = db
	if data, e := os.ReadFile("/tmp/stats"); e == nil {
		r["echo"] = json.RawMessage(data)
	}
	return r
}
func watch(seconds int) {
	start := time.Now()
	previous := nic("tx_bytes")
	last := time.Time{}
	var bursts []float64
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for next := start; ; {
		now := time.Now()
		if now.Sub(last) > 300*time.Millisecond && nic("tx_bytes")-previous > 140 {
			bursts = append(bursts, now.Sub(start).Seconds())
			last = now
		}
		previous = nic("tx_bytes")
		elapsed := now.Sub(start).Seconds()
		if !now.Before(next) || elapsed >= float64(seconds) {
			values := sample()
			values["elapsed"] = elapsed
			values["tx_burst_s"] = bursts
			emit(values)
			bursts = nil
			next = next.Add(5 * time.Second)
			if elapsed >= float64(seconds) {
				return
			}
		}
		<-tick.C
	}
}

// bridge exposes no container ports. An external test browser may attach
// via docker exec's stdin/stdout to this controller's own HTTPS listener.
func bridge() {
	c, err := net.DialTimeout("tcp", "127.0.0.1:9443", 2*time.Second)
	check(err)
	defer c.Close()
	go func() {
		_, _ = io.Copy(c, os.Stdin)
		_ = c.(*net.TCPConn).CloseWrite()
	}()
	_, _ = io.Copy(os.Stdout, c)
}

func verifyEcho(port int) {
	if port < 22000 || port > 22999 {
		log.Fatal("test port")
	}
	c, e := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	check(e)
	defer c.Close()
	check(c.SetDeadline(time.Now().Add(3 * time.Second)))
	b := bytes.Repeat([]byte("hopaxis "), 64)
	_, e = c.Write(b)
	check(e)
	echo := make([]byte, len(b))
	_, e = io.ReadFull(c, echo)
	check(e)
	if !bytes.Equal(echo, b) {
		log.Fatal("echo mismatch")
	}
	emit(object{"bytes": len(echo)})
}

func main() {
	switch os.Args[1] {
	case "bridge":
		bridge()
	case "traffic", "poll":
		api := admin()
		if os.Args[1] == "poll" {
			cfg := api("management-traffic", nil)["config"].(object)
			api("management-traffic", object{"revision": cfg["revision"], "action": "default", "policy": object{"mode": "adaptive", "poll_only": true}})
		}
		emit(api("management-traffic?node=edge", nil))
		api("logout", object{})
	case "configure":
		configure(number(os.Args[2]))
	case "sample":
		emit(sample())
	case "watch":
		watch(number(os.Args[2]))
	case "verify":
		verifyEcho(number(os.Args[2]))
	case "echo":
		echo()
	case "load", "churn":
		load(number(os.Args[2]), os.Args[1] == "churn")
	default:
		log.Fatal("fixture mode")
	}
}
