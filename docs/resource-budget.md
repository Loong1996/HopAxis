# 两个入口共享 IX 的持续吞吐和资源验收

[测试代码](../internal/driver/resource_budget_test.go)在独立的 Go 测试进程中启动三个 `driver.Manager`。入口 A 和 B 各有自己的监听、计量器和回显目标，两个入口经同一个内置 GOST Relay 监听转发。IX 启用 TLS 1.3、临时证书、认证和两个目标的白名单。只在 `127.0.0.1` 临时端口上收发合成数据。测试关闭外置驱动发现和已配置的私网，不启动控制器、不读业务数据、不改主机网络。

## 2026-12-29 本机实测

Apple M2 Max、Go 1.26.12、`GOMAXPROCS=2`，基于 `1945f88` 的共享开发工作区，包含当时未提交的改动。下表为缓冲区复用后的实测。macOS 每阶段 60 秒，Linux arm64 容器每阶段 10 秒。每轮另留 65 秒检查 UDP 空闲回收。两个入口的数字按 A / B 排列，吞吐单位为 Mbit/s。RSS 单位为 MiB。

| 环境和阶段 | 吞吐 A / B | 最低完整窗口 A / B | 进程 CPU | 稳态 / 采样峰值 RSS | 峰值 FD / 协程 | 累计分配 KiB / GC 次数 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| macOS 短 TCP | 1.311 / 1.311 | 1.265 / 1.265 | 15.42% | 26.44 / 26.64 | 26 / 26 | 867,412 / 377 |
| macOS 长 TCP | 26.203 / 6.008 | 26.003 / 5.939 | 9.89% | 24.66 / 26.77 | 38 / 38 | 13,551 / 7 |
| macOS UDP | 9.563 / 6.001 | 9.026 / 5.977 | 29.43% | 25.23 / 25.23 | 30 / 38 | 21,922 / 12 |
| Linux 短 TCP | 1.311 / 1.311 | 1.292 / 1.292 | 24.10% | 21.31 / 21.65 | 33 / 20 | 118,437 / 51 |
| Linux 长 TCP | 26.118 / 6.048 | 25.869 / 5.962 | 13.55% | 20.22 / 20.42 | 47 / 38 | 2,350 / 0 |
| Linux UDP | 9.551 / 6.051 | 9.496 / 5.991 | 24.99% | 20.91 / 21.05 | 31 / 38 | 3,556 / 1 |

**回显与计量。** 两个环境的操作错误率均为 0%，入口 RX 和 TX 与成功回显逐字节一致。macOS 的 4,800 次短连接和 29,496 次长连接回显全部成功，UDP A 收到 59,766 / 59,766 包，B 收到 37,504 / 59,756 包，限速下缺包 37.24%。Linux 的 800 次短连接和 4,914 次长连接回显全部成功，UDP A 收到 9,950 / 9,950 包，B 收到 6,303 / 9,960 包，缺包 36.72%。

**资源恢复。** macOS 两个 TCP 阶段结束后均在 4 ms 内恢复到 14 个 FD、14 个协程。UDP 客户端关闭时为 26 个 FD、30 个协程，约 60 秒后恢复到 14 / 14。撤销监听后回到初始 9 / 9，RSS 为 25.42 MiB，进程 RSS 高水位为 26.77 MiB。Linux 的两个 TCP 阶段结束时分别多出 6 和 8 个管道 FD，清空管道缓存后均回到 15 个 FD、14 个协程。Linux 的 UDP 客户端关闭时为 27 / 30，59.92 秒后回到 15 / 14，撤销监听后回到初始的 10 / 9，RSS 为 20.23 MiB。

**相同计量负载下的原版基线。** macOS 每阶段 60 秒，两个入口的短 TCP 各为 1.311 Mbit/s，长 TCP 为 26.206 / 6.008 Mbit/s，UDP 为 9.586 / 6.000 Mbit/s。4,800 次短连接的累计分配为 1,177,858 KiB、GC 505 次。复用后同样数量的短连接累计分配减少 **26.36%**。短连接稳态 RSS 只从 26.61 降到 26.44 MiB。累计分配下降主要体现为减少临时对象和垃圾回收。

## 重跑

在仓库根目录用已缓存的 Go 工具链和依赖运行。支持 macOS 和带有 `/proc` 的 Linux。普通 `go test` 默认跳过负载测试。建议单独运行下面的命令，避免同进程的其他测试影响内存峰值和文件描述符计数。

```sh
(
  mkdir -p bin/next/test-22
  export TMPDIR="$PWD/bin/next/test-22"
  export GOPROXY=off GONOPROXY=none GOVCS='*:off' GOFLAGS=''
  export GOMAXPROCS=2 GOMEMLIMIT=96MiB
  go test -c -mod=readonly -p 2 -o "$TMPDIR/resource.test" ./internal/driver || exit 1

  # 约 6 秒，UDP 客户端退出后立即撤销监听
  HOPAXIS_RESOURCE_SECONDS=2 HOPAXIS_RESOURCE_IDLE= "$TMPDIR/resource.test" \
    -test.run '^TestResourceBudget$' -test.v -test.timeout=45s || exit 1

  # 约 4 分钟，额外等待 UDP 自然过期
  HOPAXIS_RESOURCE_SECONDS=60 HOPAXIS_RESOURCE_IDLE=1 "$TMPDIR/resource.test" \
    -test.run '^TestResourceBudget$' -test.v -test.timeout=5m
)
```

`HOPAXIS_RESOURCE_SECONDS` 为每个阶段的秒数，范围 2–900。总超时至少留出三倍阶段时长和清理时间。设置 `HOPAXIS_RESOURCE_IDLE=1` 时还需预留 65 秒。测试将 Go 并行度限制在 2 以内，Go 内存软限制最高 96 MiB。进程 RSS 另设退出阈值。以上限制均在本次运行内生效。

### 在断网的 Linux 容器中复验

使用本机 Unix 套接字上的 Docker 和已缓存的 Alpine 3.24。下例限定 Linux arm64 或 amd64，只挂载本次生成的测试程序。实测为 Linux 6.12.67-linuxkit arm64、1 个 CPU、192 MiB 内存，容器中只有回环接口启用。

```sh
(
  set -eu
  mkdir -p bin/next/test-22/docker-empty
  export TMPDIR="$PWD/bin/next/test-22"
  export GOPROXY=off GONOPROXY=none GOVCS='*:off' GOFLAGS=''
  export GOMAXPROCS=2 GOMEMLIMIT=96MiB
  budget_docker() {
    env -i PATH="$PATH" HOME="$TMPDIR/docker-empty" docker --host=unix:///var/run/docker.sock --config "$TMPDIR/docker-empty" "$@"
  }
  image=$(budget_docker image inspect alpine:3.24 --format '{{.Id}}')
  arch=$(budget_docker image inspect "$image" --format '{{.Architecture}}')
  case "$arch" in arm64|amd64) ;; *) exit 1 ;; esac
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -c -p 1 -mod=readonly \
    -o "$TMPDIR/linux-$arch.test" ./internal/driver
  budget_docker run --rm --pull=never --network=none --read-only --cap-drop=ALL \
    --security-opt=no-new-privileges --user=65534:65534 --cpus=1 --memory=192m \
    --memory-swap=192m --pids-limit=64 --tmpfs /tmp:rw,nosuid,nodev,noexec,size=16m,mode=1777 \
    --mount "type=bind,src=$TMPDIR/linux-$arch.test,dst=/resource-budget.test,readonly" \
    --env GOMAXPROCS=2 --env GOMEMLIMIT=96MiB \
    --env HOPAXIS_RESOURCE_SECONDS=10 --env HOPAXIS_RESOURCE_IDLE=1 \
    --entrypoint /resource-budget.test "$image" \
    -test.run '^TestResourceBudget$' -test.v -test.timeout=3m
)
```

## 工作负载和退出条件

两个入口并行工作。A 不限速，B 上传 6 Mbit/s、下载 8 Mbit/s。回显的上下行数据量相等，本组主要验证较紧的上传上限。需要独立验证下载限速时参见[双向限速测试](shaping.md)。

| 阶段 | 每个入口的固定负载 | 单入口计划速率 | 通过要求 |
| --- | --- | ---: | --- |
| tcp-short | 每 25 ms 新建 TCP 连接，回显 4096 字节后关闭 | 1.31 Mbit/s | 两端均达到计划的 70%，无错误或缺失 |
| tcp-long | 两条持久 TCP 流，每条每 5 ms 尝试回显 8192 字节 | 26.21 Mbit/s | A 达到计划的 70%，B 符合限速，均无错误或缺失 |
| udp | 两个 UDP 套接字，每个每 2 ms 发一个带序号的 1200 字节包 | 9.60 Mbit/s | A 达到计划的 70% 且无缺失，B 符合限速且观察到缺包，无读写、重复或内容错误 |

- TCP 每条流至多有一个请求在途。UDP 结束后等待 150 ms 收尾。每条流核对序号和内容。任一拨号、读写或校验错误都会导致失败。每个阶段的 `RESOURCE_PHASE` 行是 JSON，`Entries` 按 A、B 排列。`ErrorPct` 是错误数占尝试数的百分比，`MissingPct` 是未收到合格回显的尝试占比。UDP 缺包可能来自限速、系统缓冲区或收尾超时，无法只凭缺包数定位原因。
- `Mbps` 只计算一次成功回显的有效载荷，采用十进制 Mbit/s。分母为从启动到最慢工作流结束的秒数，包含 TCP 建连、排队和最后一次回显，排除 UDP 收尾等待。B 的长连接和 UDP 均须达到 4.5 Mbit/s，上限为 6 Mbit/s 加一个 65,535 字节令牌桶摊入本阶段的速率。每四次采样再用入口 TX 增量除以实际间隔，约 0.99 秒一个完整窗口。`MinWindowMbps` 低于对应计划或限速值的 50% 即失败，避免平均值掩盖停顿。
- 入口 RX、TX 的阶段增量都必须与成功回显字节完全相等，允许最多 1 秒等待尾部计数。计数周期必须连续，健康检查必须通过。IX 的 RX、TX 还包含 TLS 和 Relay 开销，分别应大于两个入口同方向之和。此检查覆盖驱动计量，不验证账单持久化。
- CPU 为本进程用户态与内核态耗时增量占实际阶段总时长的比例，含收尾等待。100% 约为一个逻辑核，阶段平均须不超过 160%。`AllocatedKiB` 为本阶段累计分配的 Go 堆字节折算值，`GCs` 为垃圾回收次数。两者与当前驻留内存分开解读。
- 每 247 ms 采一次资源，错开 25 ms 的短连接周期。macOS 只对测试自身 PID 调用 `/bin/ps`，Linux 读取 `/proc/self/statm`。稳态 RSS 取后半段样本排序后居中的值，偶数时取较大者。阶段峰值、FD 和协程峰值均来自采样，可能遗漏短暂尖峰。`ProcessHighWaterKiB` 是截至本阶段结束时进程的累计 RSS 高水位。任一检查发现 RSS 或高水位超过 160 MiB、FD 超过 128、协程超过 160 或阶段少于 4 个样本，测试失败。
- 检查资源恢复时保留两个回显服务和三个 Manager。每个 TCP 阶段结束后在 3 秒内回到监听就绪基线，UDP 可选等待 60 秒空闲期加 5 秒余量。撤销所有监听后在 3 秒内回到启动监听前的基线。要求 TCP 和 UDP 占用槽位、排队字节全部归零，FD 不超过基线，协程不超过基线加 1，RSS 不超过基线加 32 MiB。竞态检测构建包含额外的影子内存，单独允许 RSS 比基线增加 64 MiB，进程上限仍为 160 MiB。
- Linux 的原生 TCP 和回显端可能通过 Go 的 `splice` 管道池暂存成对的 FD。测试在停止发包、所有槽位和队列清空、协程及 RSS 已达标后，若多余的 FD 全部是管道，就先记录回收前的读数，再在测试进程内执行两次 GC 淘汰缓存，仍要求总 FD 回到基线。负载窗口不会强制 GC。

以上阈值用于本机回归检查。数据包含客户端、回显服务、两个入口、IX、采样和 Go 运行时开销。此测试无法给出独立节点 CPU 使用率、网卡线速、跨机容量或生产服务等级。单会话吞吐和故障恢复分别见[回环基准](bench-forward.md)与[多入口故障恢复](soak.md)。

## TLS 复制缓冲区复验

无需用户态计量和限速的普通 TCP 连接继续使用 `io.Copy`，保留系统支持的零拷贝路径。无需计量或限速且至少一端是 `*tls.Conn` 时，[copyStream](../internal/driver/rate.go)改用既有的缓冲池。每个传输方向借用一块固定的 32 KiB 缓冲区，归还时清空全部内容。计量和限速仍经原有的 `streamWriter`，按原上限分块。池中的对象可由 Go 运行时回收。

以下对照只替换 `rate.go`，两份程序共用当前的其他源码和测试。需要本地已有提交 `1945f88` 及 Python 3。Go 构建覆盖文件不会修改工作区源码。测试按原生直转、TLS 经 IX 两种路径运行，均关闭计量和限速。每条路径先短连接后长连接，只有一个客户端，长连接计划速率为 13.107 Mbit/s。

```sh
(
  set -eu
  mkdir -p bin/next/test-22
  export TMPDIR="$PWD/bin/next/test-22"
  export GOPROXY=off GONOPROXY=none GOVCS='*:off' GOFLAGS=''
  export GOMAXPROCS=2 GOMEMLIMIT=96MiB
  git show 1945f88:internal/driver/rate.go > "$TMPDIR/rate-baseline.txt"
  python3 - <<'PY'
import json, os, pathlib
temp = pathlib.Path(os.environ['TMPDIR'])
source = str(pathlib.Path('internal/driver/rate.go').resolve())
(temp/'overlay.json').write_text(json.dumps({'Replace': {source: str(temp/'rate-baseline.txt')}}))
PY
  go test -c -p 2 -mod=readonly -overlay "$TMPDIR/overlay.json" -o "$TMPDIR/before.test" ./internal/driver
  go test -c -p 2 -mod=readonly -o "$TMPDIR/after.test" ./internal/driver
  for side in before after after before before after; do
    echo "$side"
    HOPAXIS_RESOURCE_SECONDS=4 "$TMPDIR/$side.test" \
      -test.v -test.run '^TestResourceBudgetTCPControl$' -test.timeout=60s
  done
  for side in before after; do
    HOPAXIS_RESOURCE_SECONDS=5 "$TMPDIR/$side.test" \
      -test.v -test.run '^TestResourceBudgetTCPControl$/^tls$' -test.timeout=45s \
      -test.memprofilerate=65536 -test.memprofile="$TMPDIR/$side.alloc"
    go tool pprof -top -alloc_space -focus='internal/driver.copyStream' \
      "$TMPDIR/$side.test" "$TMPDIR/$side.alloc"
  done
)
```

2026-12-29，Apple M2 Max，Darwin 27.2.0 arm64，Go 1.26.12。下表为每项 4 秒、每个版本 3 轮的逐列中位数。分配量包括客户端和回显端，以整个阶段累计分配的字节除以成功回显次数。短连接一次回显对应一次连接，长连接在同一条连接上重复回显。

| 路径 | 每次回显分配 B，原版 → 当前 | 阶段 GC 次数 | CPU | 有效吞吐 Mbit/s |
| --- | ---: | ---: | ---: | ---: |
| 原生短连接 | 103,686 → 103,698 | 4 → 4 | 2.22% → 2.55% | 1.311 → 1.311 |
| 原生长连接 | 154 → 150 | 0 → 0 | 3.35% → 3.28% | 13.105 → 13.105 |
| TLS 短连接 | 314,845 → 185,570 | 19 → 12 | 7.35% → 6.79% | 1.311 → 1.311 |
| TLS 长连接 | 542 → 380 | 1 → 0 | 4.30% → 4.66% | 13.105 → 13.056 |

TLS 短连接每次回显分配减少 **41.06%**。单独用 `pprof` 抽样，每个版本均完成 200 次 TLS 短连接和 1,000 次长连接回显。`copyStream` 调用栈的累计分配抽样从 27.45 MiB 降至 3.08 MiB，原版的 `io.copyBuffer` 直接分配了 24.86 MiB，复验时此处已无直接分配样本。短样本在共享主机上有调度波动，不能据此断言 CPU 成本或峰值吞吐有改善。
