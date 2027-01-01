//go:build !hopaxis_lite

package cli

import (
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Loong1996/HopAxis/v2/internal/node"
	"github.com/Loong1996/HopAxis/v2/internal/nodegrant"
	"github.com/Loong1996/HopAxis/v2/internal/spec"
	"github.com/Loong1996/HopAxis/v2/internal/updater"
)

func runWorker(ctx context.Context, version string, cmd string, fs *flag.FlagSet, args []string) error {
	if cmd == "bbr-host" {
		var host node.BBRHostOptions
		fs.StringVar(&host.Mode, "mode", "native", "部署类型 native 或 docker")
		fs.StringVar(&host.ID, "id", "", "本机授权的节点 ID")
		fs.StringVar(&host.Fingerprint, "fingerprint", "", "本机固定的控制器公钥 SHA-256 指纹")
		fs.BoolVar(&host.Network, "network", false, "同时接收本节点经签名的入站和转发规则")
		fs.BoolVar(&host.ShareSocket, "share-socket", false, "同时在 /run/hopaxis-bbr 提供本机套接字，供独立网络容器只读挂载")
		check := fs.Bool("check", false, "等待服务就绪并核对本机通道，不写入网络参数")
		config := fs.Bool("from-config", false, "从本机受管配置读取绑定与开关")
		if e := parse(fs, args); e != nil {
			return e
		}
		if *config {
			if host.ID != "" || host.Fingerprint != "" {
				return errors.New("绑定配置不能与参数混用")
			}
			if e := host.LoadBinding(); e != nil {
				return e
			}
		}
		if *check {
			return node.WaitBBRHost(ctx, host)
		}
		return node.RunBBRHost(ctx, host)
	}
	if cmd == "node-status" {
		return localNodeStatus(fs, args)
	}
	var o node.Options
	o.LocalStatus = true
	fs.StringVar(&o.UpdateBridge, "update-bridge", env("UPDATE_BRIDGE", ""), "本机受管容器更新目录")
	o.Version = version
	fs.BoolVar(&o.AllowManagementRelays, "allow-management-relays", nodegrant.Enabled(nodegrant.Relays), "允许面板单独批准本机成为管理中继前置")
	fs.BoolVar(&o.AllowKernels, "allow-kernels", nodegrant.Enabled(nodegrant.Kernels), "允许面板管理可信清单内的外置内核，可用 kernel-actions 缩小范围")
	fs.StringVar(&o.KernelActions, "kernel-actions", env("KERNEL_ACTIONS", ""), "限定外置内核管理操作，按逗号分隔 install,upgrade,remove")
	fs.StringVar(&o.KernelManifest, "kernel-manifest", env("KERNEL_MANIFEST", ""), "本机独立核对的外置内核发布清单 SHA-256")
	fs.BoolVar(&o.Updates, "allow-updates", nodegrant.Enabled(nodegrant.Updates), "允许面板请求 Linux 正式版节点升级与回滚")
	fs.StringVar(&o.PackageDir, "package-dir", env("PACKAGE_DIR", ""), "仅使用本机受信发布目录中的离线程序与校验清单")
	fs.StringVar(&o.ProxyFile, "proxy-file", env("PROXY_FILE", ""), "初次接入的管理代理地址文件")
	fs.StringVar(&o.ID, "id", env("NODE_ID", ""), "控制器中登记的节点 ID")
	fs.StringVar(&o.Controller, "controller", env("CONTROLLER", ""), "管理地址 https://主机:端口 或已批准的 tcp:// 中继地址")
	fs.BoolVar(&o.NoConnectionAudit, "no-connection-audit", env("NO_CONNECTION_AUDIT", "") == "1", "本机拒绝连接审计采集和上报")
	fs.StringVar(&o.ManagementAddress, "management-address", env("MANAGEMENT_ADDRESS", ""), "专属加密通道 tcp://、http:// 或 https:// 节点管理地址")
	fs.StringVar(&o.ManagementMode, "management-mode", env("MANAGEMENT_MODE", ""), "节点管理方式 auto、direct 或 wss，未指定时沿用本机接入设置")
	fs.StringVar(&o.ManagementCA, "management-ca", env("MANAGEMENT_CA", ""), "额外受信的 HTTPS 反代 CA 公共证书路径")
	fs.StringVar(&o.Fingerprint, "fingerprint", env("FINGERPRINT", ""), "经可信通道核对的控制器公钥指纹")
	fs.StringVar(&o.Announce, "announce-address", env("ANNOUNCE_ADDRESS", ""), "使用批量发现密钥时向控制器登记的业务地址")
	fs.StringVar(&o.DisplayName, "name", env("NODE_NAME", ""), "发现模式的显示名称")
	fs.StringVar(&o.TokenFile, "token-file", env("TOKEN_FILE", ""), "一次性登记文件，仅首次接入读取")
	fs.StringVar(&o.Driver.DataDir, "data", env("DATA", "data/node"), "本机独立持久目录")
	fs.StringVar(&o.Driver.RealmPath, "realm", env("REALM", ""), "Realm 程序路径")
	fs.StringVar(&o.Driver.GOSTPath, "gost", env("GOST", ""), "GOST 程序路径")
	fs.BoolVar(&o.Driver.EnableIPTables, "enable-iptables", nodegrant.Enabled(nodegrant.IPTables), "允许按需使用 Linux iptables 转发")
	fs.BoolVar(&o.Driver.EnableNFT, "enable-nft", nodegrant.Enabled(nodegrant.NFT), "允许按需使用 Linux nftables 转发")
	if e := parse(fs, args); e != nil {
		return e
	}
	o.Controller = strings.TrimSuffix(o.Controller, "/")
	// A local opt-out also overrides an installer-supplied subset.
	if !o.AllowKernels {
		o.KernelActions = ""
	} else if o.KernelManifest == "" {
		o.KernelManifest = env("SUMS_SHA256", "")
	}
	if err := nodeUpdates(fs, &o); err != nil {
		return err
	}
	if o.Updates && !updater.Managed() {
		return updater.Supervise(ctx, o.Driver.DataDir, append([]string{"node"}, args...))
	}
	return node.Run(ctx, o)
}

func nodeUpdates(fs *flag.FlagSet, o *node.Options) error {
	o.UpdateAllowed = o.Updates
	_, explicit := os.LookupEnv(nodegrant.Updates)
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "allow-updates" {
			explicit = true
		}
	})
	if o.UpdateBridge != "" {
		if !filepath.IsAbs(o.UpdateBridge) || explicit && o.Updates {
			return errors.New("容器更新目录须为绝对路径，不能同时启用程序自升级")
		}
		if !o.Updates {
			o.UpdateBridge = ""
		}
		o.Updates = false
	} else if !explicit && (runtime.GOOS != "linux" || !spec.ValidVersion(o.Version)) {
		o.Updates = false
	}
	return nil
}

const workerCommands = `  hopaxis node         连接控制器并执行本机转发
  hopaxis node-status  在本机核实认证心跳与驱动，首次登记可从标准输入重试
  hopaxis bbr-host     仅在 Linux 宿主机接收已签名的 BBR 参数任务
`
const workerNote = "管理机转发时，另起一个 Node 进程并使用独立数据目录。"
