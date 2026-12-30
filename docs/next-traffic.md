# 节点管理通信与上报验证记录

任务基于 v2.2.0 `aba2308d13b362eb32a6024964bd349671afa4b9`。本页只记录 T01–T05。测试在独立的开发环境进行，结果按实际完成情况填写。证据根目录为 `bin/next-release/traffic/`。

[交付程序实测和复现](next-integration.md) · [查看单页通信实测对照图](next-traffic.svg) · [逐组原始计数、时延和外推表](next-traffic-data.md)

正文保留首轮和各次补验。图中按同一构建配对，表格单列兼容协商、切路、授权续报和清单恢复后的测量，避免把不同时间的程序当成一次运行。

| 编号 | 已有机制 | 本次变更及入口 | 验证和进度 |
| --- | --- | --- | --- |
| T01 | 原心跳目标约 2 秒 | `scripts/bench_management/` 提供多版本构建、独立管理网卡、真实转发、时延和容量试验 | 已完成 24 组各 1,800 秒，轻量空闲单节点 99.03 B/s。原始证据在 `reference/`、`protocol/`，汇总见 `results/tables.md`。 |
| T02 | 网卡采样、入口和普通计量 | 系统运维 → 管理通信，`internal/control/communication.go`、`internal/node/communication_schedule.go`、`management-traffic.js` | 已测全局默认、批量自定义、单机、恢复默认、退回旧协议、空闲和恢复活动。见 `browser3/`、`faults1.json`。 |
| T03 | 原顺序作业、节点回执和补偿 | `internal/persist/notify.go`、`internal/{control,node}/communication_events.go` 和 `node/pulse` | 已测两种 HTTP、逐次传输、定向唤醒、降级、断线、缓冲、证书轮换、回退和受阻写入超时。见 `transport1/`、`race1.log`、`reconcile.log`。 |
| T04 | 原能力协商、采样及插件和驱动上报 | 节点详情、监控与测速、自助转发，`internal/spec/communication.go`、`communication_pulse.go`、`communication_live.go` | 已测零值、删除与缓存丢失、压缩上限、两名管理员与两名客户、撤权、到期降频。见 `browser3/`、`portal2/` 和 `codecs-pool.log`。 |
| T05 | 按天归集、不可变 outbox、批次 ID 和摘要去重 | 管理通信 → 通信明细，`internal/node/metrics.go`、`communication_meter.go`、`internal/control/nodes.go` | 已测跨日缺口、重启重传、同批冲突、原始网卡和真实回显对账、改目标、复用端口、低余额提示和降级保护。见 `faults1.json`、`portal2/`、`priority.log`。 |

## 首轮流量结果

本次测量使用 Apple M2 Max、Docker Desktop 的 Linux arm64、Go 1.26.12、SQLite 和本地 Alpine 3.24。开发版构建的完整 SHA-256、镜像标识和每组时间都保存在 `events.jsonl`。下表按每台以实测负载稳定运行 30 天，推算 100 台的双向十进制 GB。旧版与间隔版保留原始 HTTP 管理方式。新协议使用 HTTP/2，同一条 TLS 连接并发承载 SSE 与心跳。

| 场景 | v2.2.0 | 仅间隔 5/30/60 | 仅间隔 10/60/60 | 新协议自适应 | 新协议控制器出站 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 轻量无线路 | 166.426 | 85.840 | 49.315 | **25.667** | 9.05 |
| 完整无线路 | 204.732 | 104.329 | 58.066 | 26.588 | 9.11 |
| 100 条空闲 | 173.537 | 88.449 | 49.913 | 25.944 | 9.10 |
| 10 条活跃 | 209.199 | 100.669 | 56.665 | 49.810 | 15.77 |
| 100 条活跃 | 540.949 | 212.400 | 114.476 | 61.135 | 15.83 |
| 1,000 条中活跃 10 条 | 209.602 | 100.986 | 57.134 | 49.661 | 15.71 |

轻量空闲无人查看时，新协议实测每台每天接收 3.018 MB、发送 5.538 MB，合计 8.556 MB。线性外推每月 1 台 0.257 GB、100 台 25.667 GB、1,000 台 256.673 GB，达到 100 台低于 50 GB 的目标，比旧版减少约 84.6%。正式组原始二进制为 `protocol-bin/next`，摘要 `5e8615fe44b1b969010eb9214b1ed17a50f1d69d9dc28958d12b5c128d09599f`，为集成中的开发快照。后续新增了完整分配摘要核对和旧控制器扩展字段回退保护。新协议三组活跃场景分别完成 17,990、179,935、17,980 次持续连接往返回显，全部匹配。

- 空闲轻量组每次首次登记实测收发合计旧版 13,011 B、均衡 13,000 B、省流 12,924 B、新协议 20,519 B。若另按每台每月一次首登计，新协议 100 台增加约 0.0021 GB。稳态已包含实际发生的控制消息、SSE 保活和 TCP 开销，期间未强制断网。重连压力和传输成本单列，频繁断网环境需按实际次数增加成本。
- 轻量组 Node 观察到的 TX 突发从 693 次降低到 252 次，减少了重复请求和响应。静态能力、重复接口列表和变化不大的清单按基线复用，未变化的回复可为 204。CPU 以单核为 100%，空闲轻量 Node 平均 0.102%，Controller 0.126%，RSS 中位数 26.5 / 25.8 MiB。Controller 写入约 4.13 MB，SQLite 含 WAL 峰值 2.67 MB，单节点保持 1 个管理 TCP 连接。
- `results/summary.json` 和 `results/tables.md` 逐组列出日收发、月外推、控制器出站、CPU、RSS、磁盘写入、库含 WAL 大小、连接和文件描述符峰值。原始版本没有 HTTP 请求计数器，历史对照组按网卡 TX 突发近似，上报间隔包含心跳之外的任务和清单发送。精确的已协商应用请求数和计量批次由新版本节点单独报告。
- 编码微基准 `codecs.log` 中 100 条样本的完整 JSON、增量 JSON 和自动压缩分别为 15,895、7,425 和 725 B。压缩器复用后约 36 µs 和每次分配 23 KB，原来约 175 µs 和 1.2 MB。1,000 条样本压缩后 4,785 B。无用量时小心跳的样例为 65 B。此处为 CPU 与编码取舍的单独测试。

## 并发能力

在单个受限 Linux 容器进程中以独立数据目录、证书、mTLS 和完整 Node 逻辑并行运行。容器限制 2 个 CPU 和 3 GiB 内存，Controller 独立运行且 GOMAXPROCS=2。每组先集中登记，预热 65 秒，稳态采样 60 秒，再停止控制器至少 2 秒并重新启动。初次和恢复耗时均计至最后一个节点在线且事件连接和增量基线就绪。初次不含生成目录及凭据的时间，恢复从重新启动控制器时算起。所有实例均恢复，无实例进程提前退出。适用于同机管理能力验证。

| 实例数 | 集中登记秒 | 全部重连秒 | 稳态 CPU | Controller 末尾 RSS MiB | 管理 TCP / FD | 中断期间重试 |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 100 | 1.302 | 3.589 | 0.77% | 47.1 | 100 / 111 | 200 |
| 500 | 4.353 | 4.258 | 3.59% | 119.18 | 500 / 511 | 1,000 |
| 1,000 | 6.598 | 4.315 | 7.14% | 192.01 | 1,000 / 1,011 | 2,000 |

单独的协议模拟仅执行 mTLS、事件流和轻量请求，100、500 和 1,000 客户端的增量请求 P95 为 33、84 和 125 ms，集中重连 1.710、1.828 和 2.123 秒。中断期间采样到 210、1,096 和 2,212 次重试；记录的 HTTP 错误和超时均为零。模拟器每秒写一次统计，最后一秒可能有边界偏差。见 `capacity/real-*.json`、`capacity/simulated-*.json`。这三类结论分别依赖于实际多实例、协议模拟和单机网卡外推。

## 权限与部署

主管理员在「系统运维 → 管理通信」更改默认、批量选择节点应用覆盖或恢复继承。列表本身不提频。模式默认值以秒为单位，实际发包还取决于作业、采样与清单期限。

| 模式 | 活跃 / 空闲心跳 | 入口计量 | 普通 / 空闲网卡 | 资源 |
| --- | --- | ---: | --- | ---: |
| 实时 | 2 / 2 | 10 | 30 / 30 | 2 |
| 均衡 | 5 / 5 | 30 | 60 / 60 | 60 |
| 省流 | 10 / 10 | 60 | 60 / 60 | 60 |
| 自适应 | 5 / 10，空闲 60 秒 | 30 | 60 / 300 | 60 |
| 自定义 | 2–10，空闲等待 15–600 | 5–60 | 5–60 / 最长 300 | 2–60 |
| 旧协议 | 2 / 2 | 10 | 30 / 30 | 旧版调度 |

新库默认自适应。已有数据库缺少 `communication/policy-v1` 时按旧协议运行。管理员可先在少数节点单独开启，复核事件流、版本、回执与业务，再更改全局默认并清除覆盖。关闭事件流后继续以增量协议轮询。切到旧协议后使用原始 `exchange`。在旧控制器只认识部分字段时，新 Node 按双方已确认的能力发送，已落盘的严格额度、入口停用和账户会话限制继续生效。旧控制器无法理解这些约束时拒绝扩大权限的下发。回退前先在新版本解除或完成其他不兼容功能的受控迁移。

- 管理 HTTPS 复用原指纹、证书和中继。事件流每约 25 秒保活。反向代理应禁用缓冲、允许立即刷新，并将空闲超时设置为超过 37 秒。持续静默或首次响应超时后立即核对并轮询，按带随机抖动的指数退避重建事件流。健康网络下普通轮询最多约 10 秒一次。事件只携带序号和就绪时刻，任务和回执仍通过受控交换，数据库事务成功提交后才对当前节点唤醒。
- 约 300 秒核对一次完整分配摘要，重启、换路径、漏事件时提前核对。能力与设备静态信息变化时及时发送，约 600 秒补全基线。地址、资源和计量速率各保留实际采样时间。驱动与外置服务继续约 15 秒做本地核查和续报，55 秒及 45 秒状态有效期保持原值。节点在线判定约 25 秒，本地就绪约 20 秒。控制器重启先标记原在线读数失效，保留上次心跳的真实时间。
- 可见详情或监控页按 3 秒刷新。最后一个订阅失效后租约最多保留约 12 秒，Node 再按下一次有效交换退出提频。浏览器隐藏、关闭、切换或会话失效时停止续订。每次最多提交 32 个可见目标，同一节点合并采集。授权用户只读取本人服务的当前入口实例载荷，实时读数可能在切换实例时重置，不参与结算。公开页面、其他消费者和仪表汇总只用缓存。
- 服务采样默认每 5 秒，未开计量时只看已接纳的连接和当地活动信号。计费或账户用量有变化时按最多 5 秒的候选批次周期处理，账户动态反馈和严格额度约 2 秒，普通采样和上报合计约 10 秒加网络调度时间。余额低于或等于本单价计 1 GiB 的费用、共享用量达到 90% 或接近本地额度/到期时优先反馈。低额提示仅包含调度布尔值，不带账户或价格。批次确认前有且只有一份不可变 outbox 原文，网络恢复优先按每秒至多一个常规积压批次补报。重复 ID 同内容去重，冲突时拒绝，不用猜测值产生账单。
- 在线无拥堵的按量停服延迟预算可按 5 秒采样、5 秒上报、余额扫描最多约 30 秒，再加逐节点作业和往返耗时计算。若可达业务合计速率上限为 R 字节每秒、作业及传输总耗时为 L 秒，则这段延迟内的非严格用量至多约 R × (40 + L) 字节，再乘实际计费倍率。没有可证明的 R、存在长时间断网或其他作业阻塞时，没有可承诺的统一超额上限。严格本地额度由节点字节授权约束，不依赖控制器或浏览器持续在线。
- 管理面板显示应用实体和事件正文、传输层实际加密连接读写、转发前置到控制器的独立 TLS 记录字节及整机网卡。转发前置段统计从中继服务本次启动起累计，不含外层 SSH 帧及探测。应用实体按未压缩长度计，TLS 计数包含原连接握手与重试、不含 IP 头和纯 ACK。整机网卡包含管理与业务，不能和 TLS 数字相加。旧节点没有此遥测时显示缺少样本。管理字节按 UTC 日和月累计，约每分钟持久化，意外退出可能少计末一个统计周期的管理观测，不影响持久化业务计量。

### 接口与示例

- `GET /api/v2/management-traffic` 返回配置、预设与已授权的节点通信视图。`?node=edge` 读取最近交付时延详情。仅主管理员登录会话可读写配置。Bearer 密钥不自动获得主管理员权限。
- `POST /api/v2/management-traffic` 要求当前配置修订号。下例对两个节点关闭 SSE，继续以自适应方式上报。动作 `default` 要求省略节点，`reset` 要求省略策略。修订冲突返回 409，错误目标或周期返回 422。

```json
{"revision":1,"action":"override","nodes":["edge","west"],"policy":{"mode":"adaptive","poll_only":true}}
```

- `POST /api/v2/management-traffic/live` 接收 `{"nodes":["edge"]}`。持有 `observe.read` 的员工可读资源和速率，管理通信详情仅主管理员可见。
- `POST /api/v2/portal/service-live` 接收 `{"services":["获权的服务ID"]}`。需登录可用的普通账户。控制器检查当前授权、所有权、暂停状态和入口绑定。混入未授权规则时整个请求失败。
- Node 先通过 `POST /api/v2/node/exchange` 协商 `pulse-v1`，后续使用 `GET /api/v2/node/events` 和 `POST /api/v2/node/pulse`。只接受节点证书，不在 URI 传认证信息。无变化可返回 204，基线丢失时要求完整核对，压缩与解压实体均限 8 MiB。

[管理会话 SDK 示例](../sdk/examples/management_traffic.py) 接收已验证的管理连接及按正常登录和 MFA 取得的单一 Cookie。在受信管理工具中调用，避免把会话记录到日志。

```python
from management_traffic import ManagementTraffic
client = ManagementTraffic(https_connection, session_cookie)
view = client.overview()
revision = view["config"]["revision"]
updated = client.override(revision, ["edge"], {"mode": "adaptive"})
client.reset(updated["revision"], ["edge"])
```

## 基线复现

需要本地 Go、Python 3 和 Docker，预先准备 Alpine 3.24 镜像。ARM64 开发机使用以下命令。其他机器按 Docker Linux 架构加 `--arch amd64`。指定的结果目录中各用例不得已存在。

```sh
mkdir -p bin/next-release/clean bin/next-release/traffic
git archive aba2308d13b362eb32a6024964bd349671afa4b9 | tar -xf - -C bin/next-release/clean
python3 -B scripts/bench_management/build.py old balanced save agent next
python3 -B scripts/bench_management/run.py --out bin/next-release/traffic/reference --parallel 9 --cases light full busy10 idle100 busy100 part1000
python3 -B scripts/bench_management/run.py --out bin/next-release/traffic/protocol --parallel 6 --versions next
python3 -B scripts/bench_management/report.py --out bin/next-release/traffic/results bin/next-release/traffic/reference bin/next-release/traffic/protocol
```

使用独立 `--internal` 网络，不发布端口，不使用特权容器，不挂载 Docker 套接字。每组只运行一台独立控制器和一台独立节点。控制器自建测试 CA，Node 通过一次性凭据注册并使用固定指纹和 mTLS。管理员只在控制器回环地址登录、下发测试目录并退出。主机上仅只读挂载当次构建的程序，测试身份、证书和数据库随容器销毁。收到中断信号时回收本次创建的容器与网络。

- `old` 原始版本，`balanced` 仅将心跳、入口计量、其他用量改为 5、30、60 秒，`save` 仅改为 10、60、60 秒。使用 Go overlay，保留原有调度抖动、协议、数据结构和所有安全时限。
- `light`、`full` 分别为轻量和完整配置无线路。其余为轻量配置，使用内置驱动开入口计量。按 100 条空闲、10 条活跃、100 条活跃、1000 条中 10 条活跃运行。每条活跃线路均保持真实 TCP 连接，每秒验证双向各 512 字节。
- 模拟客户和目标只走节点容器内的 `lo`。Node 独立 `eth0` 管理网卡使用内核收发累计值。Controller 在另一端分别采样核对，不相加。实验回环流量不能作为真实客户的网卡总量，生产整机网卡口径不扣减任何管理字节。
- 每组预热 75 秒，稳态不少于 1800 秒。每 5 秒记录网卡、进程 CPU 时间、常驻内存、TCP 连接、文件描述符、写入量和 SQLite 文件含 WAL 大小。物理写字节与写系统调用是压力观测值，不等同于数据库 TPS。旧版无请求遥测，按 100 毫秒采样的 TX 字节突发近似请求次数，单次增量须超过 140 字节，相隔小于 300 毫秒合并，不能当作精确 HTTP 请求数。
- 每天和每月分别按累计字节差除以实际采样秒数后折算 86,400 秒和 2,592,000 秒，1 GB = 10⁹ 字节。100 和 1000 节点线性推算与并发试验分列。注册握手、首次同步和预热不进入稳态，单独列示。


## 已完成的阶段验证

- `faults1.json` 记录一份 v2.2.0 旧库带业务数据升级、逐台开启新协议、断网 12 秒补报、改目标、删除后复用端口、旧控制器回退及再升级。旧服务双向各 10,752 B，新服务各 3,072 B，逐次回显与入口计量一致。
- `portal2/result.json` 记录两个普通用户同时查看共享节点的本人规则。相同采样时刻只分别看到双向各 5,120 B 和 2,048 B。越权整机、混入他人规则、失效授权都被拒绝，停止监控后账单不变。首次夹具缺少固定目标名称，服务器拒绝创建，补齐后走完整测试。
- 竞态测试 `race1.log` 覆盖请求受阻时本地采样、乱序、衰退、连接替换、旧证书拒绝、短写入截止时间、压缩包上限及权限。用实际 Node 和受控 TLS 测试服务人为暂存 SSE、主动断开第二条连接、每次增量请求延迟 65 ms，观察到约 15 秒内三次连接、六次增量交换，最终回到 SSE。属于缓冲和延迟注入，没有模拟任意公网丢包率。

- 2026-12-30 05:04 UTC，`scripts/bench_management/transport.py` 初次通过。网络条件为同机 Docker 内网，控制器与两台 Node 共用 Linux 时钟。每次变更多次切换真实入口端口，每次验证 512 字节双向回显。仅受影响节点有交付记录。HTTP/1.1 和 HTTP/2 分别收到 40/40 条确认。关闭事件流后的轮询变更（含回显）分别用时 4.971、4.994 秒。控制器停止 12 秒期间每组持续连接往返 12 次均成功，额外新连接也能回显。启动控制器后再次在线并建立 SSE 分别用时 5.729、5.863 秒。旧控制器配新节点、新控制器配旧节点都通过原协议和实际转发。证据见 `transport1/{h1,h2,mixed}.json`。
- 2026-12-30 05:06 UTC，`scripts/bench_management/browser.py` 第三轮通过。原始夹具曾因 Playwright 拦截回调未及时执行及登录后的语言设置入口错误而失败，已修正并复测。在真实 Chromium 中验证三台 Linux 节点、列表不提频、全局设置、两台批量自定义并关闭 SSE、恢复默认、单台覆盖、选中部分节点、同机两管理员合并采样。12 秒观察到 5 个不同采样时刻，最后一个窗口关闭后 12.13 秒结束实时租约。见 `browser3/result.json` 与目录下桌面中文、深色英文移动布局、节点详情、资源监控截图。
- 第一轮计量回归发现新监听的零值标记被过滤。已保留监听代次首次记录，只过滤同一代次未变的零增量。原有测试在控制器恢复后直接使用旧在线状态，已增加重启必须离线的断言并要求两个节点分别重新心跳。原停复服测试步骤继续执行，均已通过。
- 验证命令包括 `GOMAXPROCS=2 go test -p 2 ./internal/node ./internal/observe ./internal/spec` 和 `GOMAXPROCS=2 go test -p 2 ./internal/control -run 'Test(Heartbeat|Meter|Observe|Source|Management|AccountLimit)'`。日志为 `node-all.log` 和 `controls4.log`。

| 协议 | 组数 | 通知 P95 | 拉取完成 P95 | Node 生效 P95 | Controller 收到有效回执 P95 |
| --- | ---: | ---: | ---: | ---: | ---: |
| HTTP/1.1 + SSE | 40 | 1 ms | 3 ms | 5 ms | 9 ms |
| HTTP/2 + SSE | 40 | 1 ms | 4 ms | 5 ms | 8 ms |

各阶段从控制器完成分配事务提交后分别计时，不相加。时间为毫秒分辨率，跨主机测量需要校时。局域网结果不代表公网服务保证。

```sh
python3 -B scripts/bench_management/build.py next agent fleet
python3 -B scripts/bench_management/transport.py --out bin/next-release/traffic/transport
python3 -B scripts/bench_management/browser.py --out bin/next-release/traffic/browser
python3 -B scripts/bench_management/capacity.py --out bin/next-release/traffic/capacity
python3 -B scripts/bench_management/faults.py --out bin/next-release/traffic/faults.json
python3 -B scripts/bench_management/portal.py --out bin/next-release/traffic/portal
GOMAXPROCS=2 go test -p 2 -race ./internal/control ./internal/node ./internal/spec ./internal/persist -run '^Test(Communication|NotifyAfter)'
GOMAXPROCS=2 go test -p 2 ./internal/node -run '^TestCommunication' -bench '^BenchmarkCommunicationEncoding' -benchmem -benchtime=150ms
```

浏览器夹具只允许一个实验用回环 HTTPS 站点。通过 `docker exec` 透传 TLS 到专用控制器的回环端口，不发布容器端口。Chrome 临时进程验证本次测试证书的固定公钥摘要。容量测试分别运行独立数据目录和证书的多个真实 Node.Run 实例，以及只实现 mTLS、SSE、心跳和重连的协议客户端，不混报为物理主机。

### 事件流与轮询的补充对照

在相同 Linux 管理网卡和空闲轻量环境下，两个新协议补充组分别稳定运行 1,800.001 秒。每月按 30 天、每 GB 十亿字节线性估算。HTTP/1.1 的事件流需要单独连接。轮询回退的下发时延见前文，不能仅凭稳态字节数选用。

| 接入 | 双向 B/s | 每天收 / 发 / 合计 MB | 每月 1 / 100 / 1000 台双向 GB | 控制器出站 100 台 GB | 管理连接峰值 |
| --- | ---: | ---: | ---: | ---: | ---: |
| HTTP/1.1 + SSE | 128.31 | 4.241 / 6.844 / 11.086 | 0.333 / 33.257 / 332.569 | 12.72 | 2 |
| HTTP/2 轮询 | 96.00 | 2.759 / 5.536 / 8.294 | 0.249 / 24.882 / 248.823 | 8.28 | 1 |

原始数据位于实验目录的 `h1`、`poll`，资源表见 `h1-results/tables.md`、`poll-results/tables.md`。在仓库根目录按前述步骤构建后可分次复现。

```sh
python3 -B scripts/bench_management/run.py --out bin/next-release/traffic/h1 --http1 --versions next --cases light
python3 -B scripts/bench_management/run.py --out bin/next-release/traffic/poll --poll-only --versions next --cases light
```

## 本轮联动补验的代码位置

| 功能 | 源文件或入口 |
| --- | --- |
| 配置、身份、在线状态 | `internal/control/{communication.go,nodes.go,store.go,heartbeat.go}`、`internal/node/{node.go,communication.go,communication_schedule.go}`、`internal/spec/{communication.go,session.go}` |
| 按事务唤醒、租约和重连 | `internal/persist/notify.go`、`internal/control/communication_events.go`、`internal/node/communication_events.go` |
| 增量传输、严格旧版兼容 | `internal/{control,node}/communication_pulse.go`、`internal/node/communication_compat.go` |
| 管理字节与可见订阅 | `internal/node/communication_meter.go`、`internal/control/communication_live.go`、`internal/dashboard/assets/{management-traffic.js,management-traffic.css}` |
| 授权来源、公开监控、本地机器人样本 | `internal/control/{source_stats.go,source_geo.go,public_metrics.go,bot_policy.go,bot_personal.go}`、`internal/driver/source_stats.go` |
| 自助规则与权限边界 | `internal/control/selfservice_grants.go`、`internal/dashboard/assets/portal.js`、`internal/driver/selfservice_management.go` |
| 客户端示例 | `sdk/examples/{management_traffic.py,administrative_observations.py}`、`scripts/bench_management/admin_examples.py` |

本轮最初的对照构建在来源观测开启时使用最长 5 秒的续报间隔，节点授权在 15 秒后失效。单批最多 512 条，缓存达到一半时可提前请求交换，每秒最多一次此类唤醒。普通客户查看期间仍采用约 3 秒节奏，动态限速和严格额度反馈仍优先。此次调整不改变来源采集授权。已建立的 TCP 会话不能通过中途打开采集补回历史来源。开关对照使用相同的新建连接频率，各阶段都每秒建立两次新的本地 TCP 回显。

共用 `scripts/bench_management/` 下的实验工具。以下将可写结果放在新目录，既有原版和仅间隔组始终只读。复现需现有 Linux ARM64 容器环境、已拉取的 Alpine 3.24、Go 工具链和浏览器测试依赖。网络使用 Docker 内部网，容器无额外能力，不发布端口，管理页经宿主回环上的 `docker exec` 通道进入控制器的回环 HTTPS。旧结果以同一基础源版本和镜像为准。

```sh
T=bin/next-release/traffic
R=$T/recheck
mkdir -p "$R/bin"
cp -p "$T/old" "$R/bin/old"
python3 -B scripts/bench_management/build.py --out "$R/bin" next agent fleet buffer
GOMAXPROCS=2 go test -p 2 -race ./internal/control ./internal/node ./internal/spec ./internal/persist ./internal/plugins ./internal/ingress ./internal/geodata ./internal/driver -run '^Test(Communication|NotifyAfter|SourceStats|SourceGeo|Ingress|ControlledPlugin|Plugin|WidgetTrust|LiveBundle|OfflineIndex|OfflineSelection|OfflineTamper|SourceReport)'
python3 -B scripts/bench_management/run.py --bin "$R/bin" --out "$R/protocol" --versions next --parallel 6 --seconds 1800
python3 -B scripts/bench_management/run.py --bin "$R/bin" --out "$R/h1" --versions next --http1 --cases light --seconds 1800
python3 -B scripts/bench_management/run.py --bin "$R/bin" --out "$R/poll" --versions next --poll-only --cases light --seconds 1800
python3 -B scripts/bench_management/report.py --out "$R/results" "$T/reference" "$R/protocol"
python3 -B scripts/bench_management/report.py --out "$R/h1-results" "$R/h1"
python3 -B scripts/bench_management/report.py --out "$R/poll-results" "$R/poll"
python3 -B scripts/bench_management/scenarios.py --bin "$R/bin" --out "$R/features" --bots --seconds 180 --warmup 75
python3 -B scripts/bench_management/buffering.py --bin "$R/bin" --out "$R/proxies" --samples 20 --cut 12
python3 -B scripts/bench_management/transport.py --bin "$R/bin" --out "$R/transport" --samples 40
python3 -B scripts/bench_management/faults.py --bin "$R/bin" --out "$R/faults.json"
python3 -B scripts/bench_management/capacity.py --bin "$R/bin" --out "$R/capacity-short" --counts 100 500 1000 --modes real simulated
python3 -B scripts/bench_management/supplement_report.py --features "$R/features" --proxies "$R/proxies" --fleet "$R/capacity-short" --out "$R/results"
python3 -B scripts/bench_management/browser.py --bin "$R/bin" --out "$R/browser"
python3 -B scripts/bench_management/portal.py --bin "$R/bin" --out "$R/portal"
python3 -B scripts/bench_management/admin_examples.py --bin "$R/bin"
```

### 已完成的独立代理和直连补验

`verified/compat/next` 包含管理地址保护、carrier-check 及协议过滤与自定义目标的协商，SHA-256 见 `verified/compat.sha256`。旧控制器不会收到尚未协商的过滤计数及赠量字段，无法替换有本机限制的现有监听，仍可按原范围移除。严格解码与重协商测试见 `verified/filtered.log`。真实 SDK 管理登录与作用域读取见 `supplement-features/examples.log`。

| 管理路径 | 变更 / 有回执 | 通知 P95 | 完成拉取 P95 | Node 生效 P95 | 有效确认 P95 |
| --- | --- | --- | --- | --- | --- |
| HTTP/1.1 直连 | 40 / 40 | 1 ms | 3 ms | 4 ms | 8 ms |
| HTTP/2 直连 | 40 / 40 | 1 ms | 4 ms | 6 ms | 14 ms |
| HTTP/1.1 经延迟代理 | 20 / 20 | 见原始记录 | 见原始记录 | 见原始记录 | 275 ms |
| HTTP/2 经延迟代理 | 20 / 20 | 见原始记录 | 见原始记录 | 见原始记录 | 472 ms |

直连和新旧混用原始结果在 `verified/transport/{h1,h2,mixed}.json`。停用 SSE 后含实际 TCP 回显的变更分别用时 4.951 和 4.985 秒。控制器中断约 12 秒，重启后恢复在线和事件流分别用时 8.496 和 8.651 秒。控制器和 Node 使用同一 Linux 时钟，测量值不承诺公网时延。

`scripts/bench_management/buffer/main.go` 只接受受限网络内指定实验节点访问同批控制器，不解密业务或管理通信。每个方向每转发一个密文块注入 65 ms，无法等同为固定公网 RTT。另独立阻塞 HTTP/1.1 事件流下行，约 35.70 秒观察到轮询回退，约 37.87 秒观察到事件流恢复。期间变更靠例行交换和作业回执生效，未收到 SSE 时不会伪造通知延迟。HTTP/2 为共享密文连接，未单独拦截某个多路复用流。两种模式完全阻断代理至少 12 秒，每组有 20 次新建业务连接回显通过，放开后重连用时分别为 8.435 和 10.547 秒。原始结果见 `verified/proxies/{h1,h2}.json` 及 `verified/results/proxies.md`。节点、转接器和控制器网卡分别列示，转接器包含两段，因此不能把三处字节相加。

### 实际丢包、断路与管理网络切换

用单独的 Debian 12.15 ARM64 虚拟机和新建网络命名空间验证。命名空间内仅有两条通往本次控制器的 veth 和业务回环，无默认路由。第一条管理出口用 Linux netem 加入 80 ± 20 ms 延迟、2% 随机丢包。每次变更均重新建立业务连接，验证返回的 512 字节内容。再将该出口单向丢弃全部包约 32 秒，等待控制器判定离线，把管理路由切到第二条 veth，并检查原有 TCP 会话和一次待办作业的最终确认。未改宿主机路由、流控或防火墙。

| 轮次 | 变更确认 | 弱网丢包 | 确认 P95 ms | 完全阻断秒 | 旧连接回显次数 | 切路至 SSE 秒 | 切路至作业确认且回显秒 |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 初次复现 | 5/5 | 0 | 234 | 32.442 | 33 | 无法确认 | 95 秒超时 |
| 仅回收失效连接 | 40/40 | 9 | 403 | 33.188 | 33 | ≤15.964 | 15.915 |
| 恢复后立即核对 1 | 40/40 | 5 | 392 | 31.968 | 33 | 1.029 | 1.341 |
| 恢复后立即核对 2 | 40/40 | 5 | 474 | 31.765 | 32 | 0.518 | 0.822 |
| 恢复后立即核对 3 | 40/40 | 6 | 355 | 32.828 | 34 | 13.144 | 13.468 |

首轮仅做五次弱网变更预检，实际随机丢包为零。完全断路后，旧 HTTP/2 套接字持续被用于后续请求。切路后等待 95 秒仍未确认，控制器没有误报作业成功。第二轮主动回收承载超时请求的失效套接字，取消并等待旧事件读取器退出，恢复成功但仍有额外等待时间。此轮在确认后才复查事件流，因此时间为保守上界。第三轮起，仅在新认证事件流首次就绪后允许提前做一次核对，其余失败继续使用原有带随机抖动的指数退避。旧事件读取器不能把未完成事件交到新会话。后 3 轮 120 次弱网变更均获确认，P50 为 298 ms，P95 为 403 ms，最大 794 ms。恢复时长受重试和路由时机影响，不能承诺一秒内完成。

阻断期间控制器有时仍保留旧事件流记录，节点按独立心跳判定离线。此时已经发送的通知没有形成有效事件回执，作业按持久分配等待。表中「旧连接回显次数」仅计业务回环观察窗口。各轮又分别验证了阻断期间 28 次新建连接，切路后的作业确认依赖控制器核对及新端口实际回显；未把缺失的事件轨迹填成零时延。

- 相关实现为 `internal/node/{communication_recovery.go,communication_events.go,communication_schedule.go,node.go}`，回归为 `internal/node/communication_recovery_test.go`。旧连接隔离及退避竞态测试连续三轮通过，日志 `verified/recovery-race3.log`。
- 原始五轮细节在 `verified/path1.log`、`verified/path1/measurements.json`、`verified/path2/summary.json` 和 `verified/path{3,4,5}/summary.json`。分阶段记录两张管理网卡、业务回环、作业与连接状态及内核丢包读数。
- 独立权限与计量回归 `verified/boundaries2.log` 覆盖受限员工、读写 API 密钥、完整账户场景中的限额保留、跨 UTC 补报、旧实例用量归属、计数器重建、重绑和本地存储故障。第一次运行发现旧的独立驱动测试未提供当前必需的入口上下文。补齐测试夹具后通过。
- `verified/browser.log`、`verified/portal.log`、`verified/plugins.log` 复核真实浏览器的管理通信、普通客户和插件动作。两名客户共享一次采样，只收到各自线路的 5,120 和 2,048 字节，撤权、订阅超时和最终计量均正确。故障复测 `verified/faults.json` 重新验证旧库升级、断网恢复、删除后按原端口新建、回退及再次升级。原线路和新线路每向分别为 10,752 和 3,072 字节。
- 对明确使用旧协议的线路，门户显示暂无实时计量，并避免让其他入口为不完整结果保持提频。切回自适应后恢复实时读数。真实测试见 `verified/legacy-check/portal.log`。

```sh
D=bin/next-release/traffic/verified
GOMAXPROCS=2 go test -p 2 -race ./internal/node -run '^Test(Communication|ManagementRelay|Ingress)' -count=3
GOMAXPROCS=2 go test -p 2 ./internal/control ./internal/node ./internal/driver -run '^Test(CommunicationAdministrativeBoundaries|MeterRestart|MeterGap|QuotaRetained|QuotaDirection|QuotaConcurrent|QuotaClosed|LimitsDistinct|AdaptiveRealFlows|MeteredLateReports|LogicalUsageDedup|AccountLimitsPersist|EntryGateQuota|SharedQuota)'
python3 -B scripts/lab_linux/management_path.py --bin "$D/stable" --out "$D/path-repeat" --samples 40
```

最后一条命令仅适用于已经按 [Linux 实验说明](linux-node-lab.md) 授权并准备好离线 Debian 客机镜像的 Apple Silicon 环境。重建时运行 `python3 -B scripts/bench_management/build.py --out "$D/stable" next agent`，使用新的结果目录，保留原始证据。

### 2026-12-30 集成补验

首轮开发结果保存在 `results/`。本轮将原 `reference/` 的十八条完整原始和仅间隔记录与 `verified/protocol/` 的六个新协议窗口按场景配对。重新核对三个原始构建摘要和 Linux ARM64 镜像，旧记录未覆盖。全新一轮每组预热 75 秒，稳定测量至少 1,800 秒。集成版包含管理地址保护和 carrier-check 协商。程序摘要在 `verified/binaries.sha256`，汇总为 `verified/results/{tables.md,summary.json}`。

| 场景 | v2.2.0 | 仅均衡间隔 | 仅省流间隔 | 新协议 | 相对旧版减少 | 新协议控制器月出站 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 轻量空闲 | 166.426 | 85.840 | 49.315 | 25.935 | 84.4% | 9.13 |
| 完整空闲 | 204.732 | 104.329 | 58.066 | 26.620 | 87.0% | 9.17 |
| 空闲 100 条 | 173.537 | 88.449 | 49.913 | 26.576 | 84.7% | 9.33 |
| 活跃 10 条 | 209.199 | 100.669 | 56.665 | 49.900 | 76.1% | 15.82 |
| 活跃 100 条 | 540.949 | 212.400 | 114.476 | 60.940 | 88.7% | 15.80 |
| 1,000 条中 10 条活跃 | 209.602 | 100.986 | 57.134 | 49.814 | 76.2% | 15.77 |

单位均为十进制 GB，每月 30 天、100 台同类主机的线性估算。前四列为双向合计，最后一列为单独观察的控制器出站。空闲 100.06 B/s，满足轻量空闲低于 50 GB 的目标。100 条持续活跃时高于这一空闲预算。三个转发场景分别完成 18,000、180,000 和 18,000 次双向 512 字节回显，均无失败。相同构建的轻量 HTTP/1.1 加 SSE 为 120.50 B/s（31.235 GB），HTTP/2 关闭 SSE 为 95.25 B/s（24.689 GB）。见 `verified/{h1-results,poll-results}/tables.md`。

### 协商保护和管理路径修复后的重测

单独测试兼容性改动及切路恢复，未用它们覆盖原协议组。协商保护版 `ce06989c` 在 1,800.001 秒轻量空闲下测得每台 99.56 B/s，折算 100 台每月双向 25.806 GB。切路修复版 `3e6bd043` 在 1,800.002 秒轻量空闲下为 97.64 B/s，日收 2.982 MB、发 5.454 MB、合计 8.436 MB，月双向 1 / 100 / 1,000 台为 0.253 / 25.308 / 253.077 GB，100 台控制器出站 8.95 GB。后续各表只展示 SHA-256 前八位，完整值在 `verified/combined.md`。

以下为切路修复版。直连四个阶段都从作业轮到该节点时起算。前三项取 Node 实际记录的收件、拉取与生效时间，最后一项取控制器收到并核对该版本回执的时间。双方使用同一 Linux 系统时钟。停用 SSE 的结果还要通过新端口 512 B 回显。控制器停机约 12 秒后再启动，重连时间从启动计。两种 HTTP 的四十次变更均收到回执。

| 接入 | 通知 P95 ms | 拉取 P95 ms | 生效 P95 ms | 确认 P95 ms | 停用 SSE 后变更与回显秒 | 控制器重启后恢复秒 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| HTTP/1.1 | 1 | 3 | 5 | 7 | 4.970 | 6.831 |
| HTTP/2 | 1 | 3 | 4 | 8 | 4.976 | 7.686 |

通知时延满足健康网络下的 1 秒目标。经受限代理每向增加 65 ms 后，两种协议又各确认 20 次，P95 分别为 272 和 473 ms。单独阻塞 HTTP/1.1 事件下行时，例行交换完成作业并回显用时 4.002 秒，36.09 秒观察到轮询，38.22 秒恢复事件流。阻塞整个管理转接至少 12 秒，期间分别通过 22 和 21 次新建业务连接，解除后恢复管理分别用时 6.246 和 6.849 秒。新旧任一端混用都回退为 exchange，业务每向 512 B 通过。日志和数据在 `verified/post-recovery/{transport,proxies,proxies.md,faults.json}`，轻量重测在 `verified/{compat-idle,stable-idle}`。

### 两名客户、管理员与业务开关

`3e6bd043` 同一构建分别使用空闲和持续业务两组环境。每组启用完整模式，预热 75 秒，执行十二个 180 秒阶段。每组有三台真实 Node 和一台独立控制器。两名客户各获准查看 edge 的一条线路，east 和 west 用于观察未获订阅的设备。活跃业务每秒每条线路新建一个 TCP 回显，发送和接收各 512 B。各阶段间有短暂等待清理订阅。下表为入口 edge 的双向 B/s，不能代表其他节点的额外开销。

| 阶段 | 空闲 | 持续回显 | 最后续订至低频秒，空闲 / 活跃 |
| --- | ---: | ---: | ---: |
| 无人订阅 | 99.98 | 256.57 | — |
| 一人查看 edge | 338.07 | 526.65 | 17.739 / 15.058 |
| 一人查看 edge 和 east | 333.11 | 540.53 | 15.898 / 16.313 |
| 两名管理员查看 edge | 320.45 | 525.58 | 15.355 / 14.737 |
| 两名客户看各自线路 | 299.11 | 496.79 | 24.902 / 15.209 |
| 订阅结束后 | 110.81 | 289.33 | — |
| 三个业务开关全关 | 94.99 | 280.94 | — |
| B09 授权启用来源采集 | 205.56 | 418.63 | — |
| B10 发布两台主机 | 91.86 | 276.66 | — |
| D01 测试私聊查询 | 116.04 | 291.07 | — |
| B09、B10、D01 同开 | 198.93 | 417.55 | — |
| 恢复关闭 | 98.03 | 275.79 | — |

控制器每次仅对当前可见且获准的节点续订。查看两台时，空闲 east 和 west 分别为 343.15 和 109.97 B/s。仅两名客户看 edge 时，east 和 west 为 106.75 和 103.73 B/s。管理员看到的采样时间戳相邻间隔 P50 约 3.00 秒，P95 在 3.004–3.017 秒。最后一次续订后 12.018–12.312 秒观察到租约失效，14.737–24.902 秒看到所有节点恢复至少 5 秒间隔。恢复时间包括状态快照上报及观察端读数的等待。

来源授权和地域读取使用管理会话。B10 的两名独立访客只读别名和发布字段。D01 使用本地签发的测试绑定码，接收隔离网络的 Telegram 私聊格式消息，每段各查 12 次本人用量。没有供应商令牌，未向外发消息。客户授权实时视图只含自己的线路用量。空闲组每条线路准备时每向 512 B，后续无人转发。活跃组含准备、预热及阶段间流量，每条线路每向 1,174,016 B，实际收发和控制器最终计量相等。来源诊断有独立采样窗口，收发未加进账单。逐阶段网卡、时延和资源详见 `verified/features-{idle,active}1/{run.json,阶段名/}`。

**观察频率复核。** 两名客户持续查看自有线路时，初测每 2.5 秒取一次最新值，72 次观察得到间隔 P50 / P95 为 4.723 / 5.002 秒，同期网卡发送突发为 2.000 / 3.003 秒。两个读取之间若有多次更新，前一值会被覆盖。复测在相同构建下只把实验读取改为每 0.5 秒一次，360 次观察得到 P50 / P95 为 2.014 / 3.000 秒，最大 3.001 秒。网卡突发间隔分别为 2.001 / 3.001 秒，双向管理 477.17 B/s。两条线路每向各回显并入账 141,312 B，零失败。原组和复测并列，未改客户端默认刷新策略。证据见 `verified/customer-fast/`。

### 来源采集授权与空闲续报

开关矩阵的 B09 空闲 205.56 B/s 等价于 100 台每月 53.281 GB，三项同开的 198.93 B/s 等价于 51.563 GB，均高于 50 GB 空闲目标。此处采用完整模式并启用了可选诊断，单独核对与轻量无线路目标的差异。实际观察到每 15 秒还必须执行驱动就绪核对，空闲上限取 6 秒时，常出现约 6、6、3 秒的三次交换。8 秒上限允许第二次交换与已有核对合并，仍在 15 秒本地截止之前留出约 7 秒处置延迟。等待采集续期不会延长现场授权。未授权、没有入口及未支持这一能力的节点不采用 B09 调度。其他更快期限仍优先。

`internal/node/communication_schedule.go` 只在已获来源授权且进入空闲时采用 8 秒上限。活跃最长 5 秒，实时查看最长 3 秒。管理员设置较快的空闲周期时取较小值。积压达到上限一半后可唤醒控制器进行提前交换，同一节点每秒最多一次此类唤醒。失联时 `internal/driver/source_stats.go` 没有重新获权便清除缓存。受控 TCP 测试显示撤权前已连接的同一条流可以继续收发，新 TCP 和 UDP 也继续回显，均停止形成来源记录。真实时钟在 15.007 秒时观察到无人续期的内存记录、计时器与授权均已清空。测试采用原 15 秒期限，未缩短测试计时。

```sh
HOPAXIS_TEST_SOURCE_DEADLINE=1 GOMAXPROCS=2 go test -p 2 -race -count=1 -v ./internal/driver -run '^TestSourceStats'
GOMAXPROCS=2 go test -p 2 -race -count=1 ./internal/control ./internal/node ./internal/driver -run '^Test(Communication|SourceStats|SourceGeo|Ingress|PortalTemporarySupport|WidgetTrust)'
```

原始日志 `verified/source-budget/deadline-test.log` 和 `verified/source-budget/combined-core.log`。以上操作没有开放宿主网口或修改防火墙。

补验使用同一实际 Linux ARM64 构建的 `verified/source-budget/release-bin/next` 和 `agent`。默认策略为自适应，另外两次对照从正常管理接口仅对 edge 自定义 5 秒及 6 秒空闲间隔。其他参数沿用自适应，实验结束销毁控制器、证书、测试数据与网络。新二进制用 `--bin` 切换，产物写到新目录。按顺序运行以下命令即可保留各阶段。早期六秒及独立八秒构建的试验另存，复测当前工作树无需回改源代码。

```sh
T=bin/next-release/traffic
D=$T/recheck
S=$D/source-budget
python3 -B scripts/bench_management/build.py --out "$S/release-bin" next agent
python3 -B scripts/bench_management/scenarios.py --bin "$S/release-bin" --out "$S/release-five" --workload idle --phases B09 --idle-s 5 --warmup 75 --seconds 1800
python3 -B scripts/bench_management/scenarios.py --bin "$S/release-bin" --out "$S/release-six" --workload idle --phases B09 --idle-s 6 --warmup 75 --seconds 1800
python3 -B scripts/bench_management/scenarios.py --bin "$S/release-bin" --out "$S/release-idle" --workload idle --phases B09 --warmup 75 --seconds 1800
python3 -B scripts/bench_management/scenarios.py --bin "$S/release-bin" --out "$S/release-combined" --workload idle --phases combined --bots --warmup 75 --seconds 1800
python3 -B scripts/bench_management/scenarios.py --bin "$S/release-bin" --out "$S/release-active" --workload active --phases B09 combined --bots --warmup 75 --seconds 180
python3 -B scripts/bench_management/source_lease.py --bin "$S/release-bin" --out "$S/lease.json"
```

**同一集成构建的授权对照。** `9698291f` 在相同镜像上每组预热 75 秒。四次空闲对照各测 1,800 秒。5 和 6 秒组通过正式管理接口显式自定义，仅用于对照。观察端约每 2.5 秒读取一次控制器缓存，最近心跳间隔包含实际任务合并、主机调度和观察端可能跳过的中间样本。三项同开阶段有两名独立监控访客及 120 次隔离机器人查询。入口以外两台主机没有来源授权。

| 策略与场景 | 观察秒 | 入口双向 B/s | 每台日收 / 发 MB | 每月 100 台 GB | 可见心跳 P50 / P95 秒 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 自定义 5 秒，来源采集 | 1,800 | 203.787 | 8.418 / 9.190 | 52.822 | 5.001 / 6.200 |
| 自定义 6 秒，来源采集 | 1,800 | 199.112 | 8.229 / 8.974 | 51.610 | 6.000 / 6.023 |
| 自适应 8 秒上限，来源采集 | 1,800 | 151.307 | 6.083 / 6.990 | 39.219 | 7.989 / 8.584 |
| 自适应 8 秒上限，三项同开 | 1,800 | 151.854 | 6.127 / 6.994 | 39.361 | 7.970 / 9.028 |
| 活跃，来源采集 | 180 | 399.132 | 11.171 / 23.314 | 103.455 | 5.001 / 5.008 |
| 活跃，三项同开 | 180 | 417.190 | 11.851 / 24.195 | 108.136 | 5.001 / 5.008 |

自适应空闲来源采集的双向开销较自定义 5 秒减少约 25.8%。上述正常内网试验没有延长 15 秒权限截止。活跃时两条业务线路每条每向各 225,280 B，与正式计量一致。活跃组高于空闲目标。长时间弱网、其他任务和大量不同来源仍可能导致额外开销或诊断空白。

早期独立试验也按相同方法各观察 1,800 秒。六秒构建 `27b415c4` 的自定义 5 秒、默认 6 秒、三项同开分别为 205.568、198.101、201.129 B/s。八秒隔离构建 `fbd94075` 的空闲和三项同开分别为 148.592、150.933 B/s。在同版最终对照中重新核实，未把不同构建的差额当作同一项机制的精确收益。所有窗口见 `verified/source-budget/{idle-control,idle,combined,idle-eight,combined-eight,release-*}/run.json`。

### 100、500 和 1,000 个并发实例的长窗口

独立构建 `3e6bd043`，轻量模式。真实组在单个 Linux 进程内启动各自的 `Node.Run`，每个实例有独立证书、mTLS 会话、本地计量和 SQLite 数据目录。进程受限于 2 CPU、3 GiB 内存和 16,384 个打开文件，控制器另起容器，双方 `GOMAXPROCS=2`。集中登记后预热 65 秒，持续观察至少 660 秒。中断控制器至少两秒再启动，恢复从发出启动命令时算到所有实例在线、事件和增量基线齐备。各组每分钟核对存活率，抽样期间在线数、事件连接数、增量模式数与实例数相符，未见实例提前退出。

| 真实实例 | 稳态秒 | 每台双向 B/s | 按该组数量月双向 / 控制器出站 GB | 集中上线秒 | 全部恢复秒 | 控制器 CPU % | 控制器 RSS 峰值 MiB | 管理 TCP / 文件描述符峰值 |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 100 | 669.184 | 100.246 | 25.984 / 9.142 | 1.301 | 4.187 | 0.814 | 61.7 | 100 / 111 |
| 500 | 660.227 | 100.568 | 130.336 / 45.897 | 3.249 | 3.768 | 3.682 | 133.5 | 500 / 511 |
| 1,000 | 660.523 | 100.618 | 260.802 / 91.751 | 5.952 | 3.954 | 6.434 | 202.2 | 1,000 / 1,011 |

1,000 实例首次试验在 609.552 秒的已保存检查点仍全部在线。完成稳态后，控制器容器刚报告启动，实验观察端重新登录时遇到 TLS 握手 EOF。该轮缺少最终重连时间。保存了 `verified/capacity.log` 和 `verified/capacity/real-1000-attempt1.partial.json`，不将它计为成功。复测修正实验读取，在 TLS 未就绪时最多等待 10 秒，计时不重置。证书校验或凭据拒绝直接失败。重测在 0.195 秒再次遇到一次握手未就绪，0.691 秒已登录，3.954 秒全部恢复，详见 `verified/capacity-real1000-retry.log`。

数据库开销单列。真实组控制器稳态期间 Linux 进程累计写入分别为 113.46、650.34、1,393.75 MB，SQLite 含 WAL 与共享内存文件峰值 4.98、6.82、9.07 MB。当前每次有效上报都在事务中更新节点状态，包含最近心跳，控制器重启会使旧在线状态失效。按 1,000 实例这一轮计算约 2.11 MB/s 的进程写入，不能等同于数据库净增长、物理介质写入或网络开销。1,000 个节点实例进程的 RSS 峰值 481.7 MiB，1,000 个本地库合计峰值 1,416.57 MB，描述符峰值 6,006。应用请求累计器按各自上报时刻可见，在三组稳态前后的增量为 9,856、47,856、96,296，重试增量均为零。这里未计入集中重连阶段。

协议模拟组使用经过登记的独立 mTLS 连接和协议帧，不启动完整 Node 或节点 SQLite。仍为真实控制器与网络计数，稳态时间短于完整实例组。模拟端写入记录约每秒一次，末尾采样可能存在不到一个刷新周期的差异。重试包括停机和重连阶段。

| 模拟连接 | 稳态秒 | 每台双向 B/s | 集中上线秒 | 全部恢复秒 | 增量请求 P95 ms | 重试 | HTTP 错误 / 超时 |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 100 | 121.720 | 58.411 | 0.834 | 1.601 | 95 | 216 | 0 / 0 |
| 500 | 121.596 | 58.460 | 1.416 | 1.769 | 77 | 1,101 | 0 / 0 |
| 1,000 | 121.696 | 58.682 | 1.869 | 2.101 | 138 | 2,211 | 0 / 0 |

原始记录位于 `verified/capacity/{real,simulated}-{100,500,1000}.json`，详表在 `verified/results/fleet.md`。所有组在同一开发机上使用受限私网，另有独立隔离测试并行运行，时延会受共享机器调度影响。协议模拟结果、同进程真实实例和单节点线性外推适用不同场景。这些测量无法证明一千台物理设备、跨地域连接或混合大目录的生产容量。

### 清单恢复与已授权来源的复验

在 `9698291f` 增加停控、到期、重启及重新授权后，三轮均发现新产生的 512 B 诊断样本在 13 秒内不可见。专用隔离副本只输出存在性和计数，复现了驱动状态摘要引起的 409。当控制器刚重启而节点还没有到下一次 15 秒驱动检查时，首个完整状态没有新驱动清单。节点在下一次检查仍引用旧清单。控制器要求快照，绑定一次性票据的来源诊断按原隐私约束不重放。该情况可能造成诊断缺口。测试阶段的计量批次是独立持久化记录。

修改 `internal/node/communication_pulse.go`，在强制建立新基线而本轮没有有效驱动或外部服务报告时，清除对应的旧摘要引用。下次到期做真实检查，首次发完整报告，之后才能压缩。驱动实际检查间隔、授权截止、诊断重放规则和正常稳态都不变。新增 `internal/node/communication_snapshot_test.go` 同一用例前后分别失败和通过，节点竞态回归连续三轮通过。

隔离修复构建和 `bd8b6ee0` 两次真实重启验证通过。后两次最初从空闲唤醒到实验管理端观察到 512 B 双向回显用时 213、367 ms。撤权、继续转发和再次授权后只见新的 1,024 B。停控 16.342、16.519 秒，期间每向仍转发 3,072 B。控制器重启后采集维持关闭，重新授权仅见新 512 B。最后一轮又观察 6 秒，未看到旧来源回流。全程每向应计和实际入账都是 7,168 B。

- 初始失败在 `verified/source-budget/lease{,2,3}.log`。受限测试日志 `verified/source-budget/debug/trace.log` 仅含开关、匿名计数和错误阶段，记录 `LAB_SOURCE-reset-kernel true`。调试副本未用于性能数据。
- 变更前后测试在 `verified/source-budget/fix-recovery/{old.log,fixed.log,controlled.json}`。实际构建两轮在 `verified/source-budget/restored{,2}.json`，竞态与静态校验在 `verified/source-budget/restored-race.log` 和 `verified/after-inventory/vet.log`。
- `bd8b6ee0` 的 HTTP/1.1 与 HTTP/2 直连各 40/40 次生效，通知、拉取、生效和有效回执的 P95 分别为 1 / 5 / 6 / 9 ms、1 / 4 / 6 / 12 ms。关闭 SSE 后含新端口回显耗时 4.986、4.970 秒，控制器重启恢复 7.567、7.603 秒。新旧互连都回退到有真实回显的 exchange。
- 每向延迟 65 ms 的受限代理各验证 20 次，确认 P95 为 273、424 ms。HTTP/1.1 缓冲时作业及回显用时 3.964 秒，36.01 秒观察到回退，38.15 秒观察到流恢复。完全切断代理后两种协议均通过 21 次新连接回显，放开后恢复 5.501、8.143 秒。见 `verified/after-inventory/{transport,proxies,proxies.md}`。

- 同一 `bd8b6ee0` 版本的旧库迁移补验首次在重启后重新登录时也遇到一次 TLS 握手 EOF。将容器启动时的受限等待读取提取为 `scripts/bench_management/cluster.py` 的 `login_when_ready`。复测在重启后第 0.083 秒记录一次握手未就绪，随后成功。旧线路每向 10,752 B、新线路每向 3,072 B，跨版本和回退后都一致。原始日志见 `verified/after-inventory/{faults.log,faults-retry.log,faults.json}`。

### 汇总复现

以下在「本轮联动补验的代码位置」中构建好 `$R/bin`、运行六组协议窗口以及 HTTP/1.1 和轮询对照后执行。来源授权的四组长窗口和一组活跃验证使用上文的 `release-*` 命令。在新建目录中复测时，不需要刻意引入已修复缺陷。历史对照只在对应的旧证据仍存在时列出。新结果会随硬件、调度和构建实际变化。

```sh
T=bin/next-release/traffic
R=$T/recheck
B=$R/bin
P=$R/post-recovery
mkdir -p "$P"
python3 -B scripts/bench_management/scenarios.py --bin "$B" --out "$R/features-idle1" --workload idle --warmup 75 --seconds 180 --bots
python3 -B scripts/bench_management/scenarios.py --bin "$B" --out "$R/features-active1" --workload active --warmup 75 --seconds 180 --bots
python3 -B scripts/bench_management/scenarios.py --bin "$B" --out "$R/customer-fast" --workload active --phases customers --sample-ms 500 --warmup 75 --seconds 180
python3 -B scripts/bench_management/transport.py --bin "$B" --out "$P/transport" --samples 40
python3 -B scripts/bench_management/buffering.py --bin "$B" --out "$P/proxies" --samples 20 --cut 12
python3 -B scripts/bench_management/faults.py --bin "$B" --out "$P/faults.json"
python3 -B scripts/bench_management/capacity.py --bin "$B" --out "$R/capacity" --modes real --counts 100 500 1000 --seconds 660 --warmup 65
python3 -B scripts/bench_management/capacity.py --bin "$B" --out "$R/capacity" --modes simulated --counts 100 500 1000 --seconds 120 --warmup 0
```

长窗口写入 `$R/capacity`，与前面的短窗口 `$R/capacity-short` 分开。路径切换测试要求已准备好专用离线虚拟机，完整步骤见上文。下列脚本仅操作按实验规范新建的临时设备。

```sh
for i in 3 4 5; do
  python3 -B scripts/lab_linux/management_path.py --bin "$B" --out "$R/path$i" --samples 40
done
python3 -B scripts/bench_management/combined.py --root "$R" --reference "$T/reference" --out "$R/combined.md"
python3 -B scripts/bench_management/chart.py --root "$R" --out "$R/overview.svg" --png "$R/overview.png"
```

本机不同开发阶段的完整原始记录保存于 `bin/next-release/traffic/verified/`。汇总入口为 `python3 -B scripts/bench_management/combined.py --out bin/next-release/traffic/verified/combined.md` 及 `python3 -B scripts/bench_management/chart.py --out docs/next-traffic.svg`。月推算只适用于同等持续负荷，不含未在窗口发生的跨地域额外代理、频繁注册、数据库迁移或海外供应方通知。

### 补充界面与恢复验证

`44195da9` 的 Linux 控制器和节点使用进入原生根路径兼容验证的同一份面板资源。真实浏览器实测管理端登录、全局和单机设置、两个节点批量切换轮询、清除覆盖和双管理员采样合并。观察端约 12.17 秒看到订阅失效，业务回显继续。门户在旧协议下不持有无效订阅。切回支持实时的协议后，两名客户看到相同采样时刻、各自服务的累计收发 5,120 B 与 2,048 B，跨账户和混合权限读取失败，撤权与超时没有重复收费。SDK 管理会话示例完成核验和权限检查。见 `verified/after-inventory/{browser.log,portal.log,admin-examples.log}`。这些验证发生在后续应用市场入口文案改动之前。

下列是独立清单恢复验证的完整命令。使用相同工具但另起工作目录，保留原观察窗口。用例要求在根目录运行，`$T/old` 为前文指定的 v2.2.0 原始构建。

```sh
T=bin/next-release/traffic
R=$T/recheck
A=$R/after-inventory
B=$R/final-bin
mkdir -p "$A" "$B"
cp -p "$T/old" "$B/old"
python3 -B scripts/bench_management/build.py --out "$B" next agent fleet buffer
python3 -B scripts/bench_management/run.py --bin "$B" --out "$A/idle" --versions next --cases light --seconds 1800 --parallel 1
python3 -B scripts/bench_management/capacity.py --bin "$B" --out "$A/capacity" --modes real --counts 1000 --warmup 65 --seconds 660 --restore-seconds 65
python3 -B scripts/bench_management/transport.py --bin "$B" --out "$A/transport" --samples 40
python3 -B scripts/bench_management/buffering.py --bin "$B" --out "$A/proxies" --samples 20 --cut 12
python3 -B scripts/bench_management/faults.py --bin "$B" --out "$A/faults.json"
python3 -B scripts/bench_management/source_lease.py --bin "$B" --out "$R/source-budget/restored2.json"
python3 -B scripts/bench_management/browser.py --bin "$B" --out "$A/browser"
python3 -B scripts/bench_management/portal.py --bin "$B" --out "$A/portal"
python3 -B scripts/bench_management/admin_examples.py --bin "$B"
python3 -B scripts/bench_management/combined.py --root "$R" --reference "$T/reference" --out "$R/combined.md"
```

### 1,000 实例恢复后继续观察

同一 `bd8b6ee0` 控制器配套运行独立的实际 Node 实例。首轮额外试验在 6.595 秒完成登记，预热 65 秒后，观察端等待管理接口超过 15 秒并超时，未能取得第一个稳态读数。试验当时有其他编译与模拟器任务，不能据此断定唯一原因。日志在 `verified/after-inventory/fleet.log`。复测保持读取超时、实例数、容器资源上限及预热条件不变。

复测从集中启动到全部登记用时 16.456 秒，稳态 665.226 秒，每台 101.179 B/s。1,000 台月双向按该窗口约 262.255 GB。控制器 CPU 10.225%，RSS 峰值 220.3 MiB，进程写入 1,417.31 MB，库含 WAL 峰值 9.04 MB。稳态十个检查点均为 1,000 个在线实例，最近累计重试为零。各次管理视图读取耗时 79–1,149 ms，包含测试端建立连接与解码时间。

从发出启动命令起，0.319 秒时一次观察端 TLS 握手未就绪，0.847 秒已登录，4.728 秒全部实例恢复。此后继续观察 65.228 秒，在 13 个检查点上均为 1,000 个在线节点、1,000 条事件连接和 1,000 份增量基线。停控后节点累计重试为 2,000 次，此观察期间没有继续增加。观察时间包括首次管理读取，两个进程的网卡首尾差分别覆盖 64.883、64.855 秒，已在明细表单列。见 `verified/after-inventory/{fleet-retry.log,capacity/real-1000.json}`。这一轮未复测 100、500 和协议模拟，不能用本轮数据替换前一轮的完整矩阵。

### 清单修复后单节点复核

`bd8b6ee0` 另起轻量模式、无线路、无实时订阅的 HTTP/2 与 SSE 对照。2026-12-30 08:31:56 至 09:01:56 UTC 稳态时长 1,800.002 秒，Node 的 eth0 实际接收 65,656 B、发送 120,643 B，合计 103.499 B/s。单台日收 3.151 MB、发 5.791 MB，线性推算每月 1 / 100 / 1,000 台双向分别为 0.268 / 26.827 / 268.270 GB。控制器单列出站按 100 台约 9.45 GB。与原 24 个窗口分开列示，未替换同组对照。

最后收到的节点应用计数器覆盖约 1,820 秒，含部分预热，累计 282 次请求、6 个批次、0 次重试、0 次重连。其累计 TLS 收发 30,376 / 70,824 B，包含范围和时钟与稳态网卡读数不同。预热和首次登记单列。源记录位于 `verified/after-inventory/idle/next-light/`。生成明细前后核对了 24 个基准窗口、两组各 12 个开关阶段的 1,728 次观察、四个同构建来源测试的 2,880 次观察、240 次直连与 120 次延迟代理确认，以及修复后的三轮切路和两轮重新授权。核对结果保存在 `verified/evidence-final.log`。
