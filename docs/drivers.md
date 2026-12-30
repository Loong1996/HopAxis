# HopAxis Node 转发驱动

转发只由 Node 进程执行。即使控制器和转发机位于同一台服务器，仍应另起 Node，使用独立的持久化目录。一般选 `native`。仅当需要兼容现有转发程序或复用 IX 隧道时，再在[线路模板](routing.md)中选择对应驱动。

| 模板驱动 | Node 必须上报的能力 | 适用范围 |
| --- | --- | --- |
| `native` | `native` | 内置 TCP、UDP、多跳，支持 IPv4、IPv6 和目标域名 |
| `realm` | `realm` | Linux 外置 Realm 2.9.6，固定下一跳 |
| `gost` 直连 | `gost` | Linux 外置 GOST 3.3.3，固定下一跳 |
| `gost` 经自管 IX | 各节点均有 `gost-relay`，多级及组合策略另见[入口能力](api.md#核对计划和节点能力) | 内置 GOST Relay + TLS 1.3，共用出口 TCP 端口，同时承载 TCP 和 UDP 业务 |
| `nftables-managed`、`iptables-managed` | 同名能力 | Linux 本机 Netfilter 入站转换和 Node 计费、限速与授权 |
| `nftables` | `nftables`，可选 `nft-meter-v1` | 显式启用的 Linux IPv4 DNAT 加回程地址转换，支持 IP 层计量 |
| `nginx` | `nginx` | Linux Nginx Stream，TCP 与 UDP |
| `socat` | `socat` | Linux 外置 socat，TCP、UDP 或双协议。UDP 需节点声明 `socat-udp-v1` |
| `iptables` | `iptables`，可选 `ipt-meter-v1` | Linux IPv4 NAT，支持[双向计量](iptables-meter.md)，不支持限速或配额 |
| `fxp-v1`、`fxp-v3` | 对应的 FXP 驱动名 | [已授权的外部 FXP 程序](fxp.md)，Linux 支持固定路径、多跳和多出口。V3 的 TCP 默认 TLS，可选两端明确授权的 HTTP 或 WebSocket 明文握手 |
| `fxp-v2udp` | `fxp-v2udp` | 外置 FXP 的 UDP 纠错模式，TCP 与双协议要求两端 `fxp-v2-stream-v1`，见 [FXP](fxp.md) |
| `external` | `external` | [本机固定传输服务](managed-transport.md)，按本机清单精确授权目标、协议和回环端口 |

多落地支持内置直连和 GOST 正向自管隧道（含固定多跳、备用中转和多出口），按[调度策略](targets.md)为每条新会话选择目标。参阅[额外驱动及 TCP 传输](transports.md)、[多出口和反向隧道](policies.md)以及 [WireGuard 出站](wireguard.md)。

控制器检查节点能力，Node 再核对配置与实际绑定结果。TCP 和 UDP 双协议监听必须全部成功。缺少内核、占用端口或无法建立来源限制时，Node 会拒绝本批变更并尝试恢复原监听。无关监听继续运行，已有来源和目标集合只扩大时可保留共享中转连接。收窄授权、换目标、调整限速或计量会重建受影响的监听，可能中断原连接。健康检查与业务可达性分开，成功绑定不代表目标在线。

## 如何选择

普通 TCP/UDP 直连可先用内置驱动。面板中的 Realm 会在节点执行来源准入、限速与可选计量后，再经本机连接交给 Realm。独立运行 Realm 的吞吐不能直接套用到托管路径。详见[三条路径的同机对照与复测方法](bench-realm.md)。

## 安装可选内核

内置转发和共享隧道不需要外部程序。Linux 上可用随附脚本下载并核对两个可选内核。输出目录需要可写，不能已含同名文件。将 `arm64` 改成实际目标架构，还可用 `amd64` 或 `armv7`。

```sh
sh scripts/fetch-drivers.sh arm64 ./drivers
export HOPAXIS_REALM="$PWD/drivers/realm"
export HOPAXIS_GOST="$PWD/drivers/gost"
```

脚本依赖 `curl`、HTTPS 根证书、`tar` 和 `sha256sum` 或 `shasum`，先核对上游发行包的固定 SHA-256，再提取指定文件。可在联网机器执行后，把输出目录完整复制至无公网的 IX。实际运行时给 Node 指定可信程序的绝对路径，或使用 `--realm`、`--gost`。省略时从 Node 的 `PATH` 查找。替换程序后重启 Node 并检查上报的版本能力。

外置模式下，每条监听由 Node 处理客户端连接、来源校验、限速和可选计量，再通过本机回环连接一个受监管的内核进程。进程只绑定随机的 `127.0.0.1` 端口。Node 在 Linux 下用 `/proc` 核对该进程实际持有预期的 TCP、UDP 套接字。进程异常退出后约每 2 秒尝试恢复。内核程序、工作目录和同一网络命名空间必须可信，其他本机进程也能访问内部回环端口。不要给这些内部端口设置公网映射。大量监听会增加进程数、内存、文件描述符和回环流量，建议先在目标部署环境压测。

## 共享出口

正向 GOST 支持[固定多跳、显式中转候选和多出口](policies.md)。按需选择 [WSS、复用 TLS 或复用 WSS](gost-carriers.md)，各端需要相同的承载能力。下文描述默认模式。

GOST 共享隧道使用[官方 Relay 协议库](https://github.com/go-gost/relay/tree/v0.7.0)和 [Relay over TLS](https://gost.run/tutorials/protocols/relay/)。每个 TCP 连接或 UDP 来源会话建立一条 TLS 流。不同业务复用出口监听端口。入口验证隧道 CA 和服务器名称，出口验证来源、凭据、协议与准确的目标主机和端口。仅允许受权的连接请求，拒绝远端监听、任意目标与本地设备访问。凭据和出口私钥随授权配置下发，应保护控制器和节点的数据目录、备份。UDP 经过 TCP 封装，丢包链路的时延特性会变化。

## 限速和计量

- 上传指客户端发往目标，下载指返回客户端。`up_mbps`、`down_mbps` 是十进制 Mbit/s，0 表示不限。一个入口所有 TCP 连接与 UDP 会话共享监听上限。Node 上所有受管监听再共用节点上限。不同前置各自限速，节点上限不包含其他进程和管理连接。
- TCP 用令牌桶控制写入节奏，UDP 超限按整包丢弃。允许的短时突发按 10 毫秒配额和一个最大 UDP 数据报中的较大值计算。协议头、封装、重传和内核缓存会造成带宽波动。建议在供应商 QoS 阈值下留余量，再按网卡实测调整。
- 限速不要求开启端口计量。未开启计量或限速的方向直接使用系统支持的 TCP 流复制。常规入口统计成功写出的有效载荷。共享出口统计 TLS 流收发字节，含握手和封装。同一条线路只将入口计入业务总量，不能再加中转或网卡读数。
- 每台 Node 最多同时处理 32768 个 TCP 会话、4096 个 UDP 会话，UDP 队列按来源最多 64 包，全机待发送缓存上限 32 MiB。UDP 会话空闲 60 秒后回收。系统资源限制可能更早生效。

## Netfilter 计费转发

在「线路模板 → 转发内核」选「nftables · 计费转发」或「iptables · 计费转发」，对应 `nftables-managed` 和 `iptables-managed`。保持与下文相同的 Linux 本机内核授权。需指定本机非回环的 IPv4 入口，每个模板直接连接落地。客户可用套餐授权的地址、域名、随机入口端口，使用域名时须同时符合自助规则与全部解析地址检查。支持节点动态带宽、单线限速、账户并发和共享流量池。开通套餐前请先启用模板入口计量并确认节点在线。

内核只把该入口的外部连接做 DNAT 到 Node 绑定的专用套接字，按连接跟踪中的原始地址和端口限制直接访问。Node 保留公开端口，在每个 TCP 连接和 UDP 会话建立前进行来源检查，再按速率、额度与有效期放行。计量口径为转发的有效载荷，内核不会重复计入 IP 报文长度。每种协议会多使用一个本机临时端口。防火墙还须允许这类从已授权入口转换后的入站连接。不要在公网放行整个临时端口段。请从另一台已授权主机测试，主机自身发出的连接不经过入站 DNAT。

旧的纯内核模板继续按原路径转发，按需计量 IP 包。切换模式需重建监听，会中断已有会话。建议在旧会话排空后切换并验证新连接。隔离测试 `sh scripts/test_managed_nat.sh` 使用专用 Docker 网络和临时路由器，验证来源、直接访问内部端口被拒、账户总量、双协议耗尽停服和清理。不会修改宿主机的转发设置。

## nftables

只有在受控的独立 Linux 网络环境中才建议使用。需要 `nft`、`NET_ADMIN` 和管理员已启用的 IPv4 转发，并由管理员放行对应的转发链。Node 启动时加 `--enable-nft` 或设置 `HOPAXIS_ENABLE_NFT=1`。本驱动不修改系统转发开关，不清空其他表。Docker 使用独立网络命名空间时，`bind` 必须是容器实际拥有的地址。

只支持本机明确的非回环 IPv4、固定远端 IPv4、IPv4 来源和外部进入的连接。支持可选的[双向 IP 层计量](nat-meter.md)，拒绝节点或入口限速、会话限制和配额。Node 保留对应的 TCP/UDP 端口，使用私有表进行来源过滤、[DNAT 和 masquerade](https://netfilter.org/projects/nftables/manpage.html)。不要与其他 NAT 规则争用同一地址和端口。既有连接可能沿用连接跟踪记录直到超时。正常退出会移除私有表，异常退出后应使用原数据目录重新启动并核对规则。

## 回归与许可

```sh
go test -race ./internal/driver
sh internal/driver/testdata/linux.sh
```

第二条使用 Docker 临时网络与独立容器，只有测试路由容器拥有 `NET_ADMIN`。默认下载并校验测试内核，也可通过 `HOPAXIS_TEST_BIN` 指向已核验的程序目录。测试包含外置转发、崩溃恢复、官方 GOST 客户端与内置共享出口互通、授权与拒绝、NAT 表恢复和撤销。

[Realm 2.9.6](https://github.com/zhboner/realm/releases/tag/v2.9.6) 随附 [MIT 许可](../internal/driver/LICENSE.realm)。[GOST 3.3.3](https://github.com/go-gost/gost/releases/tag/v3.3.3) 和内置 Relay 库使用同一份 [MIT 许可](../internal/driver/LICENSE.gost)。分发相应程序时保留这些许可和版权声明。
