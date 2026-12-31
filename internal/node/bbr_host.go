package node

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

type BBRHostOptions struct {
	ID, Fingerprint, Mode, Controller string
	Network                           bool
	ShareSocket                       bool
}

// Read only the binding and grants. Never source an environment file as root.
func (o *BBRHostOptions) LoadBinding() error {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return errors.New("受管配置仅在 Linux 宿主机上读取")
	}
	if dir, e := os.Lstat("/etc/hopaxis"); e != nil || !dir.IsDir() || !trustedBBRPath(dir) {
		return errors.New("请核对宿主机 BBR 配置目录属主和权限")
	}
	root, e := os.OpenRoot("/etc/hopaxis")
	if e != nil {
		return e
	}
	defer root.Close()
	name := "node.env"
	if o.Mode == "docker" {
		name = "bbr-docker.env"
	}
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || !trustedBBRPath(st) || st.Mode().Perm()&0077 != 0 {
		return errors.New("请核对 BBR 绑定文件属主和权限")
	}
	text, e := readBBRFile(root, name, st, 65536)
	if e != nil {
		return e
	}
	values, e := parseBBRBinding(text)
	if e != nil {
		return e
	}
	o.ID = values["HOPAXIS_NODE_ID"]
	o.Fingerprint = values["HOPAXIS_FINGERPRINT"]
	o.Controller = values["HOPAXIS_CONTROLLER"]
	if scope, ok := values["HOPAXIS_INGRESS_PORTS"]; ok {
		if e := os.Setenv("HOPAXIS_INGRESS_PORTS", scope); e != nil {
			return e
		}
	}
	for _, name := range []string{"HOPAXIS_ALLOW_BBR", "HOPAXIS_ALLOW_BBR_PERSIST", "HOPAXIS_ENABLE_NFT", "HOPAXIS_ENABLE_IPTABLES", "HOPAXIS_ALLOW_INGRESS"} {
		if grant, ok := values[name]; ok && grant != "1" {
			if err := os.Setenv(name, "0"); err != nil {
				return err
			}
		}
	}
	return nil
}

func parseBBRBinding(text string) (map[string]string, error) {
	values := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		switch key {
		case "HOPAXIS_NODE_ID", "HOPAXIS_FINGERPRINT", "HOPAXIS_ALLOW_BBR", "HOPAXIS_ALLOW_BBR_PERSIST", "HOPAXIS_ENABLE_NFT", "HOPAXIS_ENABLE_IPTABLES", "HOPAXIS_ALLOW_INGRESS", "HOPAXIS_INGRESS_PORTS", "HOPAXIS_CONTROLLER":
			if _, exists := values[key]; exists {
				return nil, errors.New("BBR 绑定文件中的授权或标识重复")
			}
			value = strings.TrimSpace(value)
			if len(value) > 1 && (value[0] == '"' || value[0] == 39) && value[0] == value[len(value)-1] {
				value = value[1 : len(value)-1]
			}
			values[key] = value
		}
	}
	if !bbrNodeID.MatchString(values["HOPAXIS_NODE_ID"]) {
		return nil, errors.New("缺少有效的本机节点标识")
	}
	if b, e := hex.DecodeString(values["HOPAXIS_FINGERPRINT"]); e != nil || len(b) != 32 {
		return nil, errors.New("缺少有效的控制器公钥指纹")
	}
	return values, nil
}

const bbrHostData = "/var/lib/hopaxis-bbr"
const bbrBindingKey = "host.binding.v1"

var bbrNodeID = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$")

type bbrHostBinding struct {
	Node, Pin, Instance string
}

type bbrHostServer struct {
	worker  *Node
	proc    bbrProc
	binding bbrHostBinding
	mu      sync.Mutex
	slots   chan struct{}
}

func openBBRHost(o BBRHostOptions, db *persist.Store, p bbrProc) (*bbrHostServer, error) {
	pin, err := hex.DecodeString(o.Fingerprint)
	if err != nil || len(pin) != 32 || !bbrNodeID.MatchString(o.ID) || (o.Mode != "native" && o.Mode != "docker") {
		return nil, errors.New("请核对 BBR 宿主机服务的节点 ID、控制器公钥指纹和部署方式")
	}
	h := &bbrHostServer{worker: &Node{db: db, o: Options{ID: o.ID}}, proc: p, slots: make(chan struct{}, 8)}
	prefix := spec.PluginBBRHost + o.Mode + "-"
	err = persist.Load(db, bbrBindingKey, &h.binding)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	j, e := h.worker.loadBBR()
	if e != nil {
		return nil, e
	}
	if h.binding.Node != o.ID || h.binding.Pin != strings.ToLower(o.Fingerprint) || !strings.HasPrefix(h.binding.Instance, prefix) {
		if j.Pending != "" || j.Original != nil {
			return nil, errors.New("原宿主机仍有 BBR 恢复记录，须先由原节点恢复参数")
		}
		var key [16]byte
		if _, err = rand.Read(key[:]); err != nil {
			return nil, err
		}
		h.binding = bbrHostBinding{Node: o.ID, Pin: strings.ToLower(o.Fingerprint), Instance: prefix + hex.EncodeToString(key[:])}
		if err = persist.Save(db, bbrBindingKey, h.binding); err != nil {
			return nil, err
		}
	}
	if plugins.BBRHost([]string{h.binding.Instance}) != h.binding.Instance {
		return nil, errors.New("宿主机 BBR 身份记录无效")
	}
	return h, nil
}

// No executable, shell command, config text, URL, path or data directory
// crosses IPC. The durable baseline belongs to the host, not the container.
func (h *bbrHostServer) handle(req hostBBRRequest) hostBBRResponse {
	out := hostBBRResponse{bbrEndpointInfo: bbrEndpointInfo{Instance: h.binding.Instance}}
	c := req.Command
	if c == nil {
		out.Writable = bbrAuthorized() && h.proc.writable()
		return out
	}
	if plugins.VerifyBBRHost(*c, h.binding.Node, h.binding.Pin, h.binding.Instance, time.Now()) != nil {
		return out
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !time.Now().Before(c.Expires) {
		return out
	}
	p := h.proc
	p.config.locked = req.RuntimeOnly || !bbrPersistAllowed()
	var r spec.PluginReceipt
	switch {
	case c.Target != nil && c.Target.Persist && p.config.locked:
		r = spec.PluginReceipt{ID: c.ID, Error: "已关闭 BBR 启动配置写入"}
	case plugins.IsWrite(c.Action):
		if e := h.worker.executeBBR(*c, p); e != nil {
			return out
		}
		if e := persist.Load(h.worker.db, pluginReceiptKey, &r); e != nil {
			return out
		}
	default:
		r = h.worker.inspectBBR(*c, p)
	}
	if plugins.CheckReceipt(*c, r) == nil {
		out.Receipt = &r
	}
	return out
}

func (h *bbrHostServer) serve(ctx context.Context, l net.Listener) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	var workers sync.WaitGroup
	defer workers.Wait()
	for {
		c, e := l.Accept()
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return e
		}
		select {
		case h.slots <- struct{}{}:
			workers.Go(func() {
				defer func() { <-h.slots }()
				defer c.Close()
				if c.SetReadDeadline(time.Now().Add(time.Second)) != nil {
					return
				}
				var req hostBBRRequest
				if readBBRFrame(c, &req) != nil || ctx.Err() != nil {
					return
				}
				out := h.handle(req)
				if c.SetWriteDeadline(time.Now().Add(time.Second)) == nil {
					_ = json.NewEncoder(c).Encode(out)
				}
			})
		default:
			c.Close()
		}
	}
}

// WaitBBRHost verifies startup through the same read-only handshake as the
// Node. Type=exec alone cannot guarantee that the database and sockets are ready.
func WaitBBRHost(ctx context.Context, o BBRHostOptions) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if runtime.GOOS != "linux" || (!o.Network && !bbrAuthorized()) || (o.Mode != "native" && o.Mode != "docker") {
		return errors.New("本机未启用 BBR 宿主机服务")
	}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		local, err := callBBRHost(bbrAddress(o.ID, strings.ToLower(o.Fingerprint)), hostBBRRequest{})
		if err == nil && strings.HasPrefix(local.Instance, spec.PluginBBRHost+o.Mode+"-") {
			if o.Network {
				conn, _, e := dialNetwork(networkAddress(o.ID, strings.ToLower(o.Fingerprint)))
				if e != nil {
					select {
					case <-ctx.Done():
						return errNetworkHost
					case <-ticker.C:
						continue
					}
				}
				conn.Close()
			}
			if !o.ShareSocket {
				return nil
			}
			if piped, e := callBBRHost(bbrSocket, hostBBRRequest{}); e == nil && piped.Instance == local.Instance {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("BBR 宿主机服务未就绪，请检查本机绑定、恢复记录与服务日志")
		case <-ticker.C:
		}
	}
}

// This entry point can only operate on the real Linux host. Tests construct
// the handler with temporary procfs fixtures and never call a host command.
func RunBBRHost(ctx context.Context, o BBRHostOptions) error {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return errors.New("BBR 宿主机服务仅供 Linux 宿主机的 root 使用")
	}
	if !bbrAuthorized() && !o.Network {
		return nil
	}
	if err := os.MkdirAll(bbrHostData, 0700); err != nil {
		return err
	}
	if st, err := os.Lstat(bbrHostData); err != nil || !st.IsDir() || !trustedBBRPath(st) || st.Mode().Perm() != 0700 {
		return errors.New("请核对宿主机 BBR 数据目录属主和 0700 权限")
	}
	db, err := persist.Open(bbrHostData, "host", "")
	if err != nil {
		return err
	}
	defer db.Close()
	sys, err := os.OpenRoot("/proc/sys")
	if err != nil {
		return err
	}
	defer sys.Close()
	p := newBBRProc(sys)
	if bbrPersistAllowed() {
		root, e := os.OpenRoot("/")
		if e != nil {
			return e
		}
		defer root.Close()
		p.config.root = root
	}
	h, err := openBBRHost(o, db, p)
	if err != nil {
		return err
	}
	l, err := net.Listen("unix", bbrAddress(o.ID, h.binding.Pin))
	if err != nil {
		return fmt.Errorf("无法开启本机 BBR 通道: %w", err)
	}
	defer l.Close()
	if o.Network {
		network, e := newNetworkHost(o, h)
		if e != nil {
			return fmt.Errorf("检查宿主机网络归属失败: %w", e)
		}
		socket, e := net.Listen("unix", networkAddress(o.ID, h.binding.Pin))
		if e != nil {
			return e
		}
		networkCtx, stop := context.WithCancel(ctx)
		wait := make(chan error, 1)
		go func() { wait <- network.serve(networkCtx, socket); stop() }()
		defer func() { stop(); <-wait }()
		ctx = networkCtx
	}
	if !o.ShareSocket {
		return h.serve(ctx, l)
	}
	// Optional read-only directory mount for a separate network namespace.
	// Keep a stable directory inode across service restarts.
	dir := "/run/hopaxis-bbr"
	if err = os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	if st, e := os.Lstat(dir); e != nil || !st.IsDir() || !trustedBBRPath(st) {
		return errors.New("BBR 套接字目录不受信任")
	}
	// A restrictive service umask must not make the socket unreachable
	// to the non-root Node in a separate network namespace.
	if err = os.Chmod(dir, 0755); err != nil {
		return err
	}
	if st, e := os.Lstat(bbrSocket); e == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return errors.New("BBR 套接字位置已被其他文件占用")
		}
		if err = os.Remove(bbrSocket); err != nil {
			return err
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	pipe, err := net.Listen("unix", bbrSocket)
	if err != nil {
		return err
	}
	defer pipe.Close()
	if err = os.Chmod(bbrSocket, 0666); err != nil {
		return err
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 2)
	for _, sock := range []net.Listener{l, pipe} {
		go func() { done <- h.serve(run, sock) }()
	}
	e := <-done
	cancel()
	return errors.Join(e, <-done)
}
