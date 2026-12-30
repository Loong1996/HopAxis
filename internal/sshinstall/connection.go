package sshinstall

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

// Secrets are short lived inputs. In particular, SSH passwords must never be
// reused as sudo passwords, persisted in a job or returned by its API.
type Login struct {
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"private_key,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
}
type Credentials struct {
	Host Login `json:"host"`
	Jump Login `json:"jump,omitempty"`
}

var errLogin = errors.New("请提供密码或可读取的 SSH 私钥，核对私钥口令")
var errPin = errors.New("SSH 主机指纹不符，已停止连接。请在机器控制台独立复核主机公钥")
var errNetwork = errors.New("连接 SSH 超时或不可达，请核对主机、端口和跳板授权")
var errAuth = errors.New("SSH 验证失败，请核对登录用户、凭据、SSH 算法及服务配置")
var errProtocol = errors.New("未收到预期的 SSH 安装回执，请检查远端系统与同版接入脚本")

func (c Login) valid() bool {
	return len(c.PrivateKey) <= 64<<10 && len(c.Passphrase) <= 1024 && len(c.Password) <= 1024 &&
		(c.Password != "") != (c.PrivateKey != "") && (c.PrivateKey != "" || c.Passphrase == "") &&
		!strings.ContainsAny(c.Password, "\x00\r\n")
}
func (c Credentials) Valid(jump bool) bool {
	return c.Host.valid() && ((jump && c.Jump.valid()) || (!jump && c.Jump == (Login{})))
}
func (c Login) auth() (ssh.AuthMethod, error) {
	if !c.valid() {
		return nil, errLogin
	}
	if c.Password != "" {
		return ssh.Password(c.Password), nil
	}
	key := []byte(c.PrivateKey)
	defer clear(key)
	var signer ssh.Signer
	var err error
	if c.Passphrase != "" {
		pass := []byte(c.Passphrase)
		defer clear(pass)
		signer, err = ssh.ParsePrivateKeyWithPassphrase(key, pass)
	} else {
		signer, err = ssh.ParsePrivateKey(key)
	}
	if err != nil {
		return nil, errLogin
	}
	return ssh.PublicKeys(signer), nil
}

type Connection struct {
	host   Grant
	client *ssh.Client
	jump   *ssh.Client
	stop   func() bool
	once   sync.Once
}

func (c *Connection) close() {
	c.once.Do(func() {
		if c.jump != nil {
			_ = c.jump.Close()
		}
		_ = c.client.Close()
	})
}
func (c *Connection) Close() { c.stop(); c.close() }

// The target key is checked inside the separate end-to-end SSH connection.
// Jump hosts do not receive the target password or private key.
func open(parent context.Context, g Grant, secret Login, via *ssh.Client) (*ssh.Client, error) {
	method, err := secret.auth()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	addr := g.address()
	var conn net.Conn
	if via == nil {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = via.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, errNetwork
	}
	stop := context.AfterFunc(ctx, func() {
		if via != nil {
			_ = via.Close()
		}
		_ = conn.Close()
	})
	// No SSH agent or keyboard-interactive fallback. Verify before user auth.
	alg := ssh.SupportedAlgorithms()
	var pinFailed atomic.Bool
	hostAlgos := []string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	if g.HostKey != "" {
		hostAlgos = []string{g.HostKey}
	}
	config := &ssh.ClientConfig{
		Config: ssh.Config{KeyExchanges: alg.KeyExchanges, Ciphers: alg.Ciphers, MACs: alg.MACs},
		User:   g.User, Auth: []ssh.AuthMethod{method}, HostKeyAlgorithms: hostAlgos,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if subtle.ConstantTimeCompare([]byte(g.Fingerprint), []byte(ssh.FingerprintSHA256(key))) != 1 {
				pinFailed.Store(true)
				return errPin
			}
			return nil
		},
	}
	transport, channels, requests, err := ssh.NewClientConn(conn, addr, config)
	if !stop() || ctx.Err() != nil {
		_ = conn.Close()
		return nil, errNetwork
	}
	if err != nil {
		_ = conn.Close()
		if pinFailed.Load() {
			return nil, errPin
		}
		return nil, errAuth
	}
	return ssh.NewClient(transport, channels, requests), nil
}

func Connect(ctx context.Context, p Policy, id string, c Credentials) (*Connection, error) {
	g, ok := p.Match(id)
	if !ok || g.JumpOnly || p.validate() != nil {
		return nil, errPolicy
	}
	if !c.Valid(g.Jump != "") {
		return nil, errLogin
	}
	var jump *ssh.Client
	var err error
	if g.Jump != "" {
		j, _ := p.Match(g.Jump)
		jump, err = open(ctx, j, c.Jump, nil)
		if err != nil {
			return nil, errors.New("前置跳板 · " + err.Error())
		}
	}
	client, err := open(ctx, g, c.Host, jump)
	if err != nil {
		if jump != nil {
			_ = jump.Close()
		}
		return nil, err
	}
	out := &Connection{host: g, client: client, jump: jump}
	out.stop = context.AfterFunc(ctx, out.close)
	return out, nil
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func (c *Connection) root(script string) string {
	prefix := ""
	if c.host.User != "root" {
		prefix = "sudo -n -- "
	}
	return prefix + "env -i PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin HOME=/root LC_ALL=C /bin/sh -c " + quote(script)
}

// Avoid collecting unbounded output, login banners or error text in the
// controller. Only the small typed result of the fixed probe may leave here.
type limited struct{ bytes.Buffer }

func (w *limited) Write(b []byte) (int, error) {
	if w.Len()+len(b) > 4096 {
		return 0, io.ErrShortBuffer
	}
	return w.Buffer.Write(b)
}
func (c *Connection) probe(script string) (string, error) {
	session, e := c.client.NewSession()
	if e != nil {
		return "", errNetwork
	}
	defer session.Close()
	var out limited
	session.Stdout = &out
	session.Stderr = io.Discard
	if session.Run(c.root(script)) != nil {
		return "", errors.New("远端预检失败，需要 root 或已授权的 sudo -n，且须允许无终端执行")
	}
	return strings.TrimSpace(out.String()), nil
}
