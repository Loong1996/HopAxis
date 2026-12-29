package backends

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const usage = `hopaxis database <操作> --backend mysql|postgres --dsn-file 文件 [选项]
  backup  --data 控制器目录 --passphrase-file 口令文件
  list    [--limit 50]
  verify  --id 完整快照ID
  copy    --id 完整快照ID --target-backend mysql|postgres --target-dsn-file 文件
  restore --id 完整快照ID --data 新的空目录 --passphrase-file 口令文件

此命令处理 SQLite 控制器快照。外部运行主库请使用原生备份与恢复工具。各操作支持 --timeout 15m。`

func secret(name string) (string, error) {
	if name == "" {
		return "", errors.New("未指定文件")
	}
	b, err := os.ReadFile(name)
	if err != nil {
		return "", err
	}
	value := strings.TrimRight(string(b), "\r\n")
	if value == "" {
		return "", errors.New("文件为空")
	}
	return value, nil
}

func openArchive(ctx context.Context, backend, file string) (*archive, error) {
	dsn, err := secret(file)
	if err != nil {
		return nil, fmt.Errorf("读取数据库 DSN 文件: %w", err)
	}
	return connect(ctx, backend, dsn)
}

// Run is the database subcommand. Inject control.RestoreProtected so that the
// existing controller checks and no-overwrite rules apply without a dependency
// from the storage package on the controller.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer, restore func(from, dir, passphrase string) error) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_, err := fmt.Fprintln(stdout, usage)
		return err
	}
	action := args[0]
	fs := flag.NewFlagSet("hopaxis database "+action, flag.ContinueOnError)
	fs.SetOutput(stderr)
	backend := fs.String("backend", "", "mysql 或 postgres")
	dsn := fs.String("dsn-file", "", "数据库 DSN 文件")
	timeout := fs.Duration("timeout", 15*time.Minute, "数据库操作超时")
	var id, data, passFile, target, targetDSN string
	var limit int
	switch action {
	case "backup", "restore":
		fs.StringVar(&data, "data", "", "控制器数据目录，恢复时须为空")
		fs.StringVar(&passFile, "passphrase-file", "", "独立 age 口令文件（16 至 1024 字节）")
	case "list":
		fs.IntVar(&limit, "limit", 50, "最近快照数量（1 至 1000）")
	case "copy":
		fs.StringVar(&target, "target-backend", "", "目标数据库类型")
		fs.StringVar(&targetDSN, "target-dsn-file", "", "目标数据库 DSN 文件")
	case "verify":
	default:
		return errors.New("未知操作，请运行 hopaxis database --help")
	}
	needsID := action != "list" && action != "backup"
	if needsID {
		fs.StringVar(&id, "id", "", "快照 ID（完整小写 SHA-256）")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *timeout <= 0 || (action == "list" && (limit < 1 || limit > 1000)) {
		return errors.New("命令参数无效，请使用 --help")
	}
	if needsID && !validID.MatchString(id) {
		return errors.New("请用 --id 指定完整的快照 ID")
	}
	var password string
	if action == "backup" || action == "restore" {
		if os.Getenv("HOPAXIS_DB_DRIVER") != "" || os.Getenv("HOPAXIS_DB_DSN_FILE") != "" {
			return errors.New("外部运行主库请使用数据库原生备份与恢复工具")
		}
		if data == "" {
			return errors.New("请用 --data 显式指定控制器目录")
		}
		key, err := secret(passFile)
		if err != nil || len(key) < 16 || len(key) > 1024 {
			return errors.New("请检查 --passphrase-file，口令须为 16 至 1024 字节")
		}
		password = key
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	a, err := openArchive(ctx, *backend, *dsn)
	if err != nil {
		return err
	}
	defer a.Close()
	out := json.NewEncoder(stdout)
	switch action {
	case "list":
		items, err := a.list(ctx, limit)
		if err != nil {
			return err
		}
		return out.Encode(items)
	case "verify":
		s, err := a.get(ctx, id, io.Discard)
		if err != nil {
			return err
		}
		return out.Encode(s)
	}
	base, err := filepath.Abs(os.TempDir())
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp(base, "hopaxis-database-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	f, err := os.CreateTemp(work, "*.age")
	if err != nil {
		return err
	}
	defer f.Close()
	var s snapshot
	dst := a
	if action == "backup" {
		s, err = capture(ctx, data, password, f)
	} else {
		s, err = a.get(ctx, id, f)
	}
	if err != nil {
		return err
	}
	switch action {
	case "restore":
		if err = f.Close(); err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		return restore(f.Name(), data, password)
	case "copy":
		dst, err = openArchive(ctx, target, targetDSN)
		if err != nil {
			return err
		}
		defer dst.Close()
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err = dst.put(ctx, s, f); err != nil {
		return fmt.Errorf("快照 %s 保存失败，请用 verify 核对提交结果: %w", s.ID, err)
	}
	return out.Encode(s)
}
