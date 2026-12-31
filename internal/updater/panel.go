package updater

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
	releasepins "github.com/Loong1996/HopAxis/v2/scripts/release-pins"
)

// The management identity can attest only the published release pin.
// The host verifies this binding even if a container supplies the bytes
// through a shared mailbox. Explicit host trust always takes precedence.
func pinMessage(version, pin, task string) []byte {
	return []byte("HopAxis official manifest v1\x00" + version + "\x00" + pin + "\x00" + task)
}
func SignOfficialPin(signer crypto.Signer, version, pin, task string) (string, error) {
	if !spec.ValidVersion(version) || !validDigest(pin) || task == "" || len(task) > 80 {
		return "", os.ErrInvalid
	}
	der, err := x509.MarshalPKIXPublicKey(signer.Public())
	if err != nil {
		return "", err
	}
	msg := pinMessage(version, pin, task)
	var opts crypto.Hash
	if _, ok := signer.Public().(ed25519.PublicKey); !ok {
		sum := sha256.Sum256(msg)
		msg = sum[:]
		opts = crypto.SHA256
	}
	signature, err := signer.Sign(rand.Reader, msg, opts)
	if err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(der) + "." + base64.RawStdEncoding.EncodeToString(signature), nil
}
func verifyPin(proof, fingerprint, version, pin, task string) bool {
	a, b, ok := strings.Cut(proof, ".")
	if !ok || len(proof) > 4096 || task == "" || !validDigest(pin) || !spec.ValidVersion(version) {
		return false
	}
	raw, err := base64.RawStdEncoding.Strict().DecodeString(a)
	digest := sha256.Sum256(raw)
	if err != nil || !strings.EqualFold(strings.ReplaceAll(fingerprint, ":", ""), hex.EncodeToString(digest[:])) {
		return false
	}
	key, err := x509.ParsePKIXPublicKey(raw)
	if err != nil {
		return false
	}
	sig, err := base64.RawStdEncoding.Strict().DecodeString(b)
	if err != nil {
		return false
	}
	var algorithm x509.SignatureAlgorithm
	switch key.(type) {
	case *ecdsa.PublicKey:
		algorithm = x509.ECDSAWithSHA256
	case *rsa.PublicKey:
		algorithm = x509.SHA256WithRSA
	case ed25519.PublicKey:
		algorithm = x509.PureEd25519
	default:
		return false
	}
	return (&x509.Certificate{PublicKey: key}).CheckSignature(algorithm, pinMessage(version, pin, task), sig) == nil
}

type PanelFile struct {
	io.ReadCloser
	Size   int64
	Proof  string
	Filled bool
}
type PanelReader func(context.Context, string) (PanelFile, error)
type Delivery struct {
	ID, Fingerprint string
	NoOrigin        bool
	// DataDir is the trusted local state root. It is not the mirror cache.
	DataDir  string
	Panel    PanelReader
	Progress func(spec.DownloadProgress)
}
type deliveryKey struct{}

func WithDelivery(ctx context.Context, d Delivery) context.Context {
	return context.WithValue(ctx, deliveryKey{}, d)
}
func delivery(ctx context.Context) Delivery { d, _ := ctx.Value(deliveryKey{}).(Delivery); return d }

var builtInPins = sync.OnceValue(releasepins.Known)

// Do not treat a shared or linked cache as the independent receipt root.
func (d Delivery) trustRoot() (*os.Root, error) {
	if d.DataDir == "" || !safeNodeDirectory(d.DataDir) {
		return nil, os.ErrInvalid
	}
	path := filepath.Join(d.DataDir, "update-trust")
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() || !safeOwner(st) || st.Mode().Perm()&0077 != 0 {
		return nil, os.ErrInvalid
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	if check, e := root.Stat("."); e != nil || !os.SameFile(st, check) {
		root.Close()
		return nil, os.ErrInvalid
	}
	return root, nil
}

func (d Delivery) anchor(version string) string {
	if v := builtInPins()[version]; validDigest(v) {
		return v
	}
	if d.DataDir == "" {
		return ""
	}
	r, err := d.trustRoot()
	if err != nil {
		return ""
	}
	defer r.Close()
	fi, err := r.Lstat(version)
	if err != nil || !fi.Mode().IsRegular() || !safeOwner(fi) || fi.Size() != 64 || fi.Mode().Perm()&0077 != 0 {
		return ""
	}
	f, err := r.Open(version)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, e := f.Stat(); e != nil || !os.SameFile(st, fi) {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(f, 65))
	if err != nil || !validDigest(string(b)) {
		return ""
	}
	return string(b)
}
func (d Delivery) remember(version, pin string) {
	if d.DataDir == "" || !validDigest(pin) || !spec.ValidVersion(version) {
		return
	}
	path := filepath.Join(d.DataDir, "update-trust")
	if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
		return
	}
	root, err := d.trustRoot()
	if err != nil {
		return
	}
	defer root.Close()
	f, err := root.OpenFile(version, os.O_WRONLY|os.O_EXCL|os.O_CREATE, 0600)
	if err != nil {
		return
	}
	_, err = f.WriteString(pin)
	if err != nil || f.Sync() != nil {
		_ = root.Remove(version)
	}
	f.Close()
}
func rawPin(m *manifest) string { sum := sha256.Sum256(m.raw); return hex.EncodeToString(sum[:]) }

type progressReader struct {
	io.ReadCloser
	total   int64
	n, last int64
	emit    func(int64, int64)
}

func (r *progressReader) Read(b []byte) (int, error) {
	n, err := r.ReadCloser.Read(b)
	r.n += int64(n)
	if r.n-r.last >= 512<<10 || err == io.EOF {
		r.last = r.n
		r.emit(r.n, r.total)
	}
	return n, err
}
func (d Delivery) event(asset, source, phase, previous string, n, total int64) {
	if d.Progress == nil {
		return
	}
	arch := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(asset, "hopaxis-linux-"), "hopaxis-docker-linux-"), ".tar.gz")
	d.Progress(spec.DownloadProgress{ID: d.ID, Arch: arch, Image: strings.HasPrefix(asset, "hopaxis-docker-"), Phase: phase, Source: source, Fallback: previous, Bytes: n, Total: max(0, total)})
}
func (d Delivery) panelSource(proof *string, origin *string) source {
	return func(ctx context.Context, name string) (io.ReadCloser, error) {
		if d.Panel == nil {
			return nil, errors.New("面板下载不可用")
		}
		f, err := d.Panel(ctx, name)
		if err != nil {
			return nil, err
		}
		if name == sumsName {
			*proof = f.Proof
		}
		if f.Filled {
			*origin = "panel-fill"
		}
		return f, nil
	}
}
