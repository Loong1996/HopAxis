# Linux 原生部署

**使用当前源码或配套开发包的新节点**，请先读[新机一次粘贴接入](onboarding.md)。无需在目标机提前下载下方安装器，已有生产服务仍按匹配版本的维护步骤处理。

每台机器使用同一个 `hopaxis` 程序。只装管理面板就选 `controller`，只负责转发就选 `node`，管理机也参与转发就选 `both`。即使在同一台机器上，Node 仍然单独登记、独立运行。控制器停止后，Node 继续处理最后一次成功下发的配置。

## 选择更新方式

下方下载命令针对已发布的 v2.1.0。首次迁到含[更新中心](update-center.md)的版本时，先保留原程序和数据备份。管理机与本机 Node 分别接入，部署者对每个角色单独授权。启用后日常操作请在面板执行，手工替换引导程序前先核对[受管版本记录](node-update-recovery.md)。

## 安装文件

支持 Linux amd64、arm64、armv7。需要 `curl`、系统 CA 证书、`sha256sum`、`install` 和常用 shell 工具。示例服务使用 systemd 247 及以上版本。先在新目录下载目标版本，再核对安装脚本。

```sh
mkdir -m 700 hopaxis-v2.1.0 && cd hopaxis-v2.1.0
base=https://github.com/Loong1996/HopAxis/releases/download/v2.1.0
curl -q -fsSL --proto '=https' --proto-redir '=https' "$base/install.sh" -o install.sh
curl -q -fsSL --proto '=https' --proto-redir '=https' "$base/SHA256SUMS" -o SHA256SUMS
awk '$2=="install.sh"||$2=="*install.sh"' SHA256SUMS | sha256sum -c -
```

确认校验通过，再从下表选一条命令。所有文件来自同一个发布页，SHA-256 用于核对完整性。也可以通过另一个可信渠道预先核实清单。安装器不会配置防火墙、停掉旧服务或自动启动进程。

| 场景 | 命令 |
| --- | --- |
| 只装程序，手动管理 | `sudo sh install.sh` |
| 独立管理机 | `sudo sh install.sh controller` |
| 转发机 | `sudo sh install.sh node` |
| 管理机兼任转发 | `sudo sh install.sh both` |
| 转发机另需外置 Realm 和 GOST | `sudo sh install.sh node --drivers` |

主程序在 `/usr/local/bin/hopaxis`，服务定义在 `/etc/systemd/system/hopaxis-*.service`。`--drivers` 依赖 `tar`、`gzip`，会校验并安装两个固定版本的上游程序及许可至 `/usr/local/lib/hopaxis/`。内置转发和 GOST 共享隧道无需额外安装。详见[驱动能力和限速](drivers.md)。

## 启动控制器

默认监听 `127.0.0.1:9810`。同机部署或通过 SSH 隧道管理时可以直接启动。远程 Node 需直接接入时，先编辑 `sudoedit /etc/hopaxis/controller.env`，替换为控制器实际可达的监听地址和管理域名。仅向可信管理来源和 Node 开放该端口。以下配置要求主机拥有指定 IP。

```ini
HOPAXIS_LISTEN=192.0.2.10:9810
HOPAXIS_ADVERTISE=https://control.example.com:9810
```

```sh
sudo systemctl enable --now hopaxis-controller
sudo journalctl -u hopaxis-controller -n 20 --no-pager
sudo cat /var/lib/hopaxis/controller/admin-password
```

初始密码文件仅在自动生成密码时存在，妥善保存。通过可信 SSH 会话记录启动日志中的公钥指纹。使用默认监听时，在管理电脑运行以下命令，把服务器名换成实际值。

```sh
ssh -N -L 127.0.0.1:9810:127.0.0.1:9810 user@server
```

打开 [https://127.0.0.1:9810](https://127.0.0.1:9810)。默认 HTTPS 使用控制器生成的证书，浏览器可能提示信任问题。通过已核验主机密钥的 SSH 隧道核对服务器身份，或配置受信任证书。不要关闭全局证书校验。管理面板和 Node 共用 HTTPS 入口，接入链路需要将 Node 的客户端证书交给控制器核验。

如有自己的证书链和私钥，在首次登记 Node 前执行 `sudo systemctl edit hopaxis-controller`，填入以下配置并重启服务。使用 [systemd 凭据机制](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html#Credentials) 可让服务进程读取私有副本，原始私钥保持 root 独占。更换公钥前先安排节点身份迁移，绑定原指纹的 Node 会拒绝新公钥。

```ini
[Service]
LoadCredential=tls-cert:/etc/hopaxis/fullchain.pem
LoadCredential=tls-key:/etc/hopaxis/privkey.pem
Environment=HOPAXIS_TLS_CERT=%d/tls-cert
Environment=HOPAXIS_TLS_KEY=%d/tls-key
```

## 登记并启动 Node

1. 在控制器里创建节点，保存后签发一次性登记令牌。节点 ID 使用界面生成的实际值，区别于显示名。经可信渠道核对控制器日志里的 SHA-256 公钥指纹。
2. 在转发机上执行 `sudoedit /etc/hopaxis/node.env`。替换下面的三个值。同机运行且控制器监听回环时使用 `https://127.0.0.1:9810`。远程 Node 使用它能连接的控制器地址。没有公网出口但能访问跳板的 IX 也可通过持久 SSH 隧道连接，仍须核对同一指纹。

```ini
HOPAXIS_NODE_ID=entry-a
HOPAXIS_CONTROLLER=https://control.example.com:9810
HOPAXIS_FINGERPRINT=替换为控制器公钥指纹
```

3. 将一次性令牌写入 root 私有文件。下面的提示会隐藏输入，令牌不会进入命令历史。随后启动 Node 并检查日志。

```sh
sudo install -m 0600 /dev/null /etc/hopaxis/enrollment-token
sudo systemd-ask-password 'HopAxis 一次性登记令牌' | sudo tee /etc/hopaxis/enrollment-token >/dev/null
sudo test -s /etc/hopaxis/enrollment-token && sudo systemctl enable --now hopaxis-node
sudo journalctl -u hopaxis-node -n 20 --no-pager
```

4. 确认面板显示节点在线、所需驱动可用。执行 `sudo truncate -s 0 /etc/hopaxis/enrollment-token` 清空令牌。保留空文件供 systemd 启动时装载。后续回连使用 `/var/lib/hopaxis/node` 内的身份，切勿把该目录复制给其他节点。令牌过期尚未登记成功时，重新签发、写入令牌并 `sudo systemctl restart hopaxis-node`。

两个服务均使用独立的动态用户及私有持久目录，默认没有额外能力。首选高位端口。需要特权端口时可单独为 Node 设置 systemd 覆盖项，增加 `CapabilityBoundingSet=CAP_NET_BIND_SERVICE` 和 `AmbientCapabilities=CAP_NET_BIND_SERVICE`。可选 nftables 驱动需要独立网络权限，参阅[限制](drivers.md#nftables)，默认服务未授权。

## 离线安装

将 `hopaxis-offline-linux.tar.gz` 和发行版外层的 `SHA256SUMS` 通过可信渠道复制到目标机的新目录。核对整包校验值并确认通过后再解压。包内另有一份清单，安装器用它逐项核对本机所需的文件。离线安装不访问公网。

```sh
awk '$2=="hopaxis-offline-linux.tar.gz"||$2=="*hopaxis-offline-linux.tar.gz"' SHA256SUMS | sha256sum -c -
tar -xzf hopaxis-offline-linux.tar.gz
cd hopaxis
sudo sh install.sh node --offline .
```

需要外置内核时，最后一行改成 `sudo sh install.sh node --offline . --drivers`，安装器从 `drivers/<arch>/` 读取对应的程序及许可。控制器安装使用 `sudo sh install.sh controller --offline .`。

## 升级、回退和卸载

- **升级前** 从面板下载控制器备份，保护好其中的密钥。Node 停止后另行备份其私有数据及配置。停掉 Node 会中断该机转发，应安排维护窗口。控制器与 Node 共用可执行文件，更新前请停止本机已安装的两个角色。
- **升级** 核对目标版本的安装脚本和清单，运行 `sudo sh install.sh both --upgrade`，按实际角色替换 `both`。需要管理外置内核时加 `--drivers`。确认 `hopaxis version` 再启动原角色。安装器会检查 `/etc/hopaxis/.installed-*` 校验记录，拒绝覆盖手工改动或无记录的文件。建议一直通过 `systemctl edit` 定制服务。
- **回退** 停止受影响服务，使用旧版脚本和同版本可信文件执行 `--offline 目录 --upgrade`。先确认旧程序能够读取现有数据库，否则恢复升级前对应备份。不要让两台控制器同时下发。同机保留的 realmctl 需要按[迁移说明](migration.md)交接端口。
- **卸载** 下例适用于两个角色均已安装的机器。仅移除需要卸载的服务文件，最后一个角色卸载后再移除共享程序。保留 `/etc/hopaxis`、`/var/lib/hopaxis` 和 systemd 管理的 `/var/lib/private` 下对应持久数据。若装有外置内核，先确认没有其他使用方，再单独移除。

```sh
sudo systemctl disable --now hopaxis-node hopaxis-controller
sudo rm /etc/systemd/system/hopaxis-node.service /etc/systemd/system/hopaxis-controller.service
sudo systemctl daemon-reload
sudo rm /usr/local/bin/hopaxis
```
