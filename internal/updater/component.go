package updater

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/spec"
)

// The caller verifies the uncompressed executable against the immutable
// pin in the running controller. Nothing in an HTTP request selects a URL.
var componentName = regexp.MustCompile(`^hopaxis-module-(dns|notifications|assistant)-linux-(amd64|arm64|armv7)\.gz$`)

func FetchComponent(ctx context.Context, version, file string, official bool, consume func(io.Reader) error) error {
	if !componentName.MatchString(file) || !spec.ValidVersion(version) {
		return errors.New("原生组件版本或名称无效")
	}
	only := os.Getenv("HOPAXIS_MIRROR_ONLY")
	if only != "" && only != "0" && only != "1" {
		return errors.New("HOPAXIS_MIRROR_ONLY 只接受 0 或 1")
	}
	allow := official && only != "1" && (os.Getenv("HOPAXIS_MIRRORS") == "" || only == "0")
	mirrors, e := mirrorBases(!allow)
	if e != nil {
		return e
	}
	if len(mirrors) > 16 {
		return errors.New("原生组件最多使用 16 个镜像")
	}
	tr, e := updateTransport("system")
	if e != nil {
		return e
	}
	defer tr.CloseIdleConnections()
	if allow {
		mirrors = append(mirrors, origin)
	}
	for i, base := range mirrors {
		attempt, cancel := context.WithTimeout(ctx, 18*time.Second)
		stream, e := remoteSource(tr, base, version, allow && i == len(mirrors)-1)(attempt, file)
		if e == nil {
			e = consume(stream)
			stream.Close()
		}
		cancel()
		if e == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return errors.New("无法取得已核验的原生组件，请检查版本、镜像和摘要")
}
