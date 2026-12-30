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
	"github.com/Loong1996/HopAxis/v2/internal/distribution"
	"github.com/Loong1996/HopAxis/v2/internal/identity"
	"github.com/Loong1996/HopAxis/v2/internal/migration"
	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/persist"
	"github.com/Loong1996/HopAxis/v2/internal/persist/backends"
	"github.com/Loong1996/HopAxis/v2/internal/updatecenter"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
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
	case "update-host":
		return dockerUpdateHost(ctx, fs, args)
	case "mirror":
		return distribution.Run(ctx, args, os.Stdout)
	case "version", "--version", "-v":
		fmt.Println(version)
		return nil
	case "help", "--help", "-h":
		fmt.Println(`HopAxis · 多入口与多跳转发管理
  hopaxis mirror       校验、签名并分发国内镜像
  hopaxis update-host  仅在宿主机监管一个明确授权的 Compose 服务
  hopaxis controller   启动 HTTPS 管理面板和控制器
  hopaxis node         连接控制器并执行本机转发
  hopaxis node-status  在本机核实认证心跳与驱动，首次登记可从标准输入重试
  hopaxis handoff      在线迁移与受控交接
  hopaxis database     外部数据库加密快照与迁移
  hopaxis admin        读取状态、预览、提交目录或备份
  hopaxis token        从标准输入保存 Node 的首次登记令牌
  hopaxis passwd       离线更新管理员密码，标准输入读取新密码
  hopaxis restore      将控制器备份恢复至新目录
  hopaxis migrate      只读转换 realmctl 数据
  hopaxis merge        核对并增量合并到已有面板（默认仅预览）
  hopaxis version      查看版本

各命令可加 --help。管理机转发时，另起一个 Node 进程并使用独立数据目录。`)
		return nil
	case "controller":
		var o control.Options
		updates := fs.Bool("allow-updates", env("ALLOW_UPDATES", "") == "1", "允许更新中心监督 Linux 原生控制器升级与回滚")
		fs.StringVar(&o.UpdateBridge, "update-bridge", env("UPDATE_BRIDGE", ""), "与本机 Docker 更新服务通信的专用目录")
		fs.StringVar(&o.UpdateDir, "package-dir", env("PACKAGE_DIR", ""), "仅从本机受信版本目录检查与升级")
		fs.StringVar(&o.SSHTargets, "ssh-targets", env("SSH_TARGETS", ""), "授权 SSH 安装的本机主机和主机指纹清单绝对路径，不含登录凭据（默认关闭）")
		fs.StringVar(&o.NodePackageDir, "node-package-dir", env("NODE_PACKAGE_DIR", ""), "仅用于已核验安装包的独立可写缓存绝对目录")
		fs.StringVar(&o.NodePackageSources, "node-package-sources", env("NODE_PACKAGE_SOURCES", env("MIRRORS", "")), "允许控制器获取节点安装包的 HTTPS 镜像根目录")
		fs.BoolVar(&o.AllowOfficialPackages, "allow-official-packages", env("ALLOW_OFFICIAL_PACKAGES", "") == "1", "允许管理员按需从官方站点获取正式安装包")
		fs.StringVar(&o.ReleaseDir, "release-dir", env("RELEASE_DIR", ""), "公开分发目录的绝对路径（默认关闭，仅用于 mirror prepare 产物）")
		fs.StringVar(&o.Profile, "profile", env("PROFILE", "light"), "全新控制器的初始模式 light 或 full，已有数据库保持已保存的应用设置")
		o.Version = version
		fs.StringVar(&o.DataDir, "data", env("DATA", "data/controller"), "控制器持久目录")
		fs.StringVar(&o.Advertise, "advertise", env("ADVERTISE", ""), "对外管理地址 https://域名:端口，默认使用当前访问地址")
		fs.StringVar(&o.CertFile, "tls-cert", env("TLS_CERT", ""), "自有 PEM 证书链")
		fs.StringVar(&o.KeyFile, "tls-key", env("TLS_KEY", ""), "自有 PEM 私钥")
		addr := fs.String("listen", env("LISTEN", "127.0.0.1:9810"), "管理 HTTPS 监听")
		pwd := fs.String("password-file", env("ADMIN_PASSWORD_FILE", ""), "首次启动管理员密码文件，仅 SQLite 会自动生成")
		if err := parse(fs, args); err != nil {
			return err
		}
		if *updates && o.UpdateBridge != "" {
			return errors.New("请只选择原生自升级或容器更新服务中的一种")
		}
		if *updates {
			if !updatecenter.ControllerChild() {
				return updatecenter.Supervise(ctx, o.DataDir, version, o.UpdateDir, append([]string{"controller"}, args...))
			}
			abs, err := filepath.Abs(o.DataDir)
			if err != nil {
				return err
			}
			o.UpdateBridge = updatecenter.NativeBridge(abs)
		}
		if o.UpdateBridge != "" && !filepath.IsAbs(o.UpdateBridge) || o.UpdateDir != "" && !filepath.IsAbs(o.UpdateDir) {
			return errors.New("更新服务目录和版本目录须为绝对路径")
		}
		o.Advertise = strings.TrimSuffix(o.Advertise, "/")
		if err := os.MkdirAll(o.DataDir, 0700); err != nil {
			return err
		}
		external := persist.ExternalController(o.DataDir)
		_, statErr := os.Stat(filepath.Join(o.DataDir, "controller.db"))
		if (!external && errors.Is(statErr, os.ErrNotExist)) || *pwd != "" || env("ADMIN_PASSWORD", "") != "" {
			pass, e := initialPassword(o.DataDir, *pwd)
			if e != nil {
				return e
			}
			o.Password = pass
		} else if !external && statErr == nil {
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
		srv.RegisterOnShutdown(ctl.CloseManagementEvents)
		closed := make(chan error, 1)
		go func() { closed <- srv.ServeTLS(listener, "", "") }()
		if o.UpdateBridge != "" {
			defer watchController(ctx, ctl, listener.Addr())()
		}
		log.Printf("HopAxis %s Controller https://%s  公钥指纹 %s", version, listener.Addr(), ctl.Fingerprint())
		select {
		case <-ctx.Done():
			stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			return srv.Shutdown(stop)
		case err := <-closed:
			return err
		}
	case "node-status":
		return localNodeStatus(fs, args)
	case "node":
		var o node.Options
		o.LocalStatus = true
		fs.StringVar(&o.UpdateBridge, "update-bridge", env("UPDATE_BRIDGE", ""), "本机受管容器更新目录")
		o.Version = version
		fs.BoolVar(&o.AllowManagementRelays, "allow-management-relays", env("ALLOW_MANAGEMENT_RELAYS", "") == "1", "允许本机作为其他已授权节点的控制器管理中继")
		fs.BoolVar(&o.AllowKernels, "allow-kernels", env("ALLOW_KERNELS", "") == "1", "允许管理授权清单中的外置内核，默认只检测")
		fs.StringVar(&o.KernelActions, "kernel-actions", env("KERNEL_ACTIONS", ""), "限定外置内核管理操作，按逗号分隔 install,upgrade,remove")
		fs.StringVar(&o.KernelManifest, "kernel-manifest", env("KERNEL_MANIFEST", ""), "本机独立核对的外置内核发布清单 SHA-256")
		fs.BoolVar(&o.Updates, "allow-updates", env("ALLOW_UPDATES", "") == "1", "显式允许控制器请求已发布的 HopAxis 升级")
		fs.StringVar(&o.PackageDir, "package-dir", env("PACKAGE_DIR", ""), "仅使用本机受信发布目录中的离线程序与校验清单")
		fs.StringVar(&o.ProxyFile, "proxy-file", env("PROXY_FILE", ""), "初次接入的管理代理地址文件")
		fs.StringVar(&o.ID, "id", env("NODE_ID", ""), "控制器中登记的节点 ID")
		fs.StringVar(&o.Controller, "controller", env("CONTROLLER", ""), "管理地址 https://主机:端口")
		fs.StringVar(&o.Fingerprint, "fingerprint", env("FINGERPRINT", ""), "经可信通道核对的控制器公钥指纹")
		fs.StringVar(&o.Announce, "announce-address", env("ANNOUNCE_ADDRESS", ""), "使用批量发现密钥时向控制器登记的业务地址")
		fs.StringVar(&o.DisplayName, "name", env("NODE_NAME", ""), "发现模式的显示名称")
		fs.StringVar(&o.TokenFile, "token-file", env("TOKEN_FILE", ""), "一次性登记文件，仅首次接入读取")
		fs.StringVar(&o.Driver.DataDir, "data", env("DATA", "data/node"), "本机独立持久目录")
		fs.StringVar(&o.Driver.RealmPath, "realm", env("REALM", ""), "Realm 程序路径")
		fs.StringVar(&o.Driver.GOSTPath, "gost", env("GOST", ""), "GOST 程序路径")
		fs.BoolVar(&o.Driver.EnableIPTables, "enable-iptables", env("ENABLE_IPTABLES", "") == "1", "显式允许 Linux iptables 转发")
		fs.BoolVar(&o.Driver.EnableNFT, "enable-nft", env("ENABLE_NFT", "") == "1", "显式启用 Linux nftables 转发，需网络管理权限")
		if e := parse(fs, args); e != nil {
			return e
		}
		o.Controller = strings.TrimSuffix(o.Controller, "/")
		if o.UpdateBridge != "" && (o.Updates || !filepath.IsAbs(o.UpdateBridge)) {
			return errors.New("容器更新目录须为绝对路径，不能同时启用原生自升级")
		}
		if o.Updates && !updater.Managed() {
			return updater.Supervise(ctx, o.Driver.DataDir, append([]string{"node"}, args...))
		}
		return node.Run(ctx, o)
	case "token", "passwd":
		return secret(cmd, fs, args)
	case "merge":
		return merge(ctx, fs, args)
	case "restore":
		if len(args) > 0 && args[0] == "--merge" {
			return merge(ctx, fs, args[1:])
		}
		secretFile := fs.String("passphrase-file", "", "age 备份解密口令文件")
		from := fs.String("from", "", "可信的 HopAxis 控制器备份路径")
		dst := fs.String("data", env("DATA", "data/controller"), "新的空数据目录")
		if e := parse(fs, args); e != nil {
			return e
		}
		if persist.ExternalController(*dst) {
			return errors.New("restore 仅用于 SQLite 空目录，外部主库请用 MySQL 或 PostgreSQL 原生工具恢复")
		}
		if *secretFile != "" {
			key, e := readSecret(*secretFile)
			if e != nil || key == "" {
				return errors.New("请检查解密口令文件")
			}
			return control.RestoreProtected(*from, *dst, key)
		}
		return control.Restore(*from, *dst)
	case "migrate":
		if len(args) > 0 && args[0] == "--merge" {
			return merge(ctx, fs, append([]string{"--format", "catalog"}, args[1:]...))
		}
		return migration.Run(args, os.Stdout, os.Stderr)
	case "handoff":
		return handoff(ctx, fs, args)
	case "database":
		return backends.Run(ctx, args, os.Stdout, os.Stderr, control.RestoreProtected)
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
