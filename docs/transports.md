# TCP 传输选项与可选转发驱动

在「线路模板」选择转发内核和协议。新建线路时也可在内联模板中设置。预览里需确认受影响的入口与共享路径。已有连接可能在更新时断开。控制器只下发当前 Node 需要的监听，不安装系统工具。升级控制器后还需升级对应 Node。

## 传递真实客户端 IP

选择 TCP，在「TCP 透传与加密」展开设置。[PROXY Protocol](https://www.haproxy.org/download/2.9/doc/proxy-protocol.txt) 有两个独立方向。

- **接收**　假设只有负载均衡器 `192.0.2.10` 连接入口，在「可信 PROXY 上游」填写 `192.0.2.10`。在「允许访问入口的来源」填写真实客户端 IP 或网段。入口先检查连接来源是否为可信代理，再检查头部声明的原始 IP。来源 IP 数与并发限制同时按原始客户端执行。只信任由自己管理且能校验来源的代理，禁止 `/0`。该入口不再接受普通 TCP 客户端直接连接。
- **发送**　若客户端直连 HopAxis，可信上游留空，在「向落地传递真实 IP」选择 v1 文本或 v2 二进制格式。目标必须支持所选格式。若同时开启了接收，发送时保留可信头中的源与目的地址。不要开放允许其他机器直接伪造头部的落地端口。
- **多跳**　只在首个入口执行接收和发送，后续自管中转按字节流传递。各中转自己的网络来源限制仍按实际上一跳校验。GOST 共享中转不解析内部的 PROXY 头。
- **校验**　只解析 v1 的 TCP4、TCP6 或 v2 的 PROXY 命令及 TCP/IPv4、TCP/IPv6 组合。v1 最长 107 字节，v2 总长最多 536 字节，跳过附加信息。缺失、超时、非法头、协议不符和来源不受信都关闭连接。计量、动态限速与入口配额计算应用数据，不包含由系统插入的头部。

模板中的可选 `transport` 示例。省略整个对象则保留原有行为。

```json
{
  "proxy_receive": true,
  "proxy_trusted": ["192.0.2.10"],
  "proxy_send": "v2"
}
```

## 目标 TLS、WSS 和 Fast Open

- 填写 `tls_server_name` 后，入口在既有业务路径上向目标发起 TLS 握手，最低 TLS 1.2，使用系统根证书校验该名称。请确认最终目标实际终结 TLS。私有 CA 需预先在入口主机或容器中建立信任。内置 GOST 共享隧道原有的独立身份验证仍然生效。
- 另填 `websocket_path`（如 `/stream`）时，目标须提供能够收发二进制消息的 WSS 服务。禁止查询参数、重定向和额外拨号。打开向落地发送 PROXY 时，头写在已解密、解除 WebSocket 封装后的字节流内。WSS 不提供 TCP 半关闭语义。
- 这两项不会替目标部署服务，也不会终止客户端已有的 TLS。普通 HTTPS 透传请留空，避免重复封装。
- `fast_open` 仅设置 Linux 入口 TCP 监听套接字，要求 Node 报告 `fastopen`，由管理员预先开启 [TCP Fast Open](https://man7.org/linux/man-pages/man7/tcp.7.html) 服务端能力。Node 不修改系统开关。实际生效还取决于客户端和网络，仅适用于能安全处理早期数据重放的应用。
- 传输选项要求模板选择 TCP，不能应用于双协议监听、单独 UDP 或内核 NAT。设置后需所有入口都上报 `transport-v1` 能力。

## 额外 Linux 驱动

| 驱动 | 能力 | 部署要求 |
| --- | --- | --- |
| `nginx` | TCP、UDP、TCP + UDP | 安装 [Nginx Stream](https://nginx.org/en/docs/stream/ngx_stream_proxy_module.html) 模块。程序从 Node 的 `PATH` 或 `HOPAXIS_NGINX` 指定的绝对路径读取 |
| `socat` | TCP、UDP、TCP + UDP | 安装含相应功能的 [socat 1.x](https://manpages.debian.org/bookworm/socat/socat.1.en.html)，可通过 `HOPAXIS_SOCAT` 指定程序绝对路径 |
| `iptables` | IPv4 TCP、UDP、TCP + UDP | 需 Linux `iptables`、`iptables-restore`、网络管理权限、已允许 IPv4 转发和对应的转发过滤策略，显式启动 Node 参数 `--enable-iptables` 或 `HOPAXIS_ENABLE_IPTABLES=1` |

Nginx 使用单独配置和独立前台实例，不改系统 Nginx 配置。动态模块从常见的系统模块目录读取。域名在外置 Nginx 启动时解析，地址变更后需重启对应监听。socat 对 TCP 连接和 UDP 来源会话分别启动子进程，双协议会维护两个独立的本机进程。上线前核对进程数与文件句柄预算，UDP 会话空闲 65 秒后关闭。只有节点声明 `socat-udp-v1` 时才可下发 UDP 或双协议。任一进程意外退出会触发该监听整体恢复。两者均只在回环接口随机端口监听，由 Node 在外层执行来源校验和限速。务必将外置程序、模块和所在网络命名空间置于可信管理范围。缺少依赖或实际绑定失败均拒绝该组合。默认无特权容器不包含以上可选工具。

iptables 仅允许具体的本机 IPv4 和非本机固定 IPv4 目标。[iptables](iptables-meter.md) 和 [nftables](nat-meter.md) 均可选双向 IP 层计量。两者均不支持限速或配额。仅管理以单个数据目录标识的私有链及对应钩子，使用 [iptables-restore --noflush](https://man7.org/linux/man-pages/man8/iptables-restore.8.html)，不会清空系统表。变更过程中暂时阻止受影响端口的业务。正常关闭后移除私有规则，异常退出请用原数据目录启动并核对。已建立连接可能受连接跟踪缓存影响。不要将同一端口同时分配给系统其他 NAT 工具。

## 验证

```sh
go test -race ./internal/driver ./internal/planner
sh internal/driver/testdata/linux.sh
```

后者使用临时 Docker 网络，仅路由测试容器有网络管理权限。Linux ARM64 隔离环境已验证 Nginx Stream、socat、Realm 和 GOST 的真实转发与进程恢复、两套 NAT 的双向回显、来源拒绝、私有规则自愈和撤销。另用单独网络命名空间验证了 Fast Open 套接字开启。该测试未测量公网 TCP 握手优化幅度。
