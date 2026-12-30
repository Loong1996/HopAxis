# HopAxis

用一个 HTTPS 面板管理多个入口、固定 IX 中转和落地。把每台前置能走的路径、每家 IX 的可用端口和允许来源存入线路模板，以后新建线路只需选择模板，填写入口端口和落地地址。支持 TCP 与 UDP，保留单端口直转。

[正式版本](https://github.com/Loong1996/HopAxis/releases/tag/v2.2.0) · [Docker 部署](docs/docker.md) · [Linux 与 systemd](docs/linux.md) · [从 realmctl 迁移](docs/migration.md) · [线路与端口](docs/routing.md) · [转发驱动和限速](docs/drivers.md) · [SDK](sdk/README.md)

> **HopAxis v2.2.0** · [发布说明](docs/releases/v2.2.0.md) · [功能清单](docs/capabilities.md) · [升级与兼容性](docs/compatibility.md)。从 v2.1.0 或更早版本升级时先备份，保留原数据目录、身份与卷。首次迁移需在主机上操作，先升级控制器，再分批升级 Node。

**本地集成开发版**　[一键安装面板](#一键安装-docker-面板) · [总报告](docs/next-integration.md) · [逐项验收与限制](docs/next-progress.md) · [通信实测](docs/next-traffic.md) · [用户自选落地](docs/next-selfservice.md) · [转发与额度](docs/next-network.md) · [主机运维](docs/next-operations.md) · [排障与测速](docs/next-diagnostics.md) · [交易和工单](docs/next-commerce.md) · [机器人与助手](docs/next-guides.md) · [插件](docs/next-plugins.md) · [增量合并](docs/next-merge.md) · [移动端图标](docs/next-mobile-icons.md)。正式版 v2.2.0 不含本轮增量。

**新机接入**　先在[节点安装包](docs/node-packages.md)核验一次版本和下载源。新增节点时复制[一键安装命令](docs/onboarding.md)，或通过[SSH 自动部署](docs/ssh-install.md)。无公网 IX 可用[管理中继](docs/management-relay.md)，线路预览可[只补装缺失的转发内核](docs/kernels.md)。[查看实测和限制](docs/node-installation-validation.md)。

**维护与使用**　[更新中心](docs/update-center.md)支持已授权的 Linux 原生服务和 Docker Compose 升级、回滚。可在本机[演练升级与回滚](docs/update-center.md#在本地试用升级与回滚)。[客户门户](docs/portal.md)提供订阅概览、账单导出和自助转发。

**只做转发时，保持默认轻量模式即可。** 新控制器可从应用中心按需启用监控、通知、DNS、客户与计费等模块。旧数据库保留已有功能。内置功能随程序升级，外部插件可独立安装、更新和停用。

[管理功能验证](docs/next-validation.md) · [v2.1.0 交付与限制](docs/review-wave.md) · [国内离线部署](docs/china-install.md#无公网环境) · [国内镜像安装](docs/china-install.md) · [自建分发与签名](docs/distribution.md) · [开发包离线试用](docs/try-dev.md) · [应用中心](docs/apps.md) · [入口与出口组](docs/groups.md) · [逐台扩容](docs/member-rollout.md) · [网卡反馈](docs/limits.md) · [客户共享额度](docs/account-limits.md)

![转发线路，按模板分组的九条示例线路与共享 IX 拓扑](docs/images/routes.png)

[控制台操作说明](docs/console.md) · [轻量模式](docs/images/app-center.png) · [全部功能](docs/images/features.png) · [线路列表](docs/images/route-list.png) · [移动端](docs/images/mobile.png) · [深色界面](docs/images/dark.png) · [开通预览](docs/images/preview.png) · [用量核对](docs/images/traffic.png)

**本地构建**　运行 `make -j3 VERSION=dev linux build` 和 `sh scripts/package.sh dev` 即可生成三架构镜像、原生包、SDK 和 OpenWrt 包，默认输出到空目录 `bin/hopaxis-cn`。可用 `HOPAXIS_DEV_DIST` 另选新目录。首次构建需有 Go 依赖、Buildx 和可获取的基础镜像与驱动。国内服务器可直接用已校验的离线包和 `--pull never` 运行，无需在本机构建。

## 按任务查找

| 任务 | 使用说明 |
| --- | --- |
| 多入口、固定 IX、统一落地 | [线路与地址复用](docs/routing.md) · [双栈主地址](docs/primary-ip.md) · [全局禁止目标](docs/target-policy.md) · [GOST 承载](docs/gost-carriers.md) · [多落地调度](docs/targets.md) · [无公网 IX](docs/ix.md) · [批量操作与 ny 导入](docs/batch.md) · [多出口与反向连接](docs/policies.md) |
| 控制带宽与用量 | [固定限速](docs/shaping.md) · [动态限速、配额与有效期](docs/limits.md) · [nftables](docs/nat-meter.md) · [iptables](docs/iptables-meter.md) · [调度额度](docs/dispatch-quota.md) · [传输选项](docs/transports.md) · [WireGuard](docs/wireguard.md) · [FXP](docs/fxp.md) · [外部服务](docs/managed-transport.md) |
| 节点与安装源 | [安装与中断恢复](docs/join-recovery.md) · [接入接口](docs/node-installation-api.md) · [离线实测](docs/linux-node-lab.md) · [受限 SSH 验收](docs/linux-ssh-lab.md) · [中继验收](docs/linux-relay-lab.md) |
| 安装、更新和恢复 | [首次接入和换机](docs/onboarding.md) · [控制器及节点升级与回滚](docs/update-center.md) · [节点镜像和签名](docs/node-mirrors.md) · [原生 Node 中断恢复](docs/node-update-recovery.md) · [版本兼容性](docs/compatibility.md) |
| 发现异常与维护 | [测速诊断](docs/observe.md) · [状态看板](docs/status.md) · [通知与日报](docs/notifications.md) · [Telegram](docs/telegram.md) · [Discord](docs/discord.md) · [SSH 运维](docs/manage.md) · [批量接入、管理代理、升级和动态 DNS](docs/automation.md) |
| 登录、订阅与支付 | [用户中心](docs/portal.md) · [全历史与脱敏导出](docs/portal-ledger.md) · [套餐与按量库存](docs/inventory.md) · [管理员权限](docs/staff.md) · [两步验证](docs/admin-factor.md) · [用户登录与绑定](docs/federation.md) · [余额与库存核对](docs/commerce-final.md) · [套餐与经营概览](docs/commerce.md) · [工单](docs/tickets.md) · [收银台](docs/payments.md) |
| 客户自助与结算 | [自助转发](docs/selfservice.md) · [续费、加量与签到](docs/renewals.md) · [按量账单](docs/metered.md) · [站内通知](docs/customer-notices.md) |
| 权限和验收 | [权限矩阵](docs/permissions.md) · [部署检查](docs/security-checklist.md) · [客户全流程](docs/portal-acceptance.md) |
| 性能验证 | [空闲占用](docs/idle-resources.md) · [登录资源](docs/console-start.md) · [资源与回收](docs/resource-budget.md) · [故障演练](docs/soak-next.md) · [千节点万线路](docs/scale.md) · [大目录界面](docs/large-lists.md) · [转发吞吐](docs/bench-forward.md) |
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

## 一键安装 Docker 面板

**试用本轮开发版**　在 Linux 测试机上先核实[单文件离线包](docs/install-panel.md)摘要并准备 Docker 和 Compose，x86_64 执行下列命令。ARM64 和 ARMv7 替换文件名中的架构。面板只监听本机 9810，管理机转发仍单独运行 Node。

```bash
bash HopAxis-panel-linux-amd64.run install --language zh-CN --profile full
```

**使用已发布镜像**　在源码目录执行，替换为已授权的目标 Linux 主机。默认使用已核验的 v2.2.0 正式镜像，仅监听本机，完成后打印访问方式和初始密码文件位置。

```bash
ssh root@your-server 'bash -s -- install --language zh-CN' < scripts/install-panel-docker.sh
```

以下在线命令在当前脚本合入公开主分支后可用。可将 `main` 换为已审阅的完整提交号。详见[国内镜像、离线安装和远程接入](docs/install-panel.md)。

```bash
curl -fsSL https://raw.githubusercontent.com/Loong1996/HopAxis/main/scripts/install-panel-docker.sh | bash -s -- install --language zh-CN
```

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

核对并信任本次测试的 CA 后，访问 [https://127.0.0.1:19810](https://127.0.0.1:19810)。也可以在本机运行 `make build` 后执行 `bin/hopaxis controller --data ./data/dev-controller --listen 127.0.0.1:19810`。测试数据与凭据须妥善保管。开通线路还要接入独立的 Node。

## 用 Docker 启动正式版面板

在 Linux 机器的新目录中运行。默认只将控制器发布到本机回环地址。初次启动会生成私有证书和随机密码。

```sh
umask 077
base=https://github.com/Loong1996/HopAxis/releases/download/v2.2.0
curl -fsSL "$base/compose.yaml" -o compose.yaml
curl -fsSL "$base/load-image.sh" -o load-image.sh
sh load-image.sh
docker compose up -d controller
docker compose logs controller
docker compose cp controller:/data/admin-password ./admin-password
docker compose cp controller:/data/controller-ca.pem ./controller-ca.pem
```

从管理电脑用 SSH 转发 `127.0.0.1:9810`，访问 [https://127.0.0.1:9810](https://127.0.0.1:9810)。核实私有 CA 或使用自己的受信任证书，安全保管初始密码。若有远程 Node，先配置它们能访问的控制器地址和访问范围。网络受限时可用 Release 提供的离线 Docker 包。

1. 打开「节点管理」（手机上选择「资源 → 节点」），保存节点和业务地址。可分别设置 IPv4 和 IPv6 主地址，再从接入向导签发一次性登记令牌。对照日志核验控制器公钥指纹。按 [Docker 接入步骤](docs/docker.md) 启动独立 Node，确认在线与驱动能力。管理机也可按同样步骤接入。
2. 在「转发线路」新建直连，或先在「线路模板」建立多入口模板。填写允许访问的来源 IP 或 CIDR。各 IX 端口池独立分配，已确认的商家映射只读复用。固定 IX 失联时不会自动换线。
3. 核对监听端口、复用关系和变更范围，再确认应用。在「变更作业」查看回执。监听成功后还应从允许的来源验证业务。停用或删除时保留其他线路仍在使用的中转。

## 运维要点

- **内核**　内置 TCP/UDP、GOST Relay + TLS 共享中转。可选外置 Realm、GOST、Nginx Stream 和 socat。Linux nftables 和 iptables NAT 需单独授权，仅支持固定 IPv4。标准容器附带 Realm 和 GOST。
- **[限速](docs/shaping.md)**　按前置整机和单条线路分别限制上传、下载。节点上限由同机的受管转发共享，线路上限由该线路在每个入口上的连接共享。0 表示不限速。TCP 平滑发送，UDP 超限丢包。应给协议开销和其他网络流量预留余量。
- **流量**　默认读取网卡。入口与中转可按模板开启计量，业务总量只计算入口一次。用户态计量按有效载荷，nftables 与 iptables 按 IP 字节。支持月用量预警。线路统计无法识别共享端口中的个人账号，个人计费由认证系统负责。
- **离线与恢复**　节点保留最近成功配置，可在控制器离线期间重启转发。控制器数据库备份含私钥，须加密保管。详见[备份与运维](docs/operations.md)。
- **集成**　[Open API v2](docs/api.md)、[OpenAPI 3.1](sdk/openapi.yaml) 和 [PHP、Python、TypeScript SDK](sdk/README.md) 支持预览、提交、查询和获取可发布的入口。写密钥有全目录权限，只能交给可信后台。
- **升级**　v2.0.0 采用新目录、新身份和新 API。请按[迁移文档](docs/migration.md)从备份转换。原有 [realmctl v0.12.0](https://github.com/Loong1996/HopAxis/releases/tag/v0.12.0) 和[旧版代码](legacy/realmctl/)保留，切换前避免争用监听端口。

## 开发与验证

使用 Go 1.26.12。`make build` 生成 `bin/hopaxis`，`make verify` 运行静态检查和竞态测试，`make smoke` 启动临时控制器与三台 Node 实测共享隧道、故障补偿和恢复。`make -j3 linux` 交叉编译三种架构。运行 `python3 scripts/test_ui.py --binary bin/hopaxis --browser both` 需要 Python Playwright、Chromium 和 WebKit。完整界面回归使用 `sh scripts/test_console.sh bin/hopaxis`。Docker、驱动、数据库和 SDK 的[验证命令](docs/capabilities.md#验收入口)可分别执行。

| 目录 | 内容 |
| --- | --- |
| `cmd/hopaxis`、`internal/cli` | 唯一程序入口和角色命令 |
| `internal/control`、`internal/dashboard` | 单写控制器、HTTPS API 与内嵌管理面板 |
| `internal/node`、`internal/driver` | 节点同步、计量、监听和转发进程 |
| `internal/spec`、`internal/planner` | 资源契约、校验、依赖顺序和端口规划 |
| `internal/identity`、`internal/persist`、`internal/migration` | 证书、SQLite、旧版导入 |
| `deploy`、`scripts`、`sdk` | 部署文件、打包测试和集成客户端 |
| `legacy/realmctl` | 冻结的旧版独立 Go 模块，不链接进 HopAxis |

[第三方许可](licenses/) · [Realm 和 GOST](docs/drivers.md#回归与许可)
