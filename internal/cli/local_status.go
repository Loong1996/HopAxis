//go:build !hopaxis_lite

package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/node"
)

func localNodeStatus(fs *flag.FlagSet, args []string) error {
	var r node.LocalCheck
	folder := fs.String("data", env("DATA", "data/node"), "本机 Node 的数据目录")
	fs.StringVar(&r.ID, "id", env("NODE_ID", ""), "核对已运行的节点 ID")
	fs.StringVar(&r.Fingerprint, "fingerprint", env("FINGERPRINT", ""), "核对已绑定的控制器公钥指纹")
	fs.StringVar(&r.Version, "version", "", "要求正在运行的程序版本")
	fs.Int64Var(&r.Since, "since", 0, "仅接受指定 Unix 秒数之后的心跳")
	fs.BoolVar(&r.Drivers, "drivers", false, "同时核实外置 Realm 和 GOST 已由 Node 上报")
	retry := fs.Bool("retry-token", false, "从标准输入读取一次性凭据，只向尚未登记的本机 Node 重试")
	if e := parse(fs, args); e != nil {
		return e
	}
	if *folder == "" || r.ID == "" || len(r.Fingerprint) != 64 || r.Since < 0 {
		return errors.New("请指定数据目录、节点 ID 和控制器公钥指纹")
	}
	if *retry {
		st, err := os.Stdin.Stat()
		if err != nil || st.Mode()&os.ModeCharDevice != 0 {
			return errors.New("请通过私有文件重定向或管道重试，不接受终端明文")
		}
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 160))
		defer clear(b)
		if err != nil || len(b) == 160 {
			return errors.New("无效的登记凭据")
		}
		r.Retry = strings.TrimRight(string(b), "\r\n")
		if r.Retry == "" {
			return errors.New("缺少新的登记凭据")
		}
	}
	phase, err := node.CheckLocal(*folder, r)
	fmt.Println(phase)
	return err
}
