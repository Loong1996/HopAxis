package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/control"
)

func secret(cmd string, fs *flag.FlagSet, args []string) error {
	role := "node"
	help := "从标准输入读取一次性登记令牌"
	if cmd == "passwd" {
		role = "controller"
		help = "从标准输入读取新密码，控制器必须停止"
	}
	dir := fs.String("data", env("DATA", "data/"+role), "持久目录")
	fs.Usage = func() { fmt.Fprintln(fs.Output(), help); fs.PrintDefaults() }
	if e := parse(fs, args); e != nil {
		return e
	}
	raw, e := io.ReadAll(io.LimitReader(os.Stdin, 1025))
	if e != nil {
		return e
	}
	v := strings.TrimRight(string(raw), "\r\n")
	if len(raw) > 1024 || len(v) == 0 || strings.ContainsAny(v, "\r\n\x00") {
		return errors.New("请通过标准输入提供一行有效凭据")
	}
	if cmd == "passwd" {
		if e = control.ChangePassword(*dir, v); e != nil {
			return e
		}
		fmt.Println("密码已更新。原始密码文件不再有效，请另行妥善保管新密码。")
		return nil
	}
	if len(v) < 20 || len(v) > 128 || strings.ContainsAny(v, " \t") {
		return errors.New("令牌格式不正确")
	}
	if err := os.MkdirAll(*dir, 0700); err != nil {
		return err
	}
	f, e := os.CreateTemp(*dir, ".token-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.WriteString(v + "\n")
	closeErr := f.Close()
	if e != nil || closeErr != nil {
		return errors.Join(e, closeErr)
	}
	return os.Rename(f.Name(), filepath.Join(*dir, "enrollment-token"))
}
