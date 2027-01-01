package control

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
)

const panelPEMLimit = 64 << 10

var panelUploadID = regexp.MustCompile("^[A-Z2-7]{26,64}$")

type panelCertificate struct {
	Pin     string    `json:"pin"`
	Digest  string    `json:"digest"`
	Issuer  string    `json:"issuer"`
	Expires time.Time `json:"expires"`
}

func panelInfo(c *tls.Certificate) panelCertificate {
	return panelCertificate{identity.Fingerprint(c.Leaf), identity.Hash(string(c.Leaf.Raw)), c.Leaf.Issuer.String(), c.Leaf.NotAfter}
}

// Reject mixed PEM, extra private keys and broken or out-of-order chains.
// Never trust a root merely because it came with a submitted chain.
func (s *Server) panelImport(pair identity.Pair, host string) (*tls.Certificate, error) {
	invalid := problem(422, "请选择完整 PEM 证书链和对应的未加密私钥，每项不超过 64 KiB")
	if len(pair.Cert) > panelPEMLimit || len(pair.Key) > panelPEMLimit {
		return nil, invalid
	}
	for index, v := range []string{pair.Cert, pair.Key} {
		raw := strings.TrimSpace(v)
		count := 0
		for raw != "" {
			b, rest := pem.Decode([]byte(raw))
			if b == nil || !strings.HasPrefix(raw, "-----BEGIN "+b.Type+"-----") || len(b.Headers) != 0 {
				return nil, invalid
			}
			if index == 0 {
				if b.Type != "CERTIFICATE" || count >= 10 {
					return nil, invalid
				}
			} else if count != 0 || (b.Type != "PRIVATE KEY" && b.Type != "RSA PRIVATE KEY" && b.Type != "EC PRIVATE KEY") {
				return nil, invalid
			}
			count++
			raw = strings.TrimSpace(string(rest))
		}
		if count == 0 || count != strings.Count(v, "-----BEGIN ") {
			return nil, invalid
		}
	}
	c, err := pair.TLS()
	if err != nil || c.Leaf.IsCA || (c.Leaf.KeyUsage != 0 && c.Leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0) {
		return nil, invalid
	}
	inter := x509.NewCertPool()
	previous := c.Leaf
	for _, der := range c.Certificate[1:] {
		issuer, e := x509.ParseCertificate(der)
		if e != nil || previous.CheckSignatureFrom(issuer) != nil || time.Now().Before(issuer.NotBefore) || !time.Now().Before(issuer.NotAfter) {
			return nil, problem(422, "证书链顺序、签名或有效期错误")
		}
		inter.AddCert(issuer)
		previous = issuer
	}
	roots, e := s.auth.Root.Root()
	if e != nil {
		return nil, e
	}
	if file := os.Getenv("HOPAXIS_PANEL_CA_FILE"); file != "" {
		raw, e := os.ReadFile(file)
		if e != nil || !roots.AppendCertsFromPEM(raw) {
			return nil, problem(409, "请在本机检查 HOPAXIS_PANEL_CA_FILE")
		}
	} else if extra, ok := s.setting("panel-ca").parsed.([]*x509.Certificate); ok {
		for _, ca := range extra {
			roots.AddCert(ca)
		}
	}
	opts := x509.VerifyOptions{DNSName: host, Intermediates: inter, Roots: roots}
	if _, e = c.Leaf.Verify(opts); e != nil {
		opts.Roots = nil
		if _, e = c.Leaf.Verify(opts); e != nil {
			return nil, problem(422, "请核对受信签发机构、管理地址、服务端用途、有效期和完整中间链")
		}
	}
	return &c, nil
}

type panelChange struct {
	Origin      string `json:"origin"`
	Port        int    `json:"port"`
	Mode        string `json:"mode"`
	Certificate string `json:"certificate"`
	Key         string `json:"key"`
}

func (p *PanelSession) propose(q panelChange) (panelBinding, *tls.Certificate, error) {
	next := p.binding
	next.Origin, next.Port = q.Origin, q.Port
	if !p.host.allowed(next, p.s.panelAccess()) {
		return next, nil, problem(422, "请先登记受信管理地址与监听端口，再选择对应组合")
	}
	u, _ := url.Parse(q.Origin)
	if q.Mode != "upload" && (q.Certificate != "" || q.Key != "") {
		return next, nil, problem(422, "请清空多余的证书和私钥")
	}
	var cert *tls.Certificate
	var err error
	switch q.Mode {
	case "keep":
		cert, err = p.certificate()
	case "self":
		var pair identity.Pair
		pair, err = p.s.auth.Root.ReissuePanel(p.s.auth.Server, u.Hostname(), time.Now())
		if err == nil {
			next.Builtin, next.Self, next.Upload = true, pair.Cert, ""
			cert, err = p.s.panelImport(pair, u.Hostname())
		}
	case "upload":
		cert, err = p.s.panelImport(identity.Pair{Cert: q.Certificate, Key: q.Key}, u.Hostname())
		next.Upload, next.Builtin = identity.Random(), false
	default:
		return next, nil, problem(422, "请选择沿用、上传或本机自签")
	}
	if err != nil {
		return next, nil, err
	}
	if cert.Leaf.VerifyHostname(u.Hostname()) != nil || time.Now().Before(cert.Leaf.NotBefore) || !cert.Leaf.NotAfter.After(time.Now().Add(10*time.Minute)) {
		return next, nil, problem(422, "证书与新主机名不符、尚未生效或即将过期")
	}
	return next, cert, nil
}

func (h *PanelHost) uploadDir(id string) string {
	return filepath.Join(h.base.DataDir, "panel-tls", id)
}
func (h *PanelHost) cleanUpload(id string) {
	if !panelUploadID.MatchString(id) {
		return
	}
	dir := h.uploadDir(id)
	for _, name := range []string{"server.crt", "server.key"} {
		_ = os.Remove(filepath.Join(dir, name))
	}
	_ = os.Remove(dir)
}
func (h *PanelHost) stageUpload(id string, pair identity.Pair) error {
	dir := h.uploadDir(id)
	base := filepath.Dir(dir)
	if e := os.MkdirAll(base, 0700); e != nil {
		return e
	}
	if !panelPrivate(base, true) {
		return errors.New("panel-tls 目录须为私有目录")
	}
	if e := os.Mkdir(dir, 0700); e != nil {
		return e
	}
	for name, data := range map[string]string{"server.crt": pair.Cert, "server.key": pair.Key} {
		f, e := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		_, e = f.WriteString(data)
		if e = errors.Join(e, f.Sync(), f.Close()); e != nil {
			return e
		}
	}
	return errors.Join(syncDirectory(dir), syncDirectory(base))
}
func panelPrivate(path string, dir bool) bool {
	fi, e := os.Lstat(path)
	return e == nil && fi.Mode().Perm()&0077 == 0 && ((dir && fi.IsDir()) || (!dir && fi.Mode().IsRegular() && fi.Size() > 0 && fi.Size() <= panelPEMLimit))
}
func (h *PanelHost) uploadOptions(o *Options, id string) error {
	dir := h.uploadDir(id)
	o.CertFile, o.KeyFile = filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	if !panelPrivate(filepath.Dir(dir), true) || !panelPrivate(dir, true) || !panelPrivate(o.CertFile, false) || !panelPrivate(o.KeyFile, false) {
		return errors.New("请检查 panel-tls 中的私有证书文件和目录")
	}
	return nil
}
