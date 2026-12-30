package node

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/driver"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

var errKernelSource = errors.New("无法取得同版内核包，请核对本机授权、分发目录或管理连接")
var errKernelDigest = errors.New("内核清单、程序版本或安装包校验失败")

// No source is selected by a maintenance command. Either the local package
// directory supplies all artifacts or the pinned management transport does.
type kernelSource struct {
	client              http.Client
	origin, local, data string
}

// Snapshot the active route and its pinned client together on the heartbeat
// goroutine. A new task follows an authorized failover, while an in-flight
// archive cannot switch source in the middle of verification.
func (n *Node) kernelDownloadSource() kernelSource {
	s := kernelSource{local: n.o.PackageDir, data: n.o.Driver.DataDir}
	if s.local == "" && n.client != nil {
		s.origin = n.managementOrigin()
		s.client = *n.client
	}
	return s
}

func (s kernelSource) open(ctx context.Context, task spec.KernelCommand, name string) (io.ReadCloser, error) {
	if s.local != "" {
		root, err := os.OpenRoot(s.local)
		if err != nil {
			return nil, errKernelSource
		}
		defer root.Close()
		f, err := distribution.OpenNodeFile(root, task.Release, task.Manifest, name)
		if err != nil {
			return nil, errKernelSource
		}
		return f, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.origin+"/api/v2/node/kernel-packages/"+task.ID+"/"+name, nil)
	if err != nil {
		return nil, errKernelSource
	}
	s.client.Timeout = 4 * time.Minute
	s.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, errKernelSource
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength > distribution.NodeLimit(name) {
		resp.Body.Close()
		return nil, errKernelSource
	}
	return resp.Body, nil
}

func (s kernelSource) fetch(ctx context.Context, task spec.KernelCommand, name, digest string, out io.Writer) error {
	limit := distribution.NodeLimit(name)
	if limit <= 0 || !distribution.ValidDigest(digest) {
		return errKernelDigest
	}
	f, err := s.open(ctx, task, name)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(f, limit+1))
	if err != nil {
		return errKernelSource
	}
	if n == 0 || n > limit || digest != hex.EncodeToString(h.Sum(nil)) {
		return errKernelDigest
	}
	return ctx.Err()
}

func (s kernelSource) archive(ctx context.Context, task spec.KernelCommand) (*os.File, error) {
	var buf bytes.Buffer
	if err := s.fetch(ctx, task, distribution.ManifestName, task.Manifest, &buf); err != nil {
		return nil, err
	}
	release, err := distribution.ParseManifest(task.Release, task.Manifest, buf.Bytes())
	if err != nil {
		return nil, errKernelDigest
	}
	buf.Reset()
	name := distribution.DriverVersionsName
	if err = s.fetch(ctx, task, name, release.Files[name], &buf); err != nil {
		return nil, err
	}
	versions, err := distribution.VerifySmall(name, buf.Bytes(), release.Files[name])
	if err != nil {
		return nil, errKernelDigest
	}
	for _, target := range task.Targets {
		if versions[target.Driver] != target.Version || target.Version != driver.KernelVersion(target.Driver) {
			return nil, errKernelDigest
		}
	}
	f, err := os.CreateTemp(s.data, ".kernel-transfer-")
	if err != nil {
		return nil, errKernelSource
	}
	// Linux keeps the open descriptor valid. A crash leaves no partial file.
	if err = os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, errKernelSource
	}
	name = "hopaxis-drivers-linux-" + task.Arch + ".tar.gz"
	if err = s.fetch(ctx, task, name, release.Files[name], f); err != nil {
		f.Close()
		return nil, err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, errKernelSource
	}
	return f, nil
}
