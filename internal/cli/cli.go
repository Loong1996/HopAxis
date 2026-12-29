// Package cli binds the two independent roles and offline maintenance commands.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Loong1996/HopAxis/v2/internal/control"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/migration"
	"github.com/Loong1996/HopAxis/v2/internal/node"
)

func env(key, def string) string {
	if v := os.Getenv("HOPAXIS_" + key); v != "" {
		return v
	}
	return def
}
func Run(ctx context.Context, version string, args []string) error {
	if len(args) == 0 {
		args = []string{"help"}
	}
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet("hopaxis "+cmd, flag.ContinueOnError)
	switch cmd {
	case "version", "--version", "-v":
		fmt.Println(version)
		return nil
	case "help", "--help", "-h":
		fmt.Println(`HopAxis · 多入口与多跳转发管理
  hopaxis controller   启动 HTTPS 管理面板和控制器
  hopaxis node         连接控制器并执行本机转发
  hopaxis admin        读取状态、预览、提交目录或备份
  hopaxis token        从标准输入保存 Node 的首次登记令牌
  hopaxis passwd       离线更新管理员密码，标准输入读取新密码
  hopaxis restore      将控制器备份恢复至新目录
  hopaxis migrate      只读转换 realmctl 数据
  hopaxis version      查看版本

各命令可加 --help。管理机转发时，另起一个 Node 进程并使用独立数据目录。`)
		return nil
	case "controller":
		var o control.Options
		o.Version = version
		fs.StringVar(&o.DataDir, "data", env("DATA", "data/controller"), "控制器持久目录")
		fs.StringVar(&o.Advertise, "advertise", env("ADVERTISE", ""), "对外管理地址 https://域名:端口，默认使用当前访问地址")
		fs.StringVar(&o.CertFile, "tls-cert", env("TLS_CERT", ""), "自有 PEM 证书链")
		fs.StringVar(&o.KeyFile, "tls-key", env("TLS_KEY", ""), "自有 PEM 私钥")
		addr := fs.String("listen", env("LISTEN", "127.0.0.1:9810"), "管理 HTTPS 监听")
		pwd := fs.String("password-file", env("ADMIN_PASSWORD_FILE", ""), "首次启动的管理员密码文件，未指定时自动生成")
		if err := parse(fs, args); err != nil {
			return err
		}
		o.Advertise = strings.TrimSuffix(o.Advertise, "/")
		if err := os.MkdirAll(o.DataDir, 0700); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(o.DataDir, "controller.db")); errors.Is(err, os.ErrNotExist) || *pwd != "" || env("ADMIN_PASSWORD", "") != "" {
			pass, e := initialPassword(o.DataDir, *pwd)
			if e != nil {
				return e
			}
			o.Password = pass
		} else if err == nil {
			if secret, e := readSecret(filepath.Join(o.DataDir, "admin-password")); e == nil {
				o.Password = secret
			}
		}
		ctl, err := control.Open(o)
		if err != nil {
			return err
		}
		defer ctl.Close()
		listener, e := net.Listen("tcp", *addr)
		if e != nil {
			return e
		}
		srv := &http.Server{Handler: ctl.Handler(), TLSConfig: ctl.TLSConfig(), ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 45 * time.Second, IdleTimeout: 75 * time.Second, WriteTimeout: 2 * time.Minute, MaxHeaderBytes: 32768}
		closed := make(chan error, 1)
		go func() { closed <- srv.ServeTLS(listener, "", "") }()
		log.Printf("HopAxis %s Controller https://%s  公钥指纹 %s", version, listener.Addr(), ctl.Fingerprint())
		select {
		case <-ctx.Done():
			stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return srv.Shutdown(stop)
		case err := <-closed:
			return err
		}
	case "node":
		var o node.Options
		o.Version = version
		fs.StringVar(&o.ID, "id", env("NODE_ID", ""), "控制器中登记的节点 ID")
		fs.StringVar(&o.Controller, "controller", env("CONTROLLER", ""), "管理地址 https://主机:端口")
		fs.StringVar(&o.Fingerprint, "fingerprint", env("FINGERPRINT", ""), "经可信通道核对的控制器公钥指纹")
		fs.StringVar(&o.TokenFile, "token-file", env("TOKEN_FILE", ""), "一次性登记文件，仅首次接入读取")
		fs.StringVar(&o.Driver.DataDir, "data", env("DATA", "data/node"), "本机独立持久目录")
		fs.StringVar(&o.Driver.RealmPath, "realm", env("REALM", ""), "Realm 程序路径")
		fs.StringVar(&o.Driver.GOSTPath, "gost", env("GOST", ""), "GOST 程序路径")
		fs.BoolVar(&o.Driver.EnableNFT, "enable-nft", env("ENABLE_NFT", "") == "1", "显式启用 Linux nftables 转发，需网络管理权限")
		if e := parse(fs, args); e != nil {
			return e
		}
		o.Controller = strings.TrimSuffix(o.Controller, "/")
		return node.Run(ctx, o)
	case "token", "passwd":
		return secret(cmd, fs, args)
	case "restore":
		from := fs.String("from", "", "可信的 HopAxis 控制器备份路径")
		dst := fs.String("data", env("DATA", "data/controller"), "新的空数据目录")
		if e := parse(fs, args); e != nil {
			return e
		}
		return control.Restore(*from, *dst)
	case "migrate":
		return migration.Run(args, os.Stdout, os.Stderr)
	case "admin":
		return admin(ctx, fs, args)
	default:
		return fmt.Errorf("未知命令 %q，请运行 hopaxis help", cmd)
	}
}
func parse(fs *flag.FlagSet, args []string) error {
	if e := fs.Parse(args); e != nil {
		return e
	}
	if fs.NArg() != 0 {
		return errors.New("命令参数无效，请使用 --help")
	}
	return nil
}
func readSecret(path string) (string, error) {
	b, e := os.ReadFile(path)
	return strings.TrimRight(string(b), "\r\n"), e
}
func initialPassword(dir, path string) (string, error) {
	if path != "" {
		return readSecret(path)
	}
	if v := env("ADMIN_PASSWORD", ""); v != "" {
		return v, nil
	}
	name := filepath.Join(dir, "admin-password")
	pwd := identity.Random()
	f, e := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(e, os.ErrExist) {
		return readSecret(name)
	}
	if e != nil {
		return "", e
	}
	if _, e = f.WriteString(pwd + "\n"); e != nil {
		f.Close()
		return "", e
	}
	if e = f.Close(); e != nil {
		return "", e
	}
	log.Printf("管理员初始密码已写入 %s，请妥善保存", name)
	return pwd, nil
}
