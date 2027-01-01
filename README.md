# HopAxis

用一个 HTTPS 面板管理多个入口、固定 IX 中转和落地。把每台前置能走的路径、每家 IX 的可用端口和允许来源存入线路模板，以后新建线路只需选择模板，填写入口端口和落地地址。支持 TCP 与 UDP，保留单端口直转。

[中文手册](https://loong1996.github.io/HopAxis/) · [English](https://loong1996.github.io/HopAxis/en/) · [正式版本](https://github.com/Loong1996/HopAxis/releases/tag/v2.11.0) · [Docker 部署](docs/docker.md) · [Linux 与 systemd](docs/linux.md) · [从 realmctl 迁移](docs/migration.md) · [线路与端口](docs/routing.md) · [转发驱动和限速](docs/drivers.md) · [SDK](sdk/README.md)

> **HopAxis v2.11.0** · [发布说明](docs/releases/v2.11.0.md) · [功能清单](docs/capabilities.md) · [升级与兼容性](docs/compatibility.md)。升级前备份，保留原数据目录、身份与卷。先升级控制器，再分批升级 Node。从 v2.1.0 或更早版本首次迁移需在宿主机操作。

**v2.11.0**　[一键安装](#一键安装-docker-面板) · [首次设置](docs/panel-setup.md) · [177 项功能对照](docs/comparison-v24.md) · [统一访问控制](docs/access-control.md) · [转发链与主备组](docs/forward-groups.md) · [主机清单](docs/host-inventory.md) · [监控与日志](docs/monitoring-v24.md) · [Xboard 布局](docs/themes.md) · [精简控制器](docs/lite.md) · [离线文档](https://github.com/Loong1996/HopAxis/releases/download/v2.11.0/HopAxis-docs.zip)

**本版更新**　[青岚渡主题](docs/themes.md)带来山水原画与分组导航。[功能开关](docs/node-permissions.md)统一管理全局与单节点权限。支持[域名 MTR、映射端口测速](docs/observe.md)、[升级前检查及修复](docs/node-update-recovery.md)和[终端升级与卸载](docs/manage.md)。

**运行保障**　[面板主备接管](docs/ha.md) · [断控保护与用量补报](docs/continuity.md) · [按量离线预留](docs/metered.md#离线预留) · [控制台操作](docs/console.md) · [内置转发实测](docs/native-readiness.md)

**节点默认授权**　原生、独立 Docker 和 Compose 节点可直接接受面板发起的按需操作。接入不会自动修改 BBR 和防火墙。旧节点升级前请检查[默认权限与关闭方式](docs/node-permissions.md)，已有开关显式设为 `0` 时继续关闭。

**访问入口**　根地址 `/` 默认打开[用户中心](docs/portal.md)，`/portal` 保留。已发布的公开首页仍在根地址显示。管理员请从 `/admin` 登录，首次设置可直接打开 `/setup`。升级后将旧的 `/#routes` 收藏改为 `/admin#routes`。节点接入地址保持 HTTPS 根地址。

**购买后自行建线**　在「用户与套餐」新建[自助转发权益套餐](docs/selfservice.md)，一次设置入口模板、可用目标和端口、规则上限与随机选号。公开上架后，用户购买即获权限，可在 `/portal` 填写落地 IP 和端口、换号并确认，无须管理员逐户授权。固定线路套餐继续交付指定线路。

**新机接入**　新机能访问 GitHub 时，直接用[节点一键接入命令](#一键接入-linux-节点)。访问不便时可用[面板缓存或离线包](docs/node-packages.md)，也可通过[SSH 自动部署](docs/ssh-install.md)。无公网 IX 可用[管理中继](docs/management-relay.md)，线路预览可[只补装缺失的转发内核](docs/kernels.md)。[查看实测和限制](docs/node-installation-validation.md)。

**维护与使用**　[更新中心](docs/update-center.md)支持已授权的 Linux 原生服务和 Docker Compose 升级、回滚。可在本机[演练升级与回滚](docs/update-center.md#在本地试用升级与回滚)。[客户门户](docs/portal.md)提供订阅概览、账单导出和自助转发。

**标准版新装默认启用全部 13 个内置应用。** 只做转发可选 `--profile light`。已有数据库保留原来的应用设置，主管理员可在「应用中心 → 内置应用 → 启用全部」切换。外部插件可独立安装、更新和停用。选择 [Linux 精简版](docs/lite.md)时可在应用中心按需安装 DNS、通知和模型连接组件。

[管理功能验证](docs/next-validation.md) · [v2.1.0 交付与限制](docs/review-wave.md) · [国内离线部署](docs/china-install.md#无公网环境) · [国内镜像安装](docs/china-install.md) · [自建分发与签名](docs/distribution.md) · [开发包离线试用](docs/try-dev.md) · [应用中心](docs/apps.md) · [入口与出口组](docs/groups.md) · [逐台扩容](docs/member-rollout.md) · [网卡反馈](docs/limits.md) · [客户共享额度](docs/account-limits.md)

![转发线路，按模板分组的九条示例线路与共享 IX 拓扑](docs/images/routes.png)

[控制台操作说明](docs/console.md) · [Xboard 用户中心](docs/images/xboard-portal.png) · [轻量模式](docs/images/app-center.png) · [全部功能](docs/images/features.png) · [线路列表](docs/images/route-list.png) · [移动端](docs/images/mobile.png) · [深色界面](docs/images/dark.png) · [开通预览](docs/images/preview.png) · [用量核对](docs/images/traffic.png)

**本地构建**　运行 `make -j3 VERSION=dev linux build` 和 `sh scripts/package.sh dev` 即可生成三架构镜像、原生包、SDK 和 OpenWrt 包，默认输出到空目录 `bin/hopaxis-cn`。可用 `HOPAXIS_DEV_DIST` 另选新目录。首次构建需有 Go 依赖、Buildx 和可获取的基础镜像与驱动。国内服务器可直接用已校验的离线包和 `--pull never` 运行，无需在本机构建。

## 按任务查找

| 任务 | 使用说明 |
| --- | --- |
| 多入口、固定 IX、统一落地 | [线路与地址复用](docs/routing.md) · [统一访问控制](docs/access-control.md) · [双栈主地址](docs/primary-ip.md) · [全局禁止目标](docs/target-policy.md) · [GOST 承载](docs/gost-carriers.md) · [多落地调度](docs/targets.md) · [无公网 IX](docs/ix.md) · [批量操作与 ny 导入](docs/batch.md) · [多出口与反向连接](docs/policies.md) |
| 控制带宽与用量 | [固定限速](docs/shaping.md) · [动态限速、配额与有效期](docs/limits.md) · [nftables](docs/nat-meter.md) · [iptables](docs/iptables-meter.md) · [调度额度](docs/dispatch-quota.md) · [传输选项](docs/transports.md) · [WireGuard](docs/wireguard.md) · [FXP](docs/fxp.md) · [外部服务](docs/managed-transport.md) |
| 节点与安装源 | [安装与中断恢复](docs/join-recovery.md) · [接入接口](docs/node-installation-api.md) · [离线实测](docs/linux-node-lab.md) · [受限 SSH 验收](docs/linux-ssh-lab.md) · [中继验收](docs/linux-relay-lab.md) |
| 安装、更新和恢复 | [首次接入和换机](docs/onboarding.md) · [控制器及节点升级与回滚](docs/update-center.md) · [节点镜像和签名](docs/node-mirrors.md) · [原生 Node 中断恢复](docs/node-update-recovery.md) · [版本兼容性](docs/compatibility.md) |
| 发现异常与维护 | [测速诊断](docs/observe.md) · [状态看板](docs/status.md) · [通知与日报](docs/notifications.md) · [Telegram](docs/telegram.md) · [Discord](docs/discord.md) · [SSH 运维](docs/manage.md) · [批量接入、管理代理、升级和动态 DNS](docs/automation.md) |
| 登录、订阅与支付 | [用户中心](docs/portal.md) · [全历史与脱敏导出](docs/portal-ledger.md) · [套餐与按量库存](docs/inventory.md) · [管理员权限](docs/staff.md) · [两步验证](docs/admin-factor.md) · [用户登录与绑定](docs/federation.md) · [余额与库存核对](docs/commerce-final.md) · [套餐与经营概览](docs/commerce.md) · [工单](docs/tickets.md) · [收银台](docs/payments.md) |
| 客户自助与结算 | [自助转发](docs/selfservice.md) · [续费、加量与签到](docs/renewals.md) · [按量账单](docs/metered.md) · [站内通知](docs/customer-notices.md) |
| 权限和验收 | [权限矩阵](docs/permissions.md) · [部署检查](docs/security-checklist.md) · [客户全流程](docs/portal-acceptance.md) |
| 性能验证 | [空闲占用](docs/idle-resources.md) · [登录资源](docs/console-start.md) · [资源与回收](docs/resource-budget.md) · [故障演练](docs/soak-next.md) · [千节点万线路](docs/scale.md) · [大目录界面](docs/large-lists.md) · [转发吞吐](docs/bench-forward.md) · [内置与 Realm 对照](docs/bench-realm.md) |
| 数据与扩展 | [主库与加密快照](docs/databases.md) · [在线交接](docs/handoff.md) · [运维助手与 MCP](docs/assistant.md) · [插件商店](docs/plugins.md) · [BBR](docs/bbr.md) · [独立模块市场](docs/market.md) · [主题市场](docs/themes.md) · [来源分析](docs/source-stats.md) · [公告](docs/bulletins.md) |
| 界面与设备 | [界面语言及外观](docs/languages.md) · [Android 和 iOS](docs/mobile.md) · [OpenWrt 与 LuCI](docs/openwrt.md) |

## 部署结构

```text
                   Controller（HTTPS 面板、API、默认 SQLite）
                          ↑             ↑
                管理连接由每个自管 Node 主动建立

客户端 ── 广州 A · Node ──┐
                         ├── IX 甲 · Node ──┐
客户端 ── 广州 B · Node ──┘                 ├── 香港落地 · 443
客户端 ── 深圳 C · Node ──── IX 乙商家映射 ──┘
```

Controller 只负责管理。需要在管理机上转发时，另外运行一个独立 Node，使用自己的数据目录、身份和生命周期。没有可安装软件的 IX 只登记商家映射。没有公网但有内网路径的机器可经[私网或 SSH 管理通道](docs/ix.md)接入。落地只需已有服务。

## 新版维护入口

管理台从 `/admin` 进入。旧版缺少命令时，先按[本机命令说明](docs/manage.md)执行 `--commands-only` 补装。已安装新命令的 Linux 主机可用 `sudo hopaxis update --check` 核对更新条件，再运行 `sudo hopaxis update`。同一台机器同时安装了两种角色时，加上 `controller` 或 `node`。受管 Compose 更新服务有[独立的升级入口](docs/compose-supervisor.md)。

`sudo hopaxis uninstall --check` 会先列出卸载范围。卸载默认保留数据，清空前请备份并核对[清空范围](docs/manage.md#卸载和清空)。只处理本机可确认归属的安装，不会删除其他服务器或外部数据库。

## 一键安装 Docker 面板

在准备好 Docker Engine 和 Compose 的 Linux 新机上执行。本版安装脚本默认使用 v2.11.0 镜像，发布到本机 9800 端口，并打印 HTTPS 地址与首次密码文件位置。使用 v2.6.0 标签归档的旧脚本时请显式追加 `--port 9800 --node-cache`。

```bash
curl -fsSL https://raw.githubusercontent.com/Loong1996/HopAxis/main/scripts/install-panel-docker.sh | bash -s -- install --language zh-CN
```

- 普通在线新装默认检查正式版，符合条件的 Linux root + systemd 主机自动接入更新服务，升级或回滚须确认。节点默认可从 GitHub 接入，安装包缓存可用 `--no-node-cache` 关闭。管理机参与转发时单独接入 Node。
- 使用更新后的控制器时，在「系统设置 → 节点接入地址」可统一指定新节点使用的 HTTPS 地址。默认优先采用控制器对外地址，再尝试当前面板地址。不能直连的 IX 可使用[管理中继](docs/management-relay.md)。已有节点和原先明确指定的端口不会随此设置改变。
- 远程试用可从管理电脑执行 `ssh -N -L 127.0.0.1:9800:127.0.0.1:9800 user@server`，核对证书后访问 [管理台](https://127.0.0.1:9800/admin) 或[用户中心](https://127.0.0.1:9800/)。远端 Node 需要可达的管理地址，请在首次安装前确认 `--bind` 与 `--advertise`。
- 一键部署的面板可[保留数据卸载或重建](docs/install-panel.md#卸载和重装)。需要重置数据时，先确认备份可以恢复。
- 管道会执行下载的脚本。可先审阅源码或核验发布页的脚本与清单，再执行。已有部署使用[更新中心](docs/update-center.md)。[国内镜像、离线包和远程安装](docs/install-panel.md)另有完整示例。

## 一键接入 Linux 节点

从可信面板打开「节点管理 → 接入节点」。保存后核对管理地址、部署方式和本机权限，点击 **复制一键安装并接入命令**。在 Linux 新机的 root 终端粘贴一次。无需手动传令牌或指纹。新机能访问 GitHub 时也无需准备安装包、填写版本或下载基地址。

命令包含临时授权，10 分钟内首次认领。请当作密码保管，切勿转发。使用 Caddy 时保留「自动选择」或选「HTTPS 反代兼容」。[配置、恢复与实测记录](docs/caddy-join.md)包含反代示例、验收步骤和回滚要求。

### 分步接入直连节点

仅在节点能直接验证控制器证书时，在新机的交互式 root 终端运行下方命令。这个入口可配合已有 v2.6.1 面板使用。脚本会询问节点可达的面板 HTTPS 地址、节点 ID 和控制器公钥指纹，自动检测处理器架构。

**Linux 原生**

```sh
curl -fsSL https://raw.githubusercontent.com/Loong1996/HopAxis/main/scripts/install-node.sh | sh -s -- native
```

**Docker Compose**（已安装 Docker Engine 和 Compose v2）

```sh
curl -fsSL https://raw.githubusercontent.com/Loong1996/HopAxis/main/scripts/install-node.sh | sh -s -- docker
```

管道会直接执行仓库脚本，可先下载审阅。核对面板指纹，等终端提示再签发一次性令牌，粘贴到隐藏输入处。已有节点、受限网络或需要管理中继时，参阅[接入与恢复说明](docs/onboarding.md)。

## 从当前源码试用开发版

在仓库根目录执行以下命令。首次启动使用单独的 Compose 项目和本地端口，避免接触原控制器的数据卷。请勿同时启动两个使用相同身份的控制器。

```sh
umask 077
docker build --build-arg VERSION=dev -t hopaxis:dev .
(
export HOPAXIS_IMAGE=hopaxis:dev HOPAXIS_PUBLISH=127.0.0.1:19810
docker compose -p hopaxis-dev up -d controller
docker compose -p hopaxis-dev logs controller
docker compose -p hopaxis-dev cp controller:/data/admin-password ./dev-admin-password
docker compose -p hopaxis-dev cp controller:/data/controller-ca.pem ./dev-controller-ca.pem
)
```

核对并信任本次测试的 CA 后，访问 [管理台](https://127.0.0.1:19810/admin) 或[用户中心](https://127.0.0.1:19810/)。也可以在本机运行 `make build` 后执行 `bin/hopaxis controller --data ./data/dev-controller --listen 127.0.0.1:19810`。测试数据与凭据须妥善保管。开通线路还要接入独立的 Node。

## 用 Docker 启动正式版面板

在 Linux 机器的新目录中运行。默认只将控制器发布到本机回环地址。初次启动会生成私有证书和随机密码。

```sh
umask 077
base=https://github.com/Loong1996/HopAxis/releases/download/v2.11.0
curl -fsSL "$base/compose.yaml" -o compose.yaml
curl -fsSL "$base/load-image.sh" -o load-image.sh
sh load-image.sh
docker compose up -d controller
docker compose logs controller
docker compose cp controller:/data/admin-password ./admin-password
docker compose cp controller:/data/controller-ca.pem ./controller-ca.pem
```

从管理电脑用 SSH 转发 `127.0.0.1:9800`，访问 [管理台](https://127.0.0.1:9800/admin) 或[用户中心](https://127.0.0.1:9800/)。核实私有 CA 或使用自己的受信任证书，安全保管初始密码。若有远程 Node，先配置它们能访问的控制器地址和访问范围。网络受限时可用 Release 提供的离线 Docker 包。

1. 打开「节点管理」（手机上选择「资源 → 节点」），保存节点和业务地址。可分别设置 IPv4 和 IPv6 主地址，再从接入向导签发一次性登记令牌。对照日志核验控制器公钥指纹。按 [Docker 接入步骤](docs/docker.md) 启动独立 Node，确认在线与驱动能力。管理机也可按同样步骤接入。
2. 在「转发线路」新建直连，或先在「线路模板」建立多入口模板。填写允许访问的来源 IP 或 CIDR。各 IX 端口池独立分配，已确认的商家映射只读复用。固定 IX 失联时不会自动换线。
3. 核对监听端口、复用关系和变更范围，再确认应用。在「变更作业」查看回执。监听成功后还应从允许的来源验证业务。停用或删除时保留其他线路仍在使用的中转。

## 运维要点

- **内核**　内置 TCP/UDP、GOST Relay + TLS 共享中转。可选外置 Realm、GOST、Nginx Stream 和 socat。Linux nftables 和 iptables NAT 需单独授权，仅支持固定 IPv4。标准容器附带 Realm 和 GOST。
- **[限速](docs/shaping.md)**　按前置整机和单条线路分别限制上传、下载。节点上限由同机的受管转发共享，线路上限由该线路在每个入口上的连接共享。0 表示不限速。TCP 平滑发送，UDP 超限丢包。应给协议开销和其他网络流量预留余量。
- **[面板主备](docs/ha.md)**　原生和 Docker 实例可共用一个外部主库，自动接管并保持单个写入端。
- **[按量离线预留](docs/metered.md#离线预留)**　按可用余额发放跨入口共用的字节额度，实际流量上报后结算和补足。
- **[失联保护](docs/continuity.md)**　按节点选择继续转发、限速或暂停入口，在管理通信中核对本地落盘周期和待确认用量。
- **流量**　默认读取网卡。入口与中转可按模板开启计量，业务总量只计算入口一次。用户态计量按有效载荷，nftables 与 iptables 按 IP 字节。支持月用量预警。线路统计无法识别共享端口中的个人账号，个人计费由认证系统负责。
- **离线与恢复**　节点保留最近成功配置，可在控制器离线期间重启转发。控制器数据库备份含私钥，须加密保管。详见[备份与运维](docs/operations.md)。
- **集成**　[Open API v2](docs/api.md)、[OpenAPI 3.1](sdk/openapi.yaml) 和 [PHP、Python、TypeScript SDK](sdk/README.md) 支持预览、提交、查询和获取可发布的入口。写密钥有全目录权限，只能交给可信后台。
- **升级**　v2.0.0 采用新目录、新身份和新 API。请按[迁移文档](docs/migration.md)从备份转换。原有 [realmctl v0.12.0](https://github.com/Loong1996/HopAxis/releases/tag/v0.12.0) 和[旧版代码](legacy/realmctl/)保留，切换前避免争用监听端口。

## 开发与验证

使用 Go 1.26.12。`make build` 生成 `bin/hopaxis`，`make verify` 运行静态检查和竞态测试，`make smoke` 启动临时控制器与三台 Node 实测共享隧道、故障补偿和恢复。`make -j3 linux` 交叉编译三种架构。运行 `python3 scripts/test_ui.py --binary bin/hopaxis --browser both` 需要 Python Playwright、Chromium 和 WebKit。完整界面回归使用 `sh scripts/test_console.sh bin/hopaxis`。Docker、驱动、数据库和 SDK 的[验证命令](docs/capabilities.md#验收与性能记录)可分别执行。

| 目录 | 内容 |
| --- | --- |
| `cmd/hopaxis`、`internal/cli` | 标准程序入口和角色命令 |
| `internal/control`、`internal/dashboard` | 单写控制器、HTTPS API 与内嵌管理面板 |
| `internal/node`、`internal/driver` | 节点同步、计量、监听和转发进程 |
| `internal/spec`、`internal/planner` | 资源契约、校验、依赖顺序和端口规划 |
| `internal/identity`、`internal/persist`、`internal/migration` | 证书、SQLite、旧版导入 |
| `deploy`、`scripts`、`sdk` | 部署文件、打包测试和集成客户端 |
| `legacy/realmctl` | 冻结的旧版独立 Go 模块，不链接进 HopAxis |

[第三方许可](licenses/) · [Realm 和 GOST](docs/drivers.md#回归与许可)
