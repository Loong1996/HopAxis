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
	"github.com/Loong1996/HopAxis/v2/internal/nodechannel"
)

func localNodeStatus(fs *flag.FlagSet, args []string) error {
	var r node.LocalCheck
	fs.StringVar(&r.Rebind, "rejoin", "", "在原机授权新面板地址，令牌仅从标准输入读取，保留原有转发")
	expected := fs.String("expected-key", "", "仅限原机恢复时核对控制器已绑定的节点公钥摘要")
	pending := fs.Bool("pending-key", false, "只读核对尚无证书或业务的原机身份，输出公钥摘要")
	folder := fs.String("data", env("DATA", "data/node"), "本机 Node 的数据目录")
	fs.StringVar(&r.ID, "id", env("NODE_ID", ""), "核对已运行的节点 ID")
	fs.StringVar(&r.Fingerprint, "fingerprint", env("FINGERPRINT", ""), "核对已绑定的控制器公钥指纹")
	fs.StringVar(&r.Version, "version", "", "要求正在运行的程序版本")
	fs.Int64Var(&r.Since, "since", 0, "仅接受指定 Unix 秒数之后的心跳")
	fs.BoolVar(&r.Drivers, "drivers", false, "同时核实外置 Realm 和 GOST 已由 Node 上报")
	fs.BoolVar(&r.Diagnose, "diagnose", false, "显示固定的接入故障类别，不返回请求内容")
	fs.BoolVar(&r.Claim, "retry-claim", false, "仅从私有管道交付本机临时续办资料")
	retry := fs.Bool("retry-token", false, "从标准输入读取一次性凭据，只向尚未登记的本机 Node 重试")
	if e := parse(fs, args); e != nil {
		return e
	}
	if *folder == "" || r.ID == "" || len(r.Fingerprint) != 64 || r.Since < 0 {
		return errors.New("请指定数据目录、节点 ID 和控制器公钥指纹")
	}
	if r.Rebind != "" && (*pending || *retry || r.Claim || *expected != "") {
		return errors.New("重新接入不能混用其他操作")
	}
	if *expected != "" && (!*pending || len(*expected) != 64) {
		return errors.New("节点公钥摘要仅用于原机核验")
	}
	if *pending {
		if *retry || r.Claim || r.Diagnose || r.Since != 0 || r.Drivers || r.Version != "" {
			return errors.New("原机身份检查不能混用其他操作")
		}
		key, e := node.RecoveryIdentity(*folder, r.ID, r.Fingerprint, *expected)
		if e != nil {
			return e
		}
		fmt.Println(key)
		return nil
	}
	if *retry || r.Claim || r.Rebind != "" {
		st, err := os.Stdin.Stat()
		if err != nil || st.Mode()&os.ModeCharDevice != 0 {
			return errors.New("请通过私有文件重定向或管道重试，不接受终端明文")
		}
		limit := 160
		if r.Claim {
			if *retry || st.Mode()&os.ModeNamedPipe == 0 {
				return errors.New("接入续办只接受专用管道")
			}
			limit = nodechannel.MaxLease + 2
		}
		b, err := io.ReadAll(io.LimitReader(os.Stdin, int64(limit)))
		defer clear(b)
		if err != nil || len(b) == limit {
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
