package evidence

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The optional archive daemon implements this closed storage API only. No
// arbitrary SQL, server paths, signing keys or panel credentials go over it.
// All facts, queries and results are carried by mutually authenticated TLS.
const (
	servicePath = "/hopaxis/archive/v1/"
	clientName  = "hopaxis-archive-controller"
	maxMessage  = 32 << 20
	maxWire     = 36 << 20
	mediaType   = "application/vnd.hopaxis.archive.v1+deflate"
)

type operation struct {
	Key     string  `json:"key,omitempty"`
	Seq     int64   `json:"seq,omitempty"`
	At      int64   `json:"at,omitempty"`
	Before  int64   `json:"before,omitempty"`
	Digest  []byte  `json:"digest,omitempty"`
	Rows    []Row   `json:"rows,omitempty"`
	Paths   []Path  `json:"paths,omitempty"`
	Filter  Filter  `json:"filter,omitzero"`
	Limit   int     `json:"limit,omitempty"`
	IDs     []int64 `json:"ids,omitempty"`
	Ref     string  `json:"ref,omitempty"`
	Release bool    `json:"release,omitempty"`
}

type remoteArchive struct {
	client *http.Client
	url    string
}

func credentials(dir, role string) (tls.Certificate, *x509.CertPool, error) {
	var zero tls.Certificate
	if dir == "" {
		return zero, nil, errors.New("需指定审计存储证书目录")
	}
	key := filepath.Join(dir, role+".key")
	if e := checkKey(key); e != nil {
		return zero, nil, e
	}
	cert, e := identity.LoadTLS(filepath.Join(dir, role+".pem"), key)
	if e != nil {
		return zero, nil, e
	}
	ca, e := os.ReadFile(filepath.Join(dir, "ca.pem"))
	if e != nil {
		return zero, nil, e
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return zero, nil, errors.New("审计服务器 CA 证书无效")
	}
	return cert, pool, nil
}
func checkKey(path string) error {
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 64<<10 {
		return errors.New("审计存储密钥必须为仅所有者可访问的普通文件")
	}
	return nil
}

func OpenRemote(address, certDir string) (*Archive, error) {
	if !spec.ValidManagementEndpoint(address) {
		return nil, errors.New("审计服务器需要 HTTPS 根地址")
	}
	cert, ca, e := credentials(certDir, "client")
	if e != nil {
		return nil, e
	}
	cfg := &tls.Config{RootCAs: ca, MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
	tr := &http.Transport{TLSClientConfig: cfg, ForceAttemptHTTP2: true, MaxIdleConns: 4, MaxConnsPerHost: 8, IdleConnTimeout: 60 * time.Second, TLSHandshakeTimeout: 5 * time.Second, MaxResponseHeaderBytes: 16 << 10, DisableCompression: true}
	a := &Archive{remote: &remoteArchive{
		url:    address + servicePath,
		client: &http.Client{Transport: tr, Timeout: 12 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }},
	}}
	if e = a.remote.call("ping", operation{}, nil); e != nil {
		a.Close()
		return nil, e
	}
	return a, nil
}

func message(v any) ([]byte, error) {
	raw, e := json.Marshal(v)
	if e != nil {
		return nil, e
	}
	if len(raw) > maxMessage {
		return nil, errOversize
	}
	return deflate(raw, false)
}

func readMessage(r io.Reader, out any) error {
	buf, e := io.ReadAll(io.LimitReader(r, maxWire+1))
	if e != nil {
		return e
	}
	if len(buf) > maxWire {
		return errOversize
	}
	body, e := inflate(buf, maxMessage)
	if e != nil {
		return e
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if e = d.Decode(out); e != nil {
		return e
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("审计消息包含多余内容")
	}
	return nil
}

var (
	errUnavailable = errors.New("独立审计服务器连接或证书校验失败")
	errCall        = errors.New("审计服务器未确认请求，请检查服务运行状态")
	errConflict    = errors.New("审计批次冲突")
	errInvalid     = errors.New("审计服务器请求无效")
)

func (r *remoteArchive) call(action string, op operation, dest any) error {
	body, e := message(op)
	if e != nil {
		return e
	}
	req, e := http.NewRequest(http.MethodPost, r.url+action, bytes.NewReader(body))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", mediaType)
	res, e := r.client.Do(req)
	if e != nil {
		return errUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		// Map only explicit protocol errors. A proxy's 404 is not a
		// missing cursor and must never cause history replay.
		if res.Header.Get("Content-Type") != mediaType {
			return errCall
		}
		switch res.StatusCode {
		case http.StatusNotFound:
			if action == "load" {
				return sql.ErrNoRows
			}
		case http.StatusLocked:
			return errHeld
		case http.StatusConflict:
			return errConflict
		case http.StatusRequestEntityTooLarge:
			return errOversize
		case http.StatusBadRequest:
			return errInvalid
		}
		return errCall
	}
	if res.Header.Get("Content-Type") != mediaType {
		return errCall
	}
	if dest == nil {
		var ok bool
		if readMessage(res.Body, &ok) != nil || !ok {
			return errCall
		}
		return nil
	}
	if readMessage(res.Body, dest) != nil {
		return errCall
	}
	return nil
}

func (a *Archive) dispatch(action string, o operation) (any, error) {
	switch action {
	case "ping":
		return true, nil
	case "append":
		if o.Key == "" || len(o.Key) > 512 || len(o.Digest) != sha256.Size || len(o.Rows) == 0 || len(o.Rows) > 4096 {
			return nil, errInvalid
		}
		return true, a.Update(func(tx *sql.Tx) error { return a.appendDigest(tx, o.Key, o.Digest, o.Rows) })
	case "search":
		if o.Filter.Validate() != nil || o.Limit < 1 || o.Limit > 5001 {
			return nil, errInvalid
		}
		return a.Search(o.Filter, o.Limit)
	case "hold":
		return true, a.Hold(o.IDs, o.Ref, o.Release)
	case "summary":
		return a.Summary()
	case "prune":
		return a.Prune(o.Before)
	case "purge":
		return true, a.Purge()
	case "bindings":
		if o.Key == "" || len(o.Key) > 256 {
			return nil, errInvalid
		}
		return true, a.Bindings(o.Key, o.Seq, o.At, o.Paths)
	case "cursor", "load":
		if len(o.Key) > 512 || !(strings.HasPrefix(o.Key, "events/") || strings.HasPrefix(o.Key, "revision/")) {
			return nil, errInvalid
		}
		if action == "cursor" {
			if !strings.HasPrefix(o.Key, "events/") || len(o.Rows) > 4096 {
				return nil, errInvalid
			}
			return true, a.Cursor(o.Key, o.Seq, o.Rows)
		}
		var n int64
		e := a.LoadCursor(o.Key, &n)
		return n, e
	default:
		return nil, errInvalid
	}
}

// Each client certificate has a separate trust root from the Node PKI.
// The dedicated CA key is discarded by the initializer. A Node certificate
// cannot authorize searches, archive deletion or any other storage action.
func (a *Archive) serveRPC(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 || r.TLS.PeerCertificates[0].Subject.CommonName != clientName {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	action, ok := strings.CutPrefix(r.URL.Path, servicePath)
	if r.Method != http.MethodPost || !ok || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.Header.Get("Content-Type") != mediaType || r.Header.Get("Origin") != "" || r.ContentLength > maxWire {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", mediaType)
	var q operation
	if e := readMessage(r.Body, &q); e != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	out, e := a.dispatch(action, q)
	var reply []byte
	if e == nil {
		reply, e = message(out)
	}
	switch {
	case e == nil:
		_, _ = w.Write(reply)
	case errors.Is(e, sql.ErrNoRows):
		w.WriteHeader(http.StatusNotFound)
	case errors.Is(e, errConflict):
		w.WriteHeader(http.StatusConflict)
	case errors.Is(e, errHeld):
		w.WriteHeader(http.StatusLocked)
	case errors.Is(e, errOversize):
		w.WriteHeader(http.StatusRequestEntityTooLarge)
	case errors.Is(e, errInvalid):
		w.WriteHeader(http.StatusBadRequest)
	default:
		w.WriteHeader(http.StatusInternalServerError)
	}
}
