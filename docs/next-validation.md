# HopAxis 新版功能与验收

本页记录 v2.2.0 开发期间的功能和本地验证。发行版本以实际发布页为准。测试中的 `v2.8901.1`、`v2.8901.2` 是同一源码在本地构建的两个测试版本。生产升级前请先读[版本兼容性](compatibility.md)。

## 从哪里开始

- **只管理入口和 IX**　保持轻量模式。在「节点管理」登记入口和 IX 各自的对外地址、端口池与 NAT 映射，再建固定线路模板和共享落地。新建线路时可手填入口端口，或让系统从各入口可用端口的交集选一个。每个 IX 在自己的池中分配中转端口。默认不自动换 IX。
- **升级已有服务**　先备份并保留原版本。首次由宿主机管理员安装支持更新中心的程序或镜像，给每个受管角色单独授权。此后在「系统运维 → 更新中心」检查、确认升级或回滚。控制器和节点可在同一台主机独立升级。
- **本机试用升降级**　在源码根目录运行 `python3 -B scripts/demo_update_center.py --mode docker`。也可选择 `--mode native`。在独立 Chrome 窗口操作，关闭后自动清理演练项目。准备条件见[演练步骤](update-center.md#在本地试用升级与回滚)。
- **对客户开放**　在「应用中心」启用「用户与套餐」，配置模板、落地、价格和库存，再创建账户或开放注册。客户在 `/portal` 登录。付款渠道、外部消息和第三方模型均需独立配置。

## 功能对照

### P0　日常转发与维护

| 功能 | 已验证的使用方式 | 边界 |
| --- | --- | --- |
| [双栈主地址](primary-ip.md) | 按网卡分别选择 IPv4 和 IPv6，地址消失时显示回退，重现后复用。可一键写入业务地址，DNS 可跟随所选地址 | 监听、出站及上游覆盖保留各自语义，网卡变化不会擅自重写固定下一跳 |
| [后台批量任务](batch.md) | 普通导入、修改、重启和删除支持离开页面后继续执行，逐项结果、停止剩余项和失败重试。两款浏览器验证 5,000 条停用线路导入 | 关联的共享资源与受管线路仍受整批预览和业务保护。容量测试没有实际开 5,000 个监听 |
| [可调链路测速](observe.md) | 按分支和区段选择，查看实时双向曲线、流量预算与 JSON 结果。TCP 1–500 Mbit/s，UDP 1–50 Mbit/s | 每方向 1–5 秒且最多 128 MiB。需要参与端授权，自建回环结果不能代表公网容量 |
| [接入与换机](onboarding.md) | 原生和 Docker 接入、管理连接代理、镜像/离线来源、登记进度、可确认的换机与撤销。新机可选 Compose 以便后续更新 | 原身份和密钥不自动转交。没有 VPS 的 IX 使用商家映射，不在商家设备执行 Node |
| [更新中心](update-center.md) | 原生 Linux 与 Docker Compose 的控制器及节点均验证了升级、手动回滚和启动失败自动撤回 | 回滚只切换程序。切换 Node 会断开其现有连接。独立 Docker 容器先按指引迁入 Compose |

### P1　运营、扩展与可靠性

| 功能 | 已验证的使用方式 | 边界 |
| --- | --- | --- |
| [插件](plugins.md)与[应用市场](market.md) | 多来源签名目录、镜像、离线包、版本和依赖检查、受限表单及数据资源、升级与卸载。提供交接簿和工时登记示例 | 采用声明式数据包与预授权动作，无法注入任意脚本或系统命令 |
| [GOST](gost-carriers.md)、[FXP](fxp.md)与[外置服务](managed-transport.md) | GOST 有六种承载。专网 TCP 与复用 TCP 需双端 WireGuard 授权。外置 FXP V3 有 TLS、HTTP、WebSocket 选择。可查看自管服务、接入、重载及撤回 | 未内置 ForwardxWG 或 Mimic。已有独立服务只能按固定回环端点接入。FXP 二进制另备，限定单个自管出口与固定落地 |
| [DNS 策略](dns-groups.md) | 双栈记录、健康切换、回切窗口与可选的缺失地址族清理 | 只更新授权记录。未执行真实云账户修改，不影响固定 IX |
| [禁止目标](target-policy.md) | 预览影响、分级授权停用与恢复，处理部分失败、节点离线和变更途中撤权 | 默认人工确认。停止后手工改过、已过期、授权撤销或欠费的业务有独立复核 |
| [资源告警](notifications.md) | 多规则、节点范围、触发与恢复时间、沉默、历史、分渠道重试。重复样本不会被重复计时 | 使用模拟通道。实际可达性、外部送达时延由部署环境决定 |
| [控制器交接](handoff.md) | SQLite、MySQL 8.4、PostgreSQL 17 的备份、同引擎新库交接和身份核对 | 需要空目标库。外部主库更新备份的密钥须另行保管，不提供跨引擎在线转换 |
| [库存](inventory.md)与[用户中心](portal.md) | 套餐在用或累计库存、按量资源占用、首购、续费加量、用尽恢复、入口复制、自助转发、[全部账单](portal-ledger.md)、工单草稿及重试 | 测试使用虚拟余额与合成订单。未发起真实支付。导出结果由浏览器组装，超长历史建议按日期拆分 |

### P2　辅助操作与移动端

| 功能 | 已验证的使用方式 | 边界 |
| --- | --- | --- |
| [助手](assistant.md)与[机器人](telegram.md) | 中文计划预览、短期恢复、网页确认。Telegram 和 [Discord](discord.md) 可按管理员白名单启用 `/draft` | 只允许单条普通线路。机器人不直接执行变更。外部模型只做分析，MCP 保持只读 |
| [BBR](bbr.md)与[主题](themes.md) | 预设内核参数、独立的可选持久配置及回退。主题 ZIP、配色、登录品牌、布局与签名安装 | BBR 需本机权限和二次确认，写入测试使用模拟文件。主题不包含任意脚本 |
| [Android 与 iOS](mobile.md) | 多控制器、会话隔离、设备锁、提醒及更新检查。Android 9+，iOS 15.4+。按标签构建，Android 可选独立签名任务 | 试用 APK 是独立开发签名。IPA 需自行签名。iOS 17.4 与 27.2 模拟器已验证拒绝未受信任的证书、受信登录与退出。最低系统与真机仍待验证 |

## 验证与性能

| 检查 | 本地结果 |
| --- | --- |
| Go 回归 | 25 个包参与测试和覆盖率统计，538 个顶层测试通过，31 个有条件用例默认跳过。整体语句覆盖率 75.1%，控制器 82.9%。浏览器、外部数据库、Linux 和负载测试分开运行 |
| 依赖与构建 | Go 1.26.12 的 `go vet`、Staticcheck、工作流和部署默认值检查通过。`govulncheck` 对 Linux amd64、arm64、armv7 和 macOS arm64 的主程序未报告已知漏洞，结果仅代表本次检查 |
| [权限](permissions.md) | 9 种身份覆盖 154 个接口，共 1,386 组权限判断。敏感写入使用受控数据或无副作用校验。另有过期确认、会话切换及角色变更专项 |
| [专网转发](wireguard.md) | ARM64 限制 3 个 Go 调度线程，更新 gVisor 后，六节点多跳 WireGuard 竞态测试连续 30 轮通过。保留原连接时限及路径断言 |
| [管理证书](operations.md#管理证书到期与换版) | 旧面板证书自动迁移，CA、公钥和已登记的节点身份保持不变。20 个并发 TLS 连接验证证书续签、域名和 IP 访问、双向认证与 HTTP/2 协商。自有证书不自动变更 |
| [前台流程](portal-acceptance.md) | Chromium 与 WebKit 实测从注册和首购到用量耗尽、加量恢复、工单和换号。管理台另对 38 页和 16 项工作流做两种引擎 × 三种宽度共 324 项检查 |
| [更新与恢复](update-center.md) | 每次切换控制器前建立 TCP 连接，完成后在同一连接回显。节点重新启动后核对备份、版本和 TCP/UDP。另用真实旧标签验证 18 个新旧组合与恢复场景 |
| [故障演练](soak-next.md) | 两个开发构建各运行 900 秒、10 轮，稳定期共 12,528 次探测零失败。每轮演练中仅配置备用的路径能切换，固定路径按预期阻断 |
| [资源回收](resource-budget.md) | 受控 TLS 短连接每次累计分配中位数减少约 41%。隔离 Linux arm64 的用量偏差为零，空闲后 UDP 会话释放。超限 UDP 按策略丢包 |
| [空闲资源](idle-resources.md) | Linux arm64 容器内，控制器与一个 Node 合计稳态 RSS 轻量 42.08 MiB、完整 52.52 MiB。180 秒内 CPU 平均约占一个逻辑核的 0.2%。未测公网峰值 |
| [规模](scale.md)与[界面](large-lists.md) | 1,000 节点、10,000 线路、35 万条用量。主界面不再反复传输未变的历史。节点正文从 26,014 个元素减至 1,349 个 |
| [登录资源](console-start.md) | 内置 gzip 下 Chrome 未登录请求从 112 降至 22，编码正文约 50.6 KB。业务资源推迟至登录后下载，登录后累计多 4 个请求 |
| [订单](commerce-final.md) | SQLite 10 万条按量历史不变的重复快扫 p95 从 131.2 ms 降至 0.91 ms。小账户订单查询加速，占 99.9% 记录的大账户首屏在该测试中约慢 8 ms |
| [外部数据库](databases.md) | MySQL 8.4 与 PostgreSQL 17 各 93 项隔离运行检查。核验了订单索引、账单分页与换号、模拟 PayPal 和 USDT 回调、告警历史与证书换版。另测密文快照和在线交接 |
| [Linux 断网](linux-isolated.md) | Docker Desktop arm64 上运行 56 项，包含 WireGuard 多跳、TLS 证书迁移与续签、低空间和候选进程启动失败恢复 |
| [安装检查](activation-checks.md) | 使用隔离脚本副本和模拟服务执行界面生成的命令，检查端口范围、镜像与离线流程。真实 Docker 测试使用独立项目和测试卷，未更改宿主机 systemd 配置 |

以上是开发环境的实测，不能推算机房吞吐、跨运营商延迟、带宽策略或第三方服务可用性。主要环境是 macOS arm64、Linux arm64 容器、Go 1.26.12。Docker Desktop 还通过平台模拟启动了 Linux amd64 和 armv7 镜像，核对启动、驱动、节点登记、重启转发和新卷恢复，未进行对应架构的真机吞吐对比。

## 复验

在独立的干净工作目录运行。构建完成后如有网页资源变化，需要重新构建内嵌控制台，再运行资源指纹校验。浏览器、数据库和移动端的具体依赖见上表各专项文档。

```sh
go mod verify
go vet ./...
go test -count=1 ./...
go test -race -p 2 -timeout 35m -count=1 ./...
make build
sh scripts/test_console.sh bin/hopaxis
python3 -B scripts/test_console_next.py --binary bin/hopaxis
python3 -B scripts/test_console_start.py --binary bin/hopaxis
python3 -B scripts/test_version_compatibility.py
python3 -B scripts/test_bootstrap_journey.py
python3 -B scripts/test_update_center.py --browser --with-failure
sh scripts/test_database_runtime.sh
sh scripts/test_handoff_external.sh
```

开发版镜像验收使用本机 Docker 与从可信构建中独立取得的 `SHA256SUMS` 文件摘要。`scripts/test_docker_archives.py` 先验证离线包及各层摘要，再为临时副本指定独立标签，避免覆盖已有 `hopaxis:dev`。可追加 `--arch arm64` 等选项只测指定架构。未指定时需要 Docker 具备运行全部三种架构的能力。

```sh
python3 -B scripts/test_docker_archives.py "$DIST" --sha256 "$SUMS_SHA256"
```

对外上线前另按[部署默认值](security-checklist.md)复核证书、下载源、卷权限、备份与已有凭证。建议先用一台非关键节点验证本地操作，再分批切换。
