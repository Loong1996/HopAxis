package distribution

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	publicTransfers    = 8
	largeHashWorkers   = 2
	maxProofsPerWorker = 128
	proofLifetime      = 2 * time.Minute
)

type fileStamp struct {
	device, inode                                  uint64
	size, modified, modifiedNS, changed, changedNS int64
}

type publicationProof struct {
	fileStamp
	expected string
}

type hashWorker struct {
	gate   chan struct{}
	proofs map[publicationProof]time.Time
}

// Publisher bounds requests across both the legacy and managed public
// endpoints. No private deployment or SSH read can use a cached HTTP proof.
type Publisher struct {
	downloads chan struct{}
	hashers   [largeHashWorkers]hashWorker
}

func NewPublisher() *Publisher {
	p := &Publisher{downloads: make(chan struct{}, publicTransfers)}
	for i := range p.hashers {
		p.hashers[i] = hashWorker{gate: make(chan struct{}, 1), proofs: make(map[publicationProof]time.Time)}
	}
	return p
}

func (p *Publisher) bounded(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "只读镜像", 405)
			return
		}
		select {
		case p.downloads <- struct{}{}:
			defer func() { <-p.downloads }()
		default:
			w.Header().Set("Retry-After", "10")
			http.Error(w, "下载繁忙，请重试", 503)
			return
		}
		deadline := time.Now().Add(10 * time.Minute)
		ctx, cancel := context.WithDeadline(r.Context(), deadline)
		defer cancel()
		_ = http.NewResponseController(w).SetWriteDeadline(deadline)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func hashMatches(ctx context.Context, f *os.File, size int64, expected string) bool {
	h := sha256.New()
	n, err := io.Copy(h, &contextReader{ctx, io.NewSectionReader(f, 0, size)})
	return err == nil && n == size && hex.EncodeToString(h.Sum(nil)) == expected
}

func (p *Publisher) verified(ctx context.Context, f *os.File, size int64, expected string) bool {
	if size <= MaxManifest {
		return hashMatches(ctx, f, size, expected)
	}
	// The same digest always goes through the same gate. Parallel Range
	// requests wait for the first verification instead of rehashing a GB.
	index := int(expected[0]) % len(p.hashers)
	worker := &p.hashers[index]
	select {
	case worker.gate <- struct{}{}:
		defer func() { <-worker.gate }()
	case <-ctx.Done():
		return false
	}
	stamp, ok := descriptorStamp(f)
	if !ok {
		return hashMatches(ctx, f, size, expected)
	}
	if stamp.size != size {
		return false
	}
	proof := publicationProof{stamp, expected}
	if expires, found := worker.proofs[proof]; found && time.Now().Before(expires) {
		return true
	}
	if !hashMatches(ctx, f, size, expected) {
		return false
	}
	after, ok := descriptorStamp(f)
	if !ok || after != stamp {
		return false
	}
	if len(worker.proofs) >= maxProofsPerWorker {
		clear(worker.proofs)
	}
	worker.proofs[proof] = time.Now().Add(proofLifetime)
	return true
}

// A recognized filename alone does not authorize publication. The local
// operator approves the read-only tree. A managed cache additionally binds
// its manifest to the digest in the public URL and restricts its file scope.
func (p *Publisher) open(ctx context.Context, root *os.Root, version, pin, name string) (*os.File, os.FileInfo, error) {
	meta, err := localSnapshot(root, version)
	if err != nil || pin != "" && meta.Digest != pin {
		return nil, nil, os.ErrNotExist
	}
	expected := meta.Files[name]
	limit := int64(math.MaxInt64)
	switch name {
	case ManifestName:
		expected, limit = meta.Digest, MaxManifest
	case ManifestName + ".sig":
		limit = 128
	default:
		if expected == "" {
			return nil, nil, os.ErrNotExist
		}
	}
	if pin != "" {
		limit = NodeLimit(name)
		if limit == 0 {
			return nil, nil, os.ErrNotExist
		}
	}
	f, err := regularFile(root, version+"/"+name, limit)
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil || st.Size() < 1 || st.Size() > limit {
		f.Close()
		return nil, nil, os.ErrNotExist
	}
	ok := false
	switch {
	case name == ManifestName+".sig":
		// The update client checks the signature against its independent
		// public key. Only a canonical Ed25519 sidecar is publishable.
		raw, readErr := io.ReadAll(io.NewSectionReader(f, 0, limit))
		encoded := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
		sig, decodeErr := base64.StdEncoding.Strict().DecodeString(encoded)
		ok = readErr == nil && decodeErr == nil && len(sig) == ed25519.SignatureSize && base64.StdEncoding.EncodeToString(sig) == encoded
	case pin != "" && limit <= MaxManifest:
		_, err = verifyNodeFile(f, name, expected)
		ok = err == nil
	default:
		ok = p.verified(ctx, f, st.Size(), expected) && (pin == "" || checkArchitecture(f, name) == nil)
	}
	if !ok {
		f.Close()
		return nil, nil, os.ErrNotExist
	}
	return f, st, nil
}

func (p *Publisher) send(w http.ResponseWriter, r *http.Request, root *os.Root, version, pin, name string) {
	f, st, err := p.open(r.Context(), root, version, pin, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	if pin == "" {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600, immutable")
	}
	http.ServeContent(w, r, name, st.ModTime(), io.NewSectionReader(f, 0, st.Size()))
}

func (p *Publisher) mirror(w http.ResponseWriter, r *http.Request, root *os.Root) {
	version, name, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !ok || !ValidVersion(version) || !(assetName.MatchString(name) || name == ManifestName || name == ManifestName+".sig") {
		http.NotFound(w, r)
		return
	}
	p.send(w, r, root, version, "", name)
}

// Handler serves an operator-provided, open release root (mirror serve).
func Handler(root *os.Root) http.Handler {
	p := NewPublisher()
	return p.bounded(func(w http.ResponseWriter, r *http.Request) { p.mirror(w, r, root) })
}

// ReadOnly reopens the local operator's fixed root on each request so an
// atomically replaced release tree can be used without restarting the server.
func (p *Publisher) ReadOnly(path string) http.Handler {
	return p.bounded(func(w http.ResponseWriter, r *http.Request) {
		root, err := os.OpenRoot(path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer root.Close()
		p.mirror(w, r, root)
	})
}

func (p *Publisher) Cached(cache *Cache) http.Handler {
	return p.bounded(func(w http.ResponseWriter, r *http.Request) {
		pin, version, name := r.PathValue("digest"), r.PathValue("version"), r.PathValue("file")
		if !validKey(version, pin) || NodeLimit(name) == 0 {
			http.NotFound(w, r)
			return
		}
		root, err := cache.openDigest(pin)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer root.Close()
		p.send(w, r, root, version, pin, name)
	})
}
