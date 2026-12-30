package distribution

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func publicFixture(t testing.TB) (*Publisher, http.Handler, string, string) {
	t.Helper()
	root := t.TempDir()
	folder := filepath.Join(root, "dev")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	key := "hopaxis-docker-linux-arm64.tar.gz"
	b := bytes.Repeat([]byte("release-data-"), (8<<20)/13)
	expected := hash(b)
	if err := os.WriteFile(filepath.Join(folder, key), b, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, ManifestName), []byte(fmt.Sprintf("%s  %s\n", expected, key)), 0600); err != nil {
		t.Fatal(err)
	}
	p := NewPublisher()
	return p, p.ReadOnly(root), filepath.Join(folder, key), expected
}

func TestPublishedRangeRecheckAndInvalidation(t *testing.T) {
	p, h, path, expected := publicFixture(t)
	serve := func(method string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "/dev/"+filepath.Base(path), nil)
		r.Header.Set("Range", "bytes=0-6")
		h.ServeHTTP(w, r)
		if w.Code != want || want == 206 && method == "GET" && w.Body.String() != "release" {
			t.Fatal(method, w.Code, want)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	before, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	stamp, supported := descriptorStamp(f)
	f.Close()
	worker := &p.hashers[int(expected[0])%len(p.hashers)]
	serve("GET", 206)
	expiry := worker.proofs[publicationProof{stamp, expected}]
	for i := 0; i < 12; i++ {
		serve("HEAD", 206)
		serve("GET", 206)
	}
	if supported && (expiry.IsZero() || worker.proofs[publicationProof{stamp, expected}] != expiry || len(worker.proofs) != 1) {
		t.Fatal("repeated Range and HEAD did not reuse the single proof")
	}
	v, err := os.OpenRoot(filepath.Dir(filepath.Dir(path)))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	meta, err := localSnapshot(v, "dev")
	if err != nil {
		t.Fatal(err)
	}
	inv := new(Inventory)
	if verified := inv.Inspect(v, meta); verified.Files[filepath.Base(path)] != expected {
		t.Fatal("not initially available")
	}
	// Keep the inode, size and modification timestamp. A weaker cache key
	// based on just those fields would return unapproved bytes here.
	out, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = out.WriteAt([]byte("foreign"), 0); err != nil {
		t.Fatal(err)
	}
	out.Close()
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	serve("GET", 404)
	serve("HEAD", 404)
	if verified := inv.Inspect(v, meta); verified.Files[filepath.Base(path)] != "" {
		t.Fatal("stale inventory approval")
	}
	if err := os.Remove(filepath.Join(filepath.Dir(path), ManifestName)); err != nil {
		t.Fatal(err)
	}
	serve("GET", 404)
}

func TestPublishedConcurrencyAndCancel(t *testing.T) {
	p := NewPublisher()
	started := make(chan struct{}, publicTransfers)
	release := make(chan struct{})
	var wg sync.WaitGroup
	h := p.bounded(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
	})
	for i := 0; i < publicTransfers; i++ {
		wg.Go(func() { h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil)) })
	}
	for i := 0; i < publicTransfers; i++ {
		<-started
	}
	// Both public URL namespaces share the same controller-wide budget.
	for _, handler := range []http.Handler{p.ReadOnly(t.TempDir()), p.Cached(nil)} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("HEAD", "/dev/SHA256SUMS", nil))
		if w.Code != 503 || w.Header().Get("Retry-After") == "" {
			t.Errorf("did not limit concurrent transfers: %d", w.Code)
		}
	}
	close(release)
	wg.Wait()
	if len(p.downloads) != 0 {
		t.Fatal("leaked transfer slots")
	}
	if got := len(p.hashers); got != 2 {
		t.Fatalf("hash concurrency=%d", got)
	}
	want := hash([]byte("test"))
	lane := &p.hashers[int(want[0])%len(p.hashers)]
	lane.gate <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if p.verified(ctx, nil, 2<<20, want) {
		t.Fatal("cancelled request verified")
	}
	<-lane.gate
}

func TestPublishedProofExpiresAndStaysBounded(t *testing.T) {
	p, h, path, expected := publicFixture(t)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	stamp, ok := descriptorStamp(f)
	if !ok {
		t.Skip("filesystem has no reliable change timestamp")
	}
	lane := &p.hashers[int(expected[0])%len(p.hashers)]
	proof := publicationProof{stamp, expected}
	lane.proofs[proof] = time.Now().Add(-time.Second)
	for i := 1; i < maxProofsPerWorker; i++ {
		lane.proofs[publicationProof{stamp, fmt.Sprint(i)}] = time.Now().Add(time.Minute)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/dev/"+filepath.Base(path), nil)
	r.Header.Set("Range", "bytes=0-3")
	h.ServeHTTP(w, r)
	if w.Code != 206 || !time.Now().Before(lane.proofs[proof]) || len(lane.proofs) != 1 {
		t.Fatal("stale or unbounded proof cache")
	}
}

func BenchmarkPublicRange(b *testing.B) {
	for _, mode := range []string{"fresh", "reused"} {
		b.Run(mode, func(b *testing.B) {
			p, h, path, _ := publicFixture(b)
			run := func() {
				w := httptest.NewRecorder()
				r := httptest.NewRequest("GET", "/dev/"+filepath.Base(path), nil)
				r.Header.Set("Range", "bytes=0-1023")
				h.ServeHTTP(w, r)
				if w.Code != 206 || w.Body.Len() != 1024 {
					b.Fatal(w.Code)
				}
			}
			run()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if mode == "fresh" {
					for j := range p.hashers {
						clear(p.hashers[j].proofs)
					}
				}
				run()
			}
		})
	}
}
