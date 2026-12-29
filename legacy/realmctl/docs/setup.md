# 安装与运行参考

[返回快速开始](../README.md) · [安装选项](#一键安装) · [文件位置](#目录) · [常驻服务](#在服务器上) · [转发与来源](#转发与来源) · [防火墙](#防火墙) · [命令](#命令)

## 一键安装

适用于 Linux amd64、ARM64 和 ARMv7。通过 [GitHub Release](https://github.com/Loong1996/realmctl/releases/latest) 安装最新稳定版。默认目录为 `~/realmctl`，下载并校验程序后才替换，保留 `data/` 和已有可执行的 Realm。默认只安装程序。需要开机自启时可选下面的常驻安装方式。

```sh
curl -fsSL https://github.com/Loong1996/realmctl/releases/latest/download/install.sh | sh
cd ~/realmctl
sudo ./realmctl doctor
```

**新机同时安装核心服务和常驻面板**。以下命令需要 root 和运行中的 systemd。初始面板监听 `127.0.0.1:8686`。固定密码在终端隐藏输入，请通过 [SSH 隧道访问](console.md#把管理面板设为开机自启)。

```sh
curl -fsSL https://github.com/Loong1996/realmctl/releases/latest/download/install.sh -o install.sh
sudo env REALMCTL_HOME=/opt/realmctl REALMCTL_INSTALL_PANEL=1 sh install.sh
cd /opt/realmctl
sudo ./realmctl panel account set admin
```

**已经有 `update` 命令**时，在原程序目录备份程序和数据，执行 `sudo ./realmctl update`。从 v0.6.0 首次升级，如需镜像加速，执行 `sudo env REALMCTL_MIRROR=auto ./realmctl update`。按提示重启核心服务，重新打开面板。重启可能中断现有连接。

**使用脚本升级现有安装**时，先备份程序和 `data/`。以下命令固定到 v0.12.0。把 `install_dir` 和 `data_dir` 改为实际程序和数据目录，核对预览及备份后再执行最后一行。

```sh
curl -fsSL https://github.com/Loong1996/realmctl/releases/download/v0.12.0/install.sh -o install-v0.12.0.sh
less install-v0.12.0.sh
install_dir="$HOME/realmctl"
data_dir="$install_dir/data"
REALMCTL_HOME="$install_dir" REALMCTL_DATA="$data_dir" REALMCTL_VERSION=v0.12.0 REALMCTL_CHECK_ONLY=1 sh install-v0.12.0.sh
REALMCTL_HOME="$install_dir" REALMCTL_DATA="$data_dir" REALMCTL_VERSION=v0.12.0 sh install-v0.12.0.sh
```

脚本核对本机程序的 SHA-256。如果提示流量主文件超过 112 MiB 或近期增量超过 16 MiB，请先阅读[升级与恢复](releases/v0.4.0-upgrade.md)，核对计量历史。相同构建会跳过程序下载和替换，依然按选项处理 Realm、依赖和补全。在 SSH 托管目录中，脚本与批量升级和回滚共用文件锁。已有服务请在维护窗口重启 `serve`，重新打开 `panel`。使用 systemd 默认单元时，确认工作目录无误后执行 `sudo systemctl restart realmctl.service`。随后运行 `sudo ./realmctl reload` 核对实际规则更新方式。

| 选项 | 含义 |
|---|---|
| `REALMCTL_CHECK_ONLY=1` | 只预览版本、架构、安装目录和计划。默认读取官方校验清单，不下载程序、不写入安装目录、不安装依赖或补全 |
| `REALMCTL_VERSION=v0.12.0` | 选择指定版本。省略时使用最新正式版 |
| `REALMCTL_HOME=/opt/realmctl` | 指定程序目录。省略时使用当前用户的 `~/realmctl` |
| `REALMCTL_DATA=/var/lib/realmctl` | 指定数据目录，默认使用安装目录下的 `data/`。显式安装服务时将此路径传给服务，不迁移数据 |
| `REALMCTL_INSTALL_REALM=auto` | 默认仅在缺少可执行的 Realm 时安装。`always` 强制安装配套版本，`never` 跳过 |
| `REALMCTL_INSTALL_SERVICE=1` | 启用核心服务。已有服务须由相同目录和程序生成。重启正在运行的核心服务另加 `REALMCTL_RESTART_SERVICE=1` |
| `REALMCTL_INSTALL_PANEL=1` | 启用核心与常驻面板。支持 `REALMCTL_PANEL_LISTEN`、`REALMCTL_PANEL_HTTPS=1`、`REALMCTL_PANEL_TLS_NAME` 或配套的 `REALMCTL_PANEL_CERT` 和 `REALMCTL_PANEL_KEY` |
| `REALMCTL_ENABLE_API=1` | 启用核心与独立应用接口。必填 `REALMCTL_API_ORIGIN=https://api.example.org`。`REALMCTL_API_LISTEN` 默认 `127.0.0.1:9443`，由同机反向代理提供 HTTPS。非回环地址默认自动生成证书 |
| `REALMCTL_API_TLS=auto` | 使用本地 CA 签发和续期。选 `acme` 时需先阅读 [Let’s Encrypt 订户协议](https://letsencrypt.org/repository/)，同意后显式设置 `REALMCTL_API_ACCEPT_TERMS=1` 并确保公网可验证 TCP 80 |
| `REALMCTL_API_CERT`、`REALMCTL_API_KEY` | 使用自定义证书和私钥文件绝对路径，与自动证书选项互斥 |
| `REALMCTL_INSTALL_DEPS=1` | 使用本机软件源补齐缺失的系统工具，需 root。默认关闭，也可在安装后执行 `sudo ./realmctl doctor --install` |
| `REALMCTL_COMPLETION=0` | 跳过 Bash 补全安装 |
| `REALMCTL_MIRROR=auto` | 默认先尝试内置 HTTPS 镜像，下载或校验失败会换源，最后回到 GitHub。设为 `direct` 仅直连，也可指定单个 HTTPS 镜像前缀 |
| `REALMCTL_SHA256` | 仅配合指定版本，使用从可信渠道核对的对应架构二进制 SHA-256，跳过清单下载 |

从 v0.6.1 起，`update` 和安装脚本默认使用 `auto`。镜像只能提供公开程序包，会看到下载请求和来源地址。安装脚本本身和官方 `SHA256SUMS` 仍从 GitHub 取得。需要完全直连时，使用 `sudo env REALMCTL_MIRROR=direct ./realmctl update` 或 `REALMCTL_MIRROR=direct sh install.sh`。无法获取官方清单时，请用[离线包](https://github.com/Loong1996/realmctl/releases/latest/download/realmctl-offline-linux.tar.gz)或使用独立核对过的固定版本和摘要。

脚本本身需要 curl 或 wget、sha256sum、awk 和常用系统工具。`realmctl update` 也只信任官方校验清单。`realmctl realm install` 使用程序内固定的上游版本和摘要。跨版本升级请先核对[备份与回退步骤](operations.md#升级备份与回退)。

**离线使用**　下载 [Linux 离线包](https://github.com/Loong1996/realmctl/releases/latest/download/realmctl-offline-linux.tar.gz) 和 [校验文件](https://github.com/Loong1996/realmctl/releases/latest/download/SHA256SUMS)，核对压缩包后解压。在 `realmctl-offline` 目录运行 `sh prepare.sh`。包内含三种架构的程序、Realm v2.9.6 原始压缩包、源码、使用说明和 SDK。第三方也可单独下载 [SDK 压缩包](https://github.com/Loong1996/realmctl/releases/latest/download/realmctl-sdk.zip)。

## 目录

```
~/realmctl/
  realmctl     # 这个程序
  realm        # 官方 realm，可由 realmctl realm install 下载
  data/        # 第一次运行生成
    state.json
    peer-identity.pem  # 使用服务器互联后生成，包含本机私钥
    panel-https.pem    # 使用自签名 HTTPS 时生成，包含独立私钥
    api-tls/           # 自动签发的证书和私钥，备份时加密保存
    api-listener.json  # 独立 API 配置，停用时为 api-listener.disabled.json
    integrations.json  # 应用、授权、回执和投递队列，包含敏感信息
    app-audit.jsonl    # 应用审计记录
    workflows/         # 业务资料、线路、审批、执行回执与健康样本
    panel-account/     # 固定登录账号与密码校验值
    panel-mfa/         # 可选的面板 TOTP 验证设置，包含敏感信息
    ssh_hosts          # 系统 OpenSSH 目标
    ssh-profiles/      # 别名、加密凭据和本机密钥，备份需单独保护
    ssh_jumps.json     # 可选的目标与跳板关系
    ssh-upgrade.json   # 最近一次已执行的批量升级或回滚
    history/           # 最多 50 份配置快照，合计最多 64 MiB
    traffic.json       # 流量历史、计数器基线与缺口日期
    traffic.recent.json # 两次完整保存之间的增量，合并后移除
    alerts.json        # 告警记录
    realm.toml
    realm.log          # Realm 标准输出
    realm.stderr.log   # Realm 标准错误
    log-archive/       # 每个流最多保留 3 份归档，旧版超大日志单独保留
```

无论在哪个目录执行，数据都在可执行文件旁边的 `data/`。使用 `--data` 或环境变量 `REALMCTL_DATA` 可切换目录。

执行 `sudo ./realmctl storage` 可查看运行日志、审计、流量和历史的磁盘占用。两类 Realm 运行日志分别按 8 MiB 滚动，合计最多 64 MiB。从 v0.4.0 起，流量记录另设 128 MiB 写入上限。旧版大日志、手工备份和系统日志另计。详细限制见[长期运行说明](operations.md#磁盘占用)。

## 在服务器上

改防火墙、监听 443 这类端口时用 root。下面假设程序在 `~/realmctl/realmctl`。

`sudo ./realmctl serve` 在前台运行。按 Ctrl+C 会停止转发并结算流量。Linux 上守护进程意外退出时，受管的 realm 子进程会收到终止信号。长期运行建议使用 systemd，避免 SSH 断开后服务停止。

要断线还在、开机还在，装成 systemd 服务。它马上启动，指向当前这个文件，不搬动程序。

```bash
cd ~/realmctl
sudo ./realmctl service install
```

取消是 `sudo ./realmctl service uninstall`。数据还留在 `data/`。

服务启动后可以添加规则。

```bash
sudo ./realmctl allow add domain home.example.com
sudo ./realmctl allow add ip 203.0.113.10
sudo ./realmctl rule add --listen 0.0.0.0:443 --remote 10.0.0.8:8443
```

只在当前终端里临时看，可以用 `sudo ./realmctl serve`。这个窗口不能关。

需要常驻面板时，在安装核心服务后执行以下命令。未设置固定账号时，用 `sudo ./realmctl panel password` 在可信终端查看本次临时口令。

```sh
sudo ./realmctl panel install
sudo ./realmctl panel status
```

也可仅临时打开面板。

```bash
sudo ./realmctl panel
```

未配置固定账号时，临时面板会在终端打印地址和本次随机口令。按 Ctrl+C 后面板关闭，口令失效。

## 转发与来源

![按目标机器查看转发路径，示例数据](images/routes-map.webp)

默认开启防火墙管理。新规则继承全局白名单，也可以[只放行指定来源](fleet.md#规则级白名单)。编辑来源时勾选「仅供指定规则使用」即可避免它进入全局名单。

- 来源 IP、网段直接放行。0.0.0.0/0 表示全部 IPv4 来源，::/0 表示全部 IPv6 来源
- 来源域名按间隔解析，默认 60 秒，解析到的 IP 才放行。解析失败时继续放行上次成功的地址，直到下一次解析成功
- 转发端口就是规则里的监听端口，不用再单独加一份端口白名单
- 这些监听端口上来源不在名单里的新连接会被丢掉
- 匹配的来源集合为空时，该端口拒绝外部新连接
- SSH（22）、面板端口、本机控制端口 8687、已配置的服务器管理端口和运行中的独立应用接口端口不能用于转发

下一跳可以是 IP 或域名。域名交给 realm 自己解析。来源域名的变化只改防火墙，不重启 realm。转发配置改变时会重写 `realm.toml`。从 v0.3.0 起，Linux 默认按端口更新，改动下一跳会重启对应端口，其他端口保持运行。自动模式超过 64 条启用规则时会切换至单进程。请用 `./realmctl reload` 查看实际模式，参阅[更新方式和断流范围](operations.md#规则热更新)。

## 防火墙

默认自动选择。有 `nft` 用 nftables，否则用 iptables。有 ipset 时来源地址放进集合。可以在设置里改成 `nft`、`iptables` 或 `off`。

**升级提示**　如果使用 iptables 和 ipset，升级前请核对已有的 `0.0.0.0/0` 或 `::/0`。旧版可能保存成功却未能写入 ipset。新版修复后，启用的全网段条目将允许该地址族的所有来源访问相应转发端口。详见[兼容性说明](panel-review.md#本次修复的操作问题)。

机器上如果开着 firewalld 或 ufw，来源过滤仍由 realmctl 做，同时会在 firewalld / ufw 中按来源和转发端口添加相应的放行规则，避免后面再被丢掉。不会清空原来的防火墙规则。

具体后端取决于内核、工具和权限。已在 Debian 12/13、Ubuntu 24.04、CentOS Stream 9 和 Rocky Linux 9 的隔离环境验证。iptables 防火墙路径需要 `ip6tables`。旧版 CentOS 和其他发行版先执行 `sudo ./realmctl doctor`。

## 命令

运行 `./realmctl help` 查看常用命令，`./realmctl help all` 查看完整参数。应用和计量命令另有 `./realmctl app help`、`./realmctl traffic help`。

`version` 打印当前这个程序的版本。`status` 也会带上。面板侧栏和登录页同样显示。程序文件和服务里的版本不一样时，`status` 把两行都打出来。

升级时，旧版的默认 DNS 列表仍会自动迁移。使用本版 `dns set` 或面板设置手动指定的 DNS 将保留。

`dns set` 换成这台机器能问到的 DNS。来源域名和 realm 的下一跳域名都用这份名单。默认是腾讯 `119.29.29.29` 和阿里 `223.5.5.5`。面板的「设置」里也能改。

`update` 默认从镜像下载最新的 realmctl，核对官方 SHA-256 后换掉当前程序。`data/` 不动。已经装了 systemd 服务时，会询问是否马上重启，直接回车就是重启。没装服务时，前台的 `serve` 要自己重新开。

`completion install` 给 bash 加上 Tab 补全。装好后执行 `source ~/.bashrc`，或重新登录。`realmctl` 和 `./realmctl` 后面按 Tab。

`realm install` 下载官方 realm v2.9.6 的 musl 包到程序目录。已经有 realm 时，在设置里填它的路径。

`serve` 在前台跑。长期运行用 `service install`。

服务没在跑时，命令仍会把规则写进 `data/state.json`，下次 `serve` 或 systemd 服务起来再应用到 realm 和防火墙。

## 发版

对已验证提交推送未使用的 `vX.Y.Z` 标签。GitHub Actions 会校验、测试、构建三个架构的二进制，按固定摘要验证上游 Realm 并试运行离线包。发布附件包括三个程序、`install.sh`、`realmctl-offline-linux.tar.gz`、`realmctl-sdk.zip` 和 `SHA256SUMS`。如存在 `docs/releases/<标签>.md`，使用该文件作为发布说明。
