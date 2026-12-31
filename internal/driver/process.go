package driver

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/Loong1996/HopAxis/v2/internal/nodetools"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	RealmVersion = "2.9.6"
	GOSTVersion  = "3.3.3"
)

type child struct {
	cmd     *exec.Cmd
	address string
	done    chan struct{}
}

func (p *child) alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *child) stop() {
	// Stateless per-listener processes have no durable data to flush.
	_ = p.cmd.Process.Kill()
	<-p.done
}

// Do not pass controller credentials, enrollment tokens, shell settings,
// or the user's own Realm/GOST config to an external worker.
func sandbox(cmd *exec.Cmd) {
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "TOKIO_WORKER_THREADS=1", "GOMAXPROCS=2"}
	cmd.WaitDelay = time.Second
}

func privateAddr(c *config) (string, int, error) {
	for range 8 {
		// Both sockets must be unused, including the short interval
		// before exec. Readiness subsequently verifies actual ownership.
		tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			return "", 0, err
		}
		a := tcp.Addr().(*net.TCPAddr)
		udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: a.IP, Port: a.Port})
		tcp.Close()
		if err != nil {
			continue
		}
		udp.Close()
		if _, p, _ := parseTarget(c.streamTarget()); p == a.Port {
			continue
		}
		if c.FXP != nil {
			if _, p, _ := parseTarget(c.FXP.Endpoint); p == a.Port {
				continue
			}
		}
		return a.String(), a.Port, nil
	}
	return "", 0, errors.New("no private socket available")
}

func launch(ctx context.Context, c *config, limits *slots) (*child, error) {
	selected, selErr := c.childTarget(ctx)
	if selErr != nil {
		return nil, selErr
	}
	c = selected
	var bridge *worker
	if c.FXP != nil && c.Role == "entry" && (c.wire != nil || c.udp() || c.Driver == "fxp-v2udp" || c.FXP.V3Options != nil && c.FXP.V3Options.Host != "") {
		var err error
		bridge, err = fxpBridge(ctx, c, limits)
		if err != nil {
			return nil, err
		}
		defer func() {
			if bridge != nil {
				bridge.close()
			}
		}()
	}
	addr, port, err := privateAddr(c)
	if err != nil {
		return nil, err
	}
	var args []string
	var dir string
	var cmd *exec.Cmd
	defer func() {
		if dir != "" {
			_ = os.RemoveAll(dir)
		}
	}()
	switch c.Driver {
	case "fxp-v1", "fxp-v2udp", "fxp-v3":
		cmd, err = fxpCommand(c, port, bridge)
		if err != nil {
			return nil, err
		}
		defer cmd.ExtraFiles[0].Close()
	case "socat":
		bind := strconv.Itoa(port) + ",bind=127.0.0.1,reuseaddr,fork,max-children=4096"
		if c.Protocol == "udp" {
			args = []string{"-T", "65", "-b", "65535", "UDP4-LISTEN:" + bind, "UDP:" + c.Target}
		} else {
			args = []string{"TCP4-LISTEN:" + bind, "TCP:" + c.Target + ",connect-timeout=10"}
		}
	case "nginx":
		dir, err = os.MkdirTemp("", "hopaxis-stream-")
		if err != nil {
			return nil, err
		}
		args, err = streamFiles(ctx, c, addr, dir)
		if err != nil {
			return nil, err
		}
	case "realm":
		args = []string{"-l", addr, "-r", c.Target, "--udp-timeout", "60"}
		if c.udp() {
			args = append(args, "-u")
		}
		if !c.tcp() {
			args = append(args, "-t")
		}
	case "gost":
		if c.tcp() {
			args = append(args, "-L", "tcp://"+addr+"/"+c.Target)
		}
		if c.udp() {
			args = append(args, "-L", "udp://"+addr+"/"+c.Target+"?ttl=60s&readBufferSize=65535")
		}
	default:
		return nil, errors.New("unknown external driver")
	}
	if cmd == nil {
		program, arguments := nodetools.Command(c.binary, args)
		cmd = exec.Command(program, arguments...)
	}
	sandbox(cmd)
	parentDeathSignal(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &child{cmd: cmd, address: addr, done: make(chan struct{})}
	runDir := dir
	dir = ""
	outbound := bridge
	bridge = nil
	go func() {
		defer close(p.done)
		if outbound != nil {
			stop := context.AfterFunc(outbound.ctx, func() { _ = cmd.Process.Kill() })
			defer outbound.close()
			defer stop()
			outbound.serve()
		}
		_ = cmd.Wait()
		if c.Driver == "socat" {
			stopChildren(cmd)
		}
		if runDir != "" {
			_ = os.RemoveAll(runDir)
		}
	}()
	timeout := time.NewTimer(4 * time.Second)
	poll := time.NewTicker(15 * time.Millisecond)
	defer timeout.Stop()
	defer poll.Stop()
	for {
		select {
		case <-ctx.Done():
			p.stop()
			return nil, ctx.Err()
		case <-timeout.C:
			p.stop()
			return nil, errors.New("unable to verify all private listening sockets")
		case <-p.done:
			return nil, errors.New("worker exited before binding")
		case <-poll.C:
			if ownsSockets(cmd.Process.Pid, port, c.tcp(), c.udp()) && p.alive() {
				if c.Stream != nil && c.Role == "transit" && c.Stream.Material.PrivateKey != "" {
					if e := os.Remove(filepath.Join(runDir, "endpoint.key")); e != nil {
						p.stop()
						return nil, errors.New("无法清理临时证书私钥")
					}
				}
				return p, nil
			}
		}
	}
}

// A child which has bound only one of the requested protocols is unhealthy.
// Do not send probe traffic or accept another process' listener as evidence.
func ownsSockets(pid, port int, tcp, udp bool) bool {
	dir := "/proc/" + strconv.Itoa(pid) + "/fd/"
	files, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	owned := map[string]bool{}
	for _, file := range files {
		link, err := os.Readlink(dir + file.Name())
		if err == nil && strings.HasPrefix(link, "socket:[") {
			owned[link] = true
		}
	}
	local := fmt.Sprintf("0100007F:%04X", port)
	check := func(network, state string) bool {
		f, err := os.Open("/proc/self/net/" + network)
		if err != nil {
			return false
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if !strings.Contains(sc.Text(), local) {
				continue
			}
			row := strings.Fields(sc.Text())
			if len(row) >= 10 && row[1] == local && row[3] == state && owned["socket:["+row[9]+"]"] {
				return true
			}
		}
		return false
	}
	return (!tcp || check("tcp", "0A")) && (!udp || check("udp", "07"))
}

// Load the distribution's own Stream module in a standalone non-daemon
// process. The target has already been normalized by parseTarget.
func streamModule() string {
	for _, p := range []string{"/usr/lib/nginx/modules/ngx_stream_module.so", "/usr/lib64/nginx/modules/ngx_stream_module.so", "/usr/local/nginx/modules/ngx_stream_module.so"} {
		if info, e := os.Stat(p); e == nil && info.Mode().IsRegular() {
			return p
		}
	}
	return ""
}
func nginxRules(c *config, addr string) string {
	var b strings.Builder
	if p := streamModule(); p != "" && !nodetools.IsNginx(c.binary) {
		fmt.Fprintf(&b, "load_module %s;\n", p)
	}
	b.WriteString("master_process off; daemon off; pid nginx.pid; error_log stderr error;\nevents {worker_connections 8192;}\nstream {\n")
	if c.tcp() {
		ssl, options := c.streamTLS()
		fmt.Fprintf(&b, "server { listen %s%s; %s proxy_connect_timeout 10s; proxy_timeout 10m; proxy_pass %s; }\n", addr, ssl, options, c.streamTarget())
	}
	if c.udp() {
		fmt.Fprintf(&b, "server { listen %s udp; proxy_timeout 60s; proxy_buffer_size 65535; proxy_pass %s; }\n", addr, c.streamTarget())
	}
	return b.String() + "}\n"
}
