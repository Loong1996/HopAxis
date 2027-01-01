//go:build linux

// Disposable, networkless integration benchmark. No arbitrary targets,
// control credentials or existing database paths can be supplied.
package main

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/evidence"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const (
	panel  = "127.0.0.1:19800"
	base   = "https://" + panel
	entry  = "127.0.0.2:22000"
	target = "127.0.0.1:23000"
)

var ids = []string{"front", "ix-a", "ix-b"}

type M = map[string]any

func check(e error) {
	if e != nil {
		panic(e)
	}
}
func require(ok bool, msg string, args ...any) {
	if !ok {
		panic(fmt.Sprintf(msg, args...))
	}
}
func wait(d time.Duration, name string, test func() bool) {
	for until := time.Now().Add(d); time.Now().Before(until); {
		if test() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	panic("timeout: " + name)
}
func emit(x any) { b, e := json.Marshal(x); check(e); fmt.Println(string(b)) }
func start(dir, role string, more ...string) *exec.Cmd {
	env := []string{"HOME=" + dir, "GOMAXPROCS=2", "HOPAXIS_PROFILE=full", "HOPAXIS_UNATTENDED_SETUP=1", "PATH=/bin:/usr/bin"}
	cmd := exec.Command("/bench/hopaxis", more...)
	cmd.Env = env
	log, e := os.Create(filepath.Join(dir, role+".log"))
	check(e)
	cmd.Stderr = log
	cmd.Stdout = log
	check(cmd.Start())
	log.Close()
	return cmd
}
func stop(cmd *exec.Cmd) {
	if cmd == nil || cmd.ProcessState != nil {
		return
	}
	_ = cmd.Process.Signal(syscall.SIGCONT)
	check(cmd.Process.Signal(syscall.SIGTERM))
	timer := time.AfterFunc(8*time.Second, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	check(cmd.Wait())
}
func echo() {
	l, e := net.Listen("tcp4", target)
	check(e)
	u, e := net.ListenPacket("udp4", target)
	check(e)
	go func() {
		buf := make([]byte, 65536)
		for {
			n, a, e := u.ReadFrom(buf)
			check(e)
			_, e = u.WriteTo(buf[:n], a)
			check(e)
		}
	}()
	for {
		c, e := l.Accept()
		check(e)
		go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
	}
}

type lab struct {
	dir, mode string
	ctl       *exec.Cmd
	nodes     map[string]*exec.Cmd
	http      *http.Client
	sites     []string
	db        *sql.DB
	queues    map[string]*sql.DB
	cfg       spec.Catalog
	phases    []*sample
}

func (l *lab) call(path string, in, out any) {
	var r io.Reader
	method := "GET"
	if in != nil {
		b, e := json.Marshal(in)
		check(e)
		r = bytes.NewReader(b)
		method = "POST"
	}
	req, e := http.NewRequest(method, base+"/api/v2/"+path, r)
	check(e)
	req.Header.Set("Content-Type", "application/json")
	res, e := l.http.Do(req)
	check(e)
	defer res.Body.Close()
	raw, e := io.ReadAll(res.Body)
	check(e)
	if res.StatusCode != 200 {
		var v struct{ Error string }
		_ = json.Unmarshal(raw, &v)
		panic(fmt.Sprintf("%s: %d %s", path, res.StatusCode, v.Error))
	}
	if out != nil {
		check(json.Unmarshal(raw, out))
	}
}
func (l *lab) state() (s spec.State) { l.call("state", nil, &s); return }
func (l *lab) apply() {
	var p struct{ ID string }
	l.call("plans", M{"revision": l.state().Revision, "catalog": l.cfg}, &p)
	var v struct{ Job spec.Job }
	l.call("plans/"+p.ID+"/apply", M{}, &v)
	wait(25*time.Second, "apply", func() bool { return l.state().Revision == v.Job.Revision })
}
func readDB(path string) *sql.DB {
	db, e := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(3000)&_pragma=query_only(1)")
	check(e)
	db.SetMaxOpenConns(1)
	check(db.Ping())
	return db
}
func (l *lab) setup() {
	secret := rand.Text()
	check(os.WriteFile(l.dir+"/passwd", []byte(secret), 0600))
	tcp, wire := os.Getenv("PROFILE") == "wire-tcp", strings.HasPrefix(os.Getenv("PROFILE"), "wire-")
	controller := []string{"controller", "--listen", panel, "--password-file", l.dir + "/passwd", "--data", l.dir + "/ctl"}
	if tcp {
		controller = append(controller, "--node-tcp-listen", "127.0.0.1:19811")
	}
	l.ctl = start(l.dir, "controller", controller...)
	wait(12*time.Second, "boot", func() bool {
		c, e := net.DialTimeout("tcp4", panel, time.Second)
		if e != nil {
			return false
		}
		c.Close()
		return true
	})
	jar, _ := cookiejar.New(nil)
	root, e := os.ReadFile(l.dir + "/ctl/controller-ca.pem")
	check(e)
	ca := x509.NewCertPool()
	require(ca.AppendCertsFromPEM(root), "invalid CA")
	l.http = &http.Client{Timeout: 20 * time.Second, Jar: jar, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: ca, MinVersion: tls.VersionTLS13}}}
	l.call("login", M{"password": secret}, nil)
	for i, id := range ids {
		ip := fmt.Sprintf("127.0.0.%d", 2+i)
		l.cfg.Nodes = append(l.cfg.Nodes, spec.Node{ID: id, Name: id, Address: ip, Bind: ip, EgressIP: "127.0.0.1", Pool: fmt.Sprint(22000 + i)})
	}
	l.apply()
	if l.mode != "off" {
		l.call("security/records", M{"action": "install", "reason": "audit benchmark", "confirm": true, "password": secret}, nil)
		l.call("security/records", M{
			"action": "policy", "password": secret, "confirm": true, "reason": "isolated benchmark",
			"policy": M{"enabled": true, "months": 6, "version": 0, "nodes": l.sites},
		}, nil)
	}
	for _, id := range ids {
		var auth struct{ Token, Fingerprint string }
		l.call("nodes/"+id+"/enroll", M{}, &auth)
		token := l.dir + "/" + id + ".token"
		check(os.WriteFile(token, []byte(auth.Token), 0600))
		address := panel
		if wire {
			address = observe(id, tcp)
		}
		args := []string{"node", "--id", id, "--data", l.dir + "/" + id, "--fingerprint", auth.Fingerprint, "--token-file", token}
		if tcp {
			args = append(args, "--controller", base, "--management-address", "tcp://"+address)
		} else {
			args = append(args, "--controller", "https://"+address)
		}
		l.nodes[id] = start(l.dir, id, args...)

	}
	wait(25*time.Second, "enrollment", func() bool {
		st := l.state()
		if len(st.Nodes) != 3 || slices.ContainsFunc(st.Nodes, func(n spec.NodeStatus) bool { return !n.Online }) {
			return false
		}
		var v struct{ Sources map[string]any }
		l.call("security/records", nil, &v)
		return len(v.Sources) == len(l.sites)
	})
	l.cfg.Templates = []spec.Template{{
		ID: "bench-template", Name: "Native", Driver: "native", Protocol: "both", Meter: true,
		Allow: []string{"127.0.0.1"}, Paths: []spec.Path{{Entry: "front"}},
		Policy: &spec.ExitPolicy{Strategy: "failover", Exits: []string{"ix-a", "ix-b"}},
	}}
	l.cfg.Services = []spec.Service{{ID: "bench-service-0001", Name: "Native IX audit benchmark", TemplateID: "bench-template", Target: target}}
	l.apply()
	r := l.state().Plan.Routes[0]
	require(r.Endpoint == entry && r.Exits[0].NodeID == "ix-a", "unexpected route")
	if l.mode != "off" {
		l.db = readDB(l.dir + "/ctl/security/audit.db")
		for _, id := range l.sites {
			l.queues[id] = readDB(l.dir + "/" + id + "/audit-outbox.db")
		}
	}
}
func (l *lab) close() {
	for _, q := range l.queues {
		q.Close()
	}
	if l.db != nil {
		l.db.Close()
	}
	if l.http != nil {
		l.http.CloseIdleConnections()
	}
	for _, n := range l.nodes {
		stop(n)
	}
	stop(l.ctl)
}

// All lookups are of synthetic data in this process's own temporary lab.
// Verify IDs, both phases and byte counters after all timed work.
func (l *lab) verify() M {
	if l.mode == "off" {
		_, e := os.Stat(l.dir + "/ctl/security/audit.db")
		require(os.IsNotExist(e), "unexpected audit archive")
		return nil
	}
	db := readDB(l.dir + "/ctl/controller.db")
	var auth struct{ Root identity.Pair }
	check(persist.Load(db, "auth", &auth))
	db.Close()
	a, e := evidence.Open(l.dir+"/ctl/security", auth.Root.Key)
	check(e)
	defer a.Close()
	f := evidence.Filter{From: l.phases[0].StartMS - 100, Until: time.Now().UnixMilli() + 5000}
	seen := map[string]bool{}
	var gaps, lost, unexpected int64
	causes := map[string]int64{}
	for {
		rows, e := a.Search(f, 2000)
		check(e)
		for _, r := range rows {
			if r.Kind == "gap" {
				gaps++
				lost += int64(r.Lost)
				causes[r.Note] += int64(r.Lost)
				continue
			}
			if r.Kind != "connection" {
				continue
			}
			v := r.Event
			require(v != nil && slices.Contains(l.sites, r.Node), "bad address attribution")
			k := r.Node + "/" + v.Session
			// Phases never overlap. Each event belongs to the last phase
			// that started on or before the node's session start time.
			i := sort.Search(len(l.phases), func(i int) bool {
				return l.phases[i].StartMS > v.Start
			})
			if i == 0 {
				unexpected++
				continue
			}
			s := l.phases[i-1]
			c := s.Observed[r.Node]
			if v.Protocol != s.Protocol || len(r.Paths) != 1 || r.Paths[0].IX != "ix-a" || r.Paths[0].Target != target {
				c.Unmatched++
			}
			switch v.Phase {
			case "closed":
				if seen[k] {
					c.Unmatched++
				}
				seen[k] = true
				c.Closed++
				c.Upload += v.Up
				c.Download += v.Down
			case "open":
				if !seen[k] {
					c.Unmatched++
				}
				delete(seen, k)
				c.Opened++
			default:
				c.Unmatched++
			}
			if r.Received > v.At {
				c.LagMS = max(c.LagMS, r.Received-v.At)
			}
			s.Observed[r.Node] = c
		}
		if len(rows) < 2000 {
			break
		}
		f.Before = rows[len(rows)-1].Seq
	}
	summary, e := a.Summary()
	check(e)
	valid := gaps == 0 && len(seen) == 0 && unexpected == 0
	for _, s := range l.phases {
		for _, id := range l.sites {
			c := s.Observed[id]
			if c.Opened != s.Sessions || c.Closed != s.Sessions || c.Unmatched != 0 || c.Upload != s.Bytes || c.Download != s.Bytes {
				valid = false
			}
		}
	}
	return M{"gap_reasons": causes, "matched": valid, "gaps": gaps, "lost": lost, "unpaired": len(seen), "unexpected": unexpected, "summary": summary, "storage": breakdown(a.DB)}
}

func main() {
	require(os.Getenv("HOPAXIS_ISOLATED_AUDIT_BENCH") == "1" && os.Getuid() != 0, "use scripts/bench_audit.py")
	interfaces, e := net.Interfaces()
	check(e)
	for _, v := range interfaces {
		require(v.Flags&net.FlagLoopback != 0 || v.Flags&net.FlagUp == 0, "requires network=none")
	}
	mode, profile := os.Getenv("SCOPE"), os.Getenv("PROFILE")
	require(slices.Contains([]string{"off", "front", "both"}, mode), "invalid scope")
	require(slices.Contains([]string{"smoke", "matrix", "ramp", "offline", "mixed", "steady", "wire-mtls", "wire-tcp"}, profile), "invalid profile")
	dir, e := os.MkdirTemp("/tmp", "audit-lab-")
	check(e)
	// Docker removes the entire anonymous test volume on exit.
	l := &lab{dir: dir, mode: mode, nodes: map[string]*exec.Cmd{}, queues: map[string]*sql.DB{}}
	if mode == "front" {
		l.sites = []string{"front"}
	} else if mode == "both" {
		l.sites = []string{"front", "ix-a"}
	}
	go echo()
	l.setup()
	l.run(profile)
	l.close()
	stats := map[string]spec.BytePair{}
	for _, id := range ids {
		db := readDB(l.dir + "/" + id + "/node.db")
		var m spec.ManagementSample
		check(persist.Load(db, "management-meter-v1", &m))
		db.Close()
		stats[id] = m.Today.Wire
		if !slices.Contains(l.sites, id) {
			_, err := os.Stat(l.dir + "/" + id + "/audit-outbox.db")
			require(os.IsNotExist(err), "queue on disabled node")
		}
	}
	verification := l.verify()
	emit(M{
		"nodeMeter": stats, "probeMeter": takeWire(), "scope": mode, "profile": profile, "phases": l.phases, "verification": verification,
		"go": runtime.Version(), "arch": runtime.GOARCH,
		"kernel": strings.TrimSpace(string(read("/proc/sys/kernel/osrelease"))),
	})
}
