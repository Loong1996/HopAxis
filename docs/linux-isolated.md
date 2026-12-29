# Linux 断网隔离实测

在仓库根目录运行 [隔离脚本](../scripts/test_linux_isolated.sh)。需要本机 Docker 的 Unix socket、已缓存的 `alpine:3.24` 镜像、项目指定的 Go 工具链及依赖缓存。缺少镜像或依赖会直接失败。无需安装驱动、下载软件包或更改内核参数。

```sh
sh scripts/test_linux_isolated.sh
```

若本机已有校验通过、与镜像架构匹配的 Linux 版 `realm` 和 `gost`，指定同时包含两者的目录即可增加外部驱动验证。脚本只复制这两个程序。

```sh
HOPAXIS_TEST_BIN=/path/to/verified/drivers/arm64 sh scripts/test_linux_isolated.sh
```

宿主使用 `go test -p 2 -c` 离线编译，并在 `bin/wave-tests/30/` 建立随机临时目录。容器使用 `--pull=never --network=none --rm --cap-drop=ALL --read-only`，无端口映射，非 root 用户运行，禁止提权。仅只读挂载测试程序，数据库、令牌和密钥写入容器内临时内存文件系统。启动时检查路由和非回环设备，结束后清理。脚本逐项检查顶层用例的通过标记，防止用例改名、跳过或未匹配时误报成功。

## 2026-12-29 实测记录

Docker Desktop 的 Linux 6.12.67-linuxkit aarch64，Go 1.26.12，Alpine 3.24。镜像 ID 前缀为 `f59abe656b69`。基础套件现有 55 项，随已核对离线包清单的 Realm 2.9.6、GOST 3.3.3 共 56 项顶层用例通过。

| 场景 | 实测结果 |
| --- | --- |
| [断开管理连接、无令牌重启、重新连接](../internal/control/isolated_linux_test.go) | 完整模式控制器与 Node 在回环上登记并通过 mTLS 通信。模拟首次上报后网卡消失，Linux 采样器从实际 `/proc/net/dev` 找不到该网卡。状态返回 `max`、`degraded`、4 Mbit/s 和 2,000 字节突发。关闭管理端后和 Node 离线重启后各回显 250,000 字节，两轮双向合计约 4 Mbit/s，均拒绝第二条并发连接。恢复同一 HTTPS 地址后，入口补报 RX 和 TX 各 500,000 字节。 |
| 网卡策略与节点限额 | 模拟累计计数验证发送、接收、较大方向、逐步降速和恢复。两条 TCP 监听共享保护上限，双向合计约 4.01 Mbit/s。固定节点上传与下载约 8.07 / 4.03 Mbit/s，单监听上传约 2.02 Mbit/s。UDP 超额整包丢弃、TCP 与 UDP 共享名额、按 IP 限额、额度跨端口和重启保留、调度阈值与周期重置均通过。 |
| 固定链 | 两级中转加出口，逐个撤下中转或出口，TCP 和 UDP 均无法绕过，恢复各跳后回显正常。调度排除只影响可选分支。 |
| 管理证书与专网 | 旧面板证书迁移、同时续签、IP 和域名连接、WireGuard 多入口多跳、私网端口授权、GOST TCP 与复用 TCP 均通过。 |
| Node 升级 | 第二个禁网容器只挂载更新测试程序，单独提供可执行的 112 MiB 内存盘。测试候选进程启动、超时、旧记录接管、回连就绪、回退副本保留和磁盘预留不足时拒绝更新。 |
| Linux 适配 | 读取到 `tcp_fastopen=1`，验证服务器端能力不足时拒绝配置。BBR 只用临时模拟文件。外置 Realm 和 GOST 均完成 TCP、UDP 回显及子进程被终止后的自动恢复。 |

断网阶段日志中的 `connection refused` 由测试主动关闭管理端引起。节点重启通过停止并重新调用 `node.Run`、复用临时数据目录完成，未重启操作系统。控制端复用同一服务实例并重开 HTTPS 监听。测试覆盖管理面板使用的 API，未执行浏览器交互。以上为回环短样本，未测真实物理网卡、运营商带宽、特权 NAT、内核调参、其他 CPU 架构或断电恢复。
