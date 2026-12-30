package node

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"runtime"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/plugins"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

const bbrSocket = "/run/hopaxis-bbr/host.sock"
const maxBBRFrame = 16 << 10

type bbrConnection struct {
	bbrEndpointInfo
	checked time.Time
	address string
}

type bbrEndpointInfo struct {
	Instance string `json:"instance"`
	Writable bool   `json:"writable,omitempty"`
}

type hostBBRRequest struct {
	Command     *spec.PluginCommand `json:"command,omitempty"`
	RuntimeOnly bool                `json:"runtime_only,omitempty"`
}

type hostBBRResponse struct {
	bbrEndpointInfo
	Receipt *spec.PluginReceipt `json:"receipt,omitempty"`
}

// Linux abstract sockets are local to the network namespace. Native services
// and host-network containers require neither a published port nor a mount.
func bbrAddress(id, pin string) string {
	return "@hopaxis.bbr.v1." + identity.Hash(id+"\x00"+pin)
}

func readBBRFrame(conn io.Reader, value any) error {
	raw := io.LimitReader(conn, maxBBRFrame+1)
	data, err := io.ReadAll(raw)
	if err != nil || len(data) > maxBBRFrame {
		return errors.New("BBR 消息过长或不完整")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(value) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("无效的 BBR 消息")
	}
	return nil
}

func callBBRHost(addr string, req hostBBRRequest) (hostBBRResponse, error) {
	var out hostBBRResponse
	c, err := net.DialTimeout("unix", addr, 180*time.Millisecond)
	if err != nil {
		return out, err
	}
	defer c.Close()
	sock := c.(*net.UnixConn)
	if !bbrTrustedHost(sock) {
		return out, errors.New("无法确认 BBR 宿主机服务身份")
	}
	timeout := 250 * time.Millisecond
	if req.Command != nil {
		timeout = 8 * time.Second
	}
	if err = c.SetDeadline(time.Now().Add(timeout)); err != nil {
		return out, err
	}
	if err = json.NewEncoder(c).Encode(req); err != nil {
		return out, err
	}
	if err = sock.CloseWrite(); err != nil {
		return out, err
	}
	if err = readBBRFrame(c, &out); err != nil {
		return out, err
	}
	if out.Instance == "" || out.Instance == spec.PluginBBRUnavailable || plugins.BBRHost([]string{out.Instance}) != out.Instance {
		return out, errors.New("BBR 宿主机服务标识无效")
	}
	return out, nil
}

// Only the Node exchange loop accesses this cache. Always re-probe before
// executing a command. A missing host must never mean 'write the container'.
func (n *Node) bbrEndpoint(force bool) bbrEndpointInfo {
	if runtime.GOOS != "linux" || n.o.ID == "" || n.o.Fingerprint == "" {
		return bbrEndpointInfo{}
	}
	b := &n.bbrBridge
	if !force && time.Since(b.checked) < 10*time.Second {
		return b.bbrEndpointInfo
	}
	required := b.Instance != "" || os.Getenv("HOPAXIS_BBR_HOST") == "1"
	if _, err := os.Stat("/.dockerenv"); err == nil {
		required = true
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		required = true
	}
	addr := bbrAddress(n.o.ID, n.o.Fingerprint)
	if _, err := os.Lstat(bbrSocket); err == nil {
		addr = bbrSocket
		required = true
	}
	out, err := callBBRHost(addr, hostBBRRequest{})
	*b = bbrConnection{address: addr, checked: time.Now()}
	if err == nil {
		b.bbrEndpointInfo = out.bbrEndpointInfo
	} else if required {
		b.Instance = spec.PluginBBRUnavailable
	}
	return b.bbrEndpointInfo
}

func (n *Node) sendBBRHost(c spec.PluginCommand) error {
	if runtime.GOOS != "linux" || plugins.VerifyBBRHost(c, n.o.ID, n.o.Fingerprint, c.Host.Instance, time.Now()) != nil {
		return n.bbrFailure(c.ID, "宿主机 BBR 签名验证失败，请核对控制器指纹和节点身份")
	}
	peer := n.bbrEndpoint(true)
	if peer.Instance != c.Host.Instance || plugins.IsWrite(c.Action) && (!peer.Writable || !bbrAuthorized()) {
		return n.bbrFailure(c.ID, "宿主机服务已改变或不可写，请重新检查")
	}
	if c.Target != nil && c.Target.Persist && !bbrPersistAllowed() {
		return n.bbrFailure(c.ID, "节点已关闭启动配置授权")
	}
	if j, err := n.loadBBR(); err != nil || j.Original != nil || j.Pending != "" {
		return n.bbrFailure(c.ID, "节点数据目录中仍有直接写入的恢复记录，请先在原运行环境还原")
	}
	result, err := callBBRHost(n.bbrBridge.address, hostBBRRequest{Command: &c, RuntimeOnly: !bbrPersistAllowed()})
	if err != nil || result.Instance != peer.Instance || result.Receipt == nil || plugins.CheckReceipt(c, *result.Receipt) != nil {
		return n.bbrFailure(c.ID, "未取得有效的宿主机回执，请先重新检查实际值和恢复记录")
	}
	return persist.Save(n.db, pluginReceiptKey, *result.Receipt)
}
