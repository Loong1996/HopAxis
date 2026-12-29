# OpenWrt Node 和 LuCI

适用于使用 `opkg` 的 OpenWrt 24.10 设备。请先在路由器上检查 `command -v opkg`、`opkg print-architecture`、剩余内存和 `df -h /overlay`。本构建生成 .ipk，采用 apk 包管理器的固件不能直接使用。只部署独立 Node，管理面板可运行在其他 Linux 主机上。

## 构建匹配设备的包

可直接从 [v2.1.0 发布页](https://github.com/Loong1996/HopAxis/releases/tag/v2.1.0) 下载 IPK 和校验清单。自行构建时在同版源码仓库根目录执行以下命令，需要 Go 和 Python 3。选择目标设备实际接受的架构名，ARMv7 还须确认 CPU 支持 VFPv3。不要强制忽略架构校验。

```sh
make -j3 VERSION=v2.1.0 linux
python3 -B scripts/openwrt.py --version '2.1.0-1' \
  --arch amd64=x86_64 --arch arm64=aarch64_generic \
  --arch armv7=arm_cortex-a9_vfpv3-d16
python3 -B scripts/openwrt_test.py
(cd bin/openwrt && shasum -a 256 -c SHA256SUMS)
```

可以只提供一个 `--arch`。`--bin` 指定三个 Linux 程序所在的目录，`--out` 指定包输出目录。相同程序、许可文件、源码、`SOURCE_DATE_EPOCH` 和打包工具版本生成相同内容。校验清单只包含本次生成的文件。

## 安装和登记

1. 将匹配的 Node 包和可选 LuCI 包、经可信渠道取得的校验清单放到路由器的临时目录。先核对 SHA-256。离线设备须已安装依赖，特别是 `ca-bundle`、`procd` 和 `uci`，图形设置另需 `luci-base` 和 `rpcd`。
2. 安装后默认不会启动，也不会启用开机自启。下面以 arm64 为例。重新加载 rpcd 可能使其他 LuCI 会话短暂中断。

```sh
cd /tmp
opkg install './hopaxis-node_2.1.0-1_aarch64_generic.ipk'
opkg install './luci-app-hopaxis_2.1.0-1_all.ipk'
/etc/init.d/rpcd reload
```

3. 在控制器「节点管理」保存机器，核实控制器公钥指纹，签发一次性令牌。进入 LuCI「服务 → HopAxis」，填写带端口的 HTTPS 地址、节点 ID、64 位指纹，保存并应用。也可在 `/etc/config/hopaxis` 的 `main` 小节设置 `controller`、`id` 和 `fingerprint`。变更不自动启动或重启进程。
4. 通过可信 SSH 终端运行以下命令，粘贴单行令牌后按回车，再按 Ctrl+D 结束输入。令牌不会进入 UCI、LuCI、命令行参数或服务状态。`/etc/hopaxis` 由 root 管理，组 hopaxis 只有读取及进入权限。

```sh
(
  set -e
  old=$(stty -g)
  trap 'stty "$old"' EXIT
  stty -echo
  /usr/bin/hopaxis token --data /etc/hopaxis
  chgrp hopaxis /etc/hopaxis/enrollment-token
  chmod 0640 /etc/hopaxis/enrollment-token
)
```

5. 通过 LuCI 或命令行启动。先检查控制器上报状态、节点驱动和实际业务，再决定是否开机启动。只有控制器确认 Node 已在线后才删除一次性令牌。

```sh
/etc/init.d/hopaxis check && /etc/init.d/hopaxis start
/etc/init.d/hopaxis status
logread -e hopaxis
```

```sh
rm -f /etc/hopaxis/enrollment-token
/etc/init.d/hopaxis enable
```

## 运维边界

- Node 由 `procd` 以独立的 `hopaxis` 用户运行，使用 `/etc/hopaxis/node` 作为 `--data` 持久目录。请优先使用高位端口和内置转发。程序不修改路由器防火墙，需自行核对管理出站和业务入站。默认没有内核 NAT 或更改系统网络参数的权限。
- LuCI 显示本机进程与开机状态，不能代替控制器心跳或端到端业务验证。LuCI 读写授权仅适合路由器管理员，修改控制器地址或指纹可能造成管理失联。
- SQLite 和流量历史会持续写盘。空间有限的设备建议先准备可靠持久存储并挂载到节点数据目录，确保开机挂载顺序正确，目录属主和权限为 `hopaxis:hopaxis`、`0700`。备份包含节点私钥，不要把同一份数据同时恢复到两台运行中的设备。
- 升级前先停止服务并备份目录，安装同一版本的两个包，核对设置后手动启动。服务启动命令不启用控制器远程升级。卸载时先停用再执行 `opkg remove luci-app-hopaxis hopaxis-node`，保留节点数据供核查。
- 本地验证覆盖三架构构建、包结构、服务参数、权限范围及启停命令白名单，尚未在实体 OpenWrt 上安装验收。

实现参考 OpenWrt 24.10 [包格式脚本](https://github.com/openwrt/openwrt/blob/openwrt-24.10/scripts/ipkg-build)、[服务框架](https://github.com/openwrt/openwrt/blob/openwrt-24.10/package/base-files/files/etc/rc.common)及[默认安装行为](https://github.com/openwrt/openwrt/blob/openwrt-24.10/package/base-files/files/lib/functions.sh)。
