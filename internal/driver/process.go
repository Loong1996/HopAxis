package driver

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

func detectBinaries(opt Options) map[string]string {
	found := map[string]string{}
	if runtime.GOOS != "linux" {
		return found
	}
	for _, d := range []struct{ name, path, versionFlag, version string }{
		{"realm", opt.RealmPath, "--version", RealmVersion},
		{"gost", opt.GOSTPath, "-V", GOSTVersion},
	} {
		path := d.path
		if path == "" {
			path, _ = exec.LookPath(d.name)
		}
		if !filepath.IsAbs(path) {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		cmd := exec.CommandContext(ctx, path, d.versionFlag)
		sandbox(cmd)
		output, err := cmd.CombinedOutput()
		cancel()
		fields := strings.Fields(string(output))
		if err == nil && len(fields) >= 2 && strings.EqualFold(fields[0], d.name) && fields[1] == d.version {
			found[d.name] = path
		}
	}
	return found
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
		if _, p, _ := parseTarget(c.Target); p == a.Port {
			continue
		}
		return a.String(), a.Port, nil
	}
	return "", 0, errors.New("no private socket available")
}

func launch(ctx context.Context, c *config) (*child, error) {
	addr, port, err := privateAddr(c)
	if err != nil {
		return nil, err
	}
	var args []string
	switch c.Driver {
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
	cmd := exec.Command(c.binary, args...)
	sandbox(cmd)
	parentDeathSignal(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &child{cmd: cmd, address: addr, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.done) }()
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
