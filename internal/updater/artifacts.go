package updater

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
)

func artifactPath(dir, version, name string) string {
	path := filepath.Join(dir, "hopaxis-"+version)
	if strings.HasPrefix(name, "hopaxis-docker-") {
		return path + ".tar.gz"
	}
	return path
}

// FetchRelease always derives the asset name locally. The browser cannot
// specify a URL, a path, a tag to execute, or a verification key.
func FetchRelease(ctx context.Context, dir, packages, version, arch string, docker bool) (string, error) {
	switch arch {
	case "amd64", "arm64", "armv7":
	default:
		return "", errors.New("当前架构没有 Linux 发布制品")
	}
	name := "hopaxis-linux-" + arch
	if docker {
		name = "hopaxis-docker-linux-" + arch + ".tar.gz"
	}
	if err := fetch(ctx, dir, packages, version, name, "system"); err != nil {
		return "", err
	}
	return artifactPath(dir, version, name), nil
}
