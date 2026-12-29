# FXP 自管单跳转发

入口、出口均为同一管理方控制的 Linux Node 时，可使用外置 `forwardx-fxp`。每条路径有一个自管出口和一个固定落地。HopAxis 不打包或下载 FXP，也不需要运行 ForwardX 面板。请按上游许可单独取得并核验可信程序。

## 已验证的组合

| 模板驱动 | 业务协议 | 入口到出口需放行的端口 |
| --- | --- | --- |
| `fxp-v1` | TCP、UDP、双协议 | 业务所用的 TCP 或 UDP，双协议需同时放行 |
| `fxp-v2udp` | UDP。两端均有 `fxp-v2-stream-v1` 时可选 TCP 或双协议 | UDP，使用上游内置的自适应前向纠错（FEC） |
| `fxp-v3` | TCP、UDP、双协议 | TCP 默认使用 TLS，可选 HTTP 或 WebSocket 握手。UDP 使用 FXP 数据报。双协议需同时放行 TCP 和 UDP |

本次使用 [ForwardX v2.3.313](https://github.com/poouo/Forwardx/releases/tag/v2.3.313) 随附的 FXP 2.2.126，在断网 Linux ARM64 容器验证 13 种组合。此前 2.2.125 的 TCP 承载测试失败。入口和出口只有在本地已授权且可执行文件摘要匹配本版已知官方 ARM64 或 AMD64 制品时才声明 `fxp-v2-stream-v1`，AMD64 尚未在原生主机实测。其他版本及自编译程序仍只允许 V2 的 UDP 业务。

## V3 的 TCP 连接类型

已有模板保持原有 TLS 配置，无需重新下发。新建或编辑「线路模板」时，选择 FXP V3 和 TCP 或双协议，即可选择 TCP 连接类型。UDP 始终使用 FXP 数据报，没有外层 TLS。仅 UDP 的模板请省略 `fxp_v3_transport`。

| 模板字段 `fxp_v3_transport` | 入口和出口所需的能力 | 用途 |
| --- | --- | --- |
| 省略或 `tls` | `fxp-v3` | 默认。TCP 外层采用 TLS |
| `http` | `fxp-v3` 和 `fxp-v3-http-v1` | 明文 HTTP 握手 |
| `ws` | `fxp-v3` 和 `fxp-v3-ws-v1` | 明文 WebSocket 升级握手。升级后传送 FXP 数据，不兼容通用 WebSocket 客户端 |

**明文握手只能用于已隔离的可信网络。** HTTP 和 WebSocket 模式没有外层 TLS，链路上的其他参与者可以看到握手信息。FXP 仍使用链路密钥。仅在确认入口、出口及两端之间的网络均由自己管理时，才在两端 Node 的进程环境中额外设置 `HOPAXIS_FXP_V3_PLAINTEXT=yes` 并重启。该授权覆盖本机的两种明文外层，仍需满足下文三项基础授权，且程序摘要必须匹配已知 2.2.126 制品。

在模板中确认风险后，预览会标出连接类型和缺少能力的节点。下发时控制器检查两端上报的能力，包括新入口复用的出口。Node 在接收配置和重新启动外置进程前检查本机授权。连接失败时不会尝试其他类型。切换类型会更换出口链路标识和密钥，可能中断现有连接。撤销授权前，请先将相关模板改回 TLS 并确认下发成功，再移除两端环境变量并重启。

## 启用前核对信任范围

- **只授权互信节点。** 入口和出口使用同一链路密钥。出口的普通 UDP 数据报按本地规则编号匹配固定落地。官方出口对 TCP 采用通过认证的入口在握手中指定的目标，不能独立强制执行面板中的落地限制。持有密钥的入口若失陷，可能借出口访问其他地址。请在出口网络层限制出站，只允许已批准的落地地址、端口和必要的管理连接。无法做到时不要启用 FXP。
- **隔离本机。** Node、外置程序及其网络命名空间必须可信。子进程和内部转发使用随机的 `127.0.0.1` 监听端口。同一网络命名空间内的进程可以直接连接这些端口，绕过外层来源限制、计量和限速。不要与不可信工作负载共享该网络，也不要映射内部端口。
- **保护凭据。** 控制器按链路生成密钥，仅在相关 Node 的授权配置中传递。外部程序只接收独立运行所需的配置，Node 用匿名管道传入，不在命令行、环境变量或临时文件中写入密钥，也不转发子进程输出。请保护控制器与 Node 的数据目录、备份和进程访问权限。

## 配置和验收

1. 在两台 Node 分别安装与本机架构匹配的程序，限制程序及所在目录的写权限。核对可信发布记录或受控构建的 SHA-256。容器中以只读方式挂载可执行文件，确认容器用户有读取和执行权限，且可读 Linux 的 `/proc`。
2. 在两端的 **Node 进程环境** 中配置下列变量。请替换路径和摘要，确认运行时及全部对端均可信并已限制出口网络访问后再设置最后一项。

   ```sh
   export HOPAXIS_FXP=/opt/forwardx/forwardx-fxp
   export HOPAXIS_FXP_SHA256='<本机可信程序的 SHA-256，共 64 个十六进制字符>'
   export HOPAXIS_FXP_TRUSTED_PEERS=yes
   ```

3. 重启两端 Node，检查双方是否都上报 `fxp-v1`、`fxp-v2udp`、`fxp-v3`。省略授权、使用相对路径、文件不可用或摘要不匹配时，不上报这些能力。每次拉起子进程前重新核对摘要，通过同一个已核验的文件描述符启动。更换程序需更新摘要并重启 Node。
4. 在「线路模板」选择驱动和协议。每个入口配置一个自管中转作为出口，填写实际的客户端来源范围。核对入口的实际出口 IP 与下游允许来源、端口映射及防火墙。指定单个落地，预览后应用。不支持商家映射、目标池、反向、多跳、多出口策略或叠加 WireGuard。
5. 从授权来源测试实际业务，再从未授权来源验证拒绝。Node 用 `/proc` 校验子进程持有指定的回环套接字，成功绑定仅表示本机监听已就绪。外置进程异常退出后，Node 会尝试恢复，原有会话可能中断。

入口 Node 在向外置进程转发前处理客户端来源限制、会话上限、限速和可选计量。UDP 业务及双协议入口会经由额外的本机转发连接出口，使发往远端的流量使用可路由的源地址。内部转发共用 Node 会话资源，不重复累计业务流量。入口统计业务字节，出口统计承载流量，包含相应的握手、封装及纠错开销。汇总业务用量时只计入口。详见[驱动与计量](drivers.md)。

## 隔离复测

以下示例使用已有的 `alpine:3.24` 镜像、已缓存的 Go 依赖和本地独立构建的静态 Linux 可执行文件。先按上文设置三项基础环境变量。镜像、程序和测试二进制的 CPU 架构必须一致。明文授权只在本次测试容器内生效。测试只在无外部网络的容器内访问回环上的自建服务，无需宿主机网络管理权限。

```sh
testdir="$(mktemp -d)"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 GOPROXY=off \
  go test -c -o "$testdir/driver.test" ./internal/driver

docker run --rm --pull=never --network none --read-only --cap-drop=ALL \
  --user 65534:65534 --security-opt no-new-privileges --tmpfs /tmp \
  -v "$testdir/driver.test:/driver.test:ro" \
  -v "$HOPAXIS_FXP:/fxp:ro" \
  -e HOPAXIS_FXP=/fxp -e HOPAXIS_FXP_SHA256 -e HOPAXIS_FXP_TRUSTED_PEERS \
  -e HOPAXIS_FXP_V3_PLAINTEXT=yes -e HOPAXIS_TEST_FXP=yes \
  alpine:3.24 /driver.test -test.v -test.run '^TestFXP'
```

测试覆盖本机授权、配置校验、十三种协议组合的双向回显、TCP 服务端先发、密钥不匹配、入口和出口来源限制、入口流量及子进程恢复。其中四种是 HTTP 和 WebSocket 握手分别搭配 TCP 与双协议。另以独立的回环监听核对 TLS ClientHello、HTTP 请求与 WebSocket 升级头。请确认 `TestFXPV3Handshake` 和 `TestFXPV3OuterWorkers` 显示通过，缺少对应授权或使用其他版本时会跳过。跨主机连通性、不同架构及丢包环境下的纠错收益需另行验证。

要复测控制器到两个 Node 的完整流程，请保持上述隔离参数，把构建命令中的 `go test -c` 改为 `go test -tags hopaxis_isolated -c`，将包名改为 `./internal/control`，将容器内的测试筛选器改为 `-test.run '^TestFXPV3ControllerToNodes$'`。该用例会创建临时控制器和两台回环 Node，校验控制器指纹完成注册，再用双向 TLS 下发配置，依次验证默认 TLS、HTTP、WebSocket 握手、切回 TLS 四个版本的实际回显，检查入口地址和端口是否保持不变。
