package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Loong1996/HopAxis/v2/internal/cli"
)

func TestUpdateHostArguments(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	box, home := filepath.Join(dir, "mail"), filepath.Join(dir, "state")
	if err := os.Mkdir(box, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "compose.yml")
	if err := os.WriteFile(cfg, []byte("services: {}"), 0600); err != nil {
		t.Fatal(err)
	}
	open := filepath.Join(dir, "open.yml")
	if err := os.WriteFile(open, []byte("services: {}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0620); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"controller-mix", []string{"controller", "--data", home, "--allow-updates", "--update-bridge", box}, "只选择"},
		{"controller-bridge", []string{"controller", "--data", home, "--update-bridge", "mail"}, "绝对路径"},
		{"controller-source", []string{"controller", "--data", home, "--package-dir", "source"}, "绝对路径"},
		{"controller-dev", []string{"controller", "--data", home, "--allow-updates"}, "Linux 正式版"},
		{"node-mix", []string{"node", "--data", home, "--allow-updates", "--update-bridge", box}, "同时启用"},
		{"node-bridge", []string{"node", "--data", home, "--update-bridge", "mail"}, "绝对路径"},
		{"host-role", []string{"update-host", "--service", "other"}, "只允许"},
		{"host-no-project", []string{"update-host", "--service", "node", "--file", cfg}, "Compose 项目"},
		{"host-positional", []string{"update-host", "--service", "node", "extra"}, "命令参数无效"},
		{"host-relative", []string{"update-host", "--service", "node", "--file", cfg, "--state", "rel", "--bridge", box, "--project", "unit"}, "绝对路径"},
		{"host-shared-private", []string{"update-host", "--service", "node", "--file", cfg, "--state", filepath.Join(box, "private"), "--bridge", box, "--project", "unit"}, "通信目录"},
		{"host-shared-compose", []string{"update-host", "--service", "node", "--file", filepath.Join(box, "file"), "--state", home, "--bridge", box, "--project", "unit"}, "通信目录"},
		{"host-shared-source", []string{"update-host", "--service", "node", "--file", cfg, "--state", home, "--package-dir", box, "--bridge", box, "--project", "unit"}, "通信目录"},
		{"host-config-permissions", []string{"update-host", "--service", "node", "--file", open, "--state", home, "--bridge", box, "--project", "unit"}, "部署者"},
		{"host-alias", []string{"update-host", "--service", "edge", "--role", "node", "--file", cfg, "--state", home, "--bridge", box, "--project", "unit"}, "未找到本机 Docker CLI"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := cli.Run(ctx, "dev", tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want %q got %v", tc.want, err)
			}
		})
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("state directory created")
	}
}
